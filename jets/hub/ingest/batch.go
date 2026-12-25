package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The ingestion's own refusal classes, for what only it can see. Beside them, a
// batch the contract refuses is recorded with the contract's class
// (contract.RefusalClasses).
const (
	// ClassMalformedKey: a key under the spoke's telemetry/ that the layout
	// does not make (transport.ParseKey). The object is not read.
	ClassMalformedKey = "malformed_key"
	// ClassTooLarge: an object over transport.MaxObjectBytes. It is not read.
	ClassTooLarge = "too_large"
	// ClassBatchIDMismatch: a batch whose batch_id is not its object's name.
	ClassBatchIDMismatch = "batch_id_mismatch"
	// ClassWrongSender: an envelope whose sender is not the stack whose prefix
	// the batch was written under.
	ClassWrongSender = "wrong_sender"
	// ClassOriginNotDescendant: an envelope whose origin is neither the spoke
	// nor a stack below it: a path that does not end with the spoke; an origin
	// or a hub on the path that is another direct spoke of this hub, or this hub
	// itself; or a stack the registry already holds below another parent.
	ClassOriginNotDescendant = "origin_not_descendant"
	// ClassStoreRefused: a batch the database refused to store (a data
	// exception or an integrity violation), which would be refused again.
	ClassStoreRefused = "store_refused"
	// ClassAccountMismatch: a key under a direct spoke's account that is not
	// under the spoke's own prefix: it names another stack_id, or none. Only
	// that account can have written it (the bucket policy), and the stack_id
	// it names, if JETS_HUB_SPOKES_JSON lists it, has another account. The
	// object is not read (sweepStrays).
	ClassAccountMismatch = "account_mismatch"
)

// IngestClasses are the ingestion's own refusal classes.
func IngestClasses() []string {
	return []string{ClassMalformedKey, ClassTooLarge, ClassBatchIDMismatch, ClassWrongSender,
		ClassOriginNotDescendant, ClassStoreRefused, ClassAccountMismatch}
}

// refusalTable is jetsapi.hub_ingest_refusal.
var refusalTable = contract.Schema + "." + contract.IngestRefusalTable

// runID is a run of the fleet: its origin and its run_key there.
type runID struct {
	origin string
	runKey int64
}

// ingestSpoke reads the spoke's batches after its last one, in order, at most
// MaxBatchesPerSpoke of them. It returns at the first batch it cannot read or
// store, leaving the spoke's last batch before it.
func (in *Ingestor) ingestSpoke(ctx context.Context, s transport.Spoke, direct map[string]bool, rep *Report, failed map[runID]bool) error {
	spoke := s.StackID
	prefix, err := transport.Prefix(s.Address(), transport.Telemetry)
	if err != nil {
		return err
	}
	cursor, err := lastBatch(ctx, in.pool(), spoke, prefix)
	if err != nil {
		return fmt.Errorf("while reading its last batch: %w", err)
	}
	reg, err := loadRegistry(ctx, in.pool())
	if err != nil {
		return fmt.Errorf("while reading the registry: %w", err)
	}
	read := 0
	for {
		keys, more, err := in.cfg.Store.List(ctx, prefix, cursor, 0)
		if err != nil {
			return fmt.Errorf("while listing %s: %w", prefix, err)
		}
		for _, key := range keys {
			if read >= MaxBatchesPerSpoke {
				return nil
			}
			read++
			cursor = key
			if err := in.ingestKey(ctx, s.Address(), key, direct, reg, rep, failed); err != nil {
				return err
			}
		}
		if !more || len(keys) == 0 {
			return nil
		}
	}
}

// ingestKey reads, checks and stores one listed key, or records its refusal.
// It returns an error only for what the next cycle may get past: the bucket or
// the database not answering.
func (in *Ingestor) ingestKey(ctx context.Context, addr transport.Address, key string, direct map[string]bool, reg registry,
	rep *Report, failed map[runID]bool) error {
	spoke := addr.StackID
	ok, err := transport.ParseKey(key)
	if err != nil || ok.Address() != addr || ok.Folder != transport.Telemetry {
		// The spoke's last batch does not move to a key outside the layout: one
		// that sorted after every name the spoke will make would hide them all.
		// The refusal is recorded once, however many cycles list the key.
		return in.refuseOnce(ctx, spoke, key, ClassMalformedKey, rep)
	}
	data, err := in.cfg.Store.Get(ctx, key)
	if errors.Is(err, transport.ErrTooLarge) {
		return in.refuse(ctx, spoke, key, ClassTooLarge, rep)
	}
	if err != nil {
		return fmt.Errorf("while reading %s: %w", key, err)
	}
	b, err := contract.DecodeBatch(data)
	if err != nil {
		// The class says which rule the batch broke, never what it held. The
		// error's text is not recorded either.
		class := string(contract.RefusedMalformed)
		var ce *contract.Error
		if errors.As(err, &ce) {
			class = string(ce.Class)
		}
		return in.refuse(ctx, spoke, key, class, rep)
	}
	if b.BatchID != ok.Name {
		return in.refuse(ctx, spoke, key, ClassBatchIDMismatch, rep)
	}
	plan, class := checkBatch(spoke, b, direct, reg, in.cfg.Self)
	if class != "" {
		return in.refuse(ctx, spoke, key, class, rep)
	}
	newFailed, err := in.store(ctx, key, b, plan)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23")) {
			// Only the SQLSTATE: the message of a data exception may quote a value.
			log.Printf("hub ingestion: the database refused to store %q from %s: SQLSTATE %s", key, spoke, pgErr.Code)
			return in.refuse(ctx, spoke, key, ClassStoreRefused, rep)
		}
		return fmt.Errorf("while storing %s: %w", key, err)
	}
	for _, r := range plan.register {
		reg[r.stack] = registryRow{parent: r.parent}
	}
	for _, id := range newFailed {
		failed[id] = true
	}
	rep.Stored++
	rep.Envelopes += len(b.Envelopes)
	return nil
}

// registration is a stack the registry gets, or whose parent it changes.
type registration struct{ stack, parent string }

// batchPlan is what storing a checked batch writes beside its records.
type batchPlan struct {
	// register are the stacks below the spoke the registry does not hold yet
	// with this parent.
	register []registration
	// seen are the stacks the batch carries records of or through, the spoke
	// included: their last_seen_at and last_batch move.
	seen []string
}

// checkBatch checks a decoded batch against the spoke whose prefix it was read
// from, and returns what storing it writes to the registry, or the class of its
// refusal.
//
// Every envelope's sender is the spoke. Its origin is the spoke, or a stack
// below it: then its path ends with the spoke (the contract holds the sender to
// the path's last hub), and each stack on the way, origin first, is neither
// this hub, nor another direct spoke, nor a stack the registry holds below
// another parent. A direct spoke's records come only from its own prefix, so
// no spoke can write records as another one; a stack's parent is the one it was
// first seen with, unless its row was removed, so no spoke can take over
// another's stacks either. A stack moved from under one spoke to under another
// is refused until its row's parent is changed.
func checkBatch(spoke string, b *contract.Batch, direct map[string]bool, reg registry, self string) (batchPlan, string) {
	plan := batchPlan{seen: []string{spoke}}
	pending := map[string]string{}
	for _, e := range b.Envelopes {
		if e.Sender != spoke {
			return batchPlan{}, ClassWrongSender
		}
		if !e.Kind.IsTelemetry() {
			return batchPlan{}, string(contract.RefusedUnknownKind)
		}
		chain := append([]string{e.Origin}, e.Path...)
		if chain[len(chain)-1] != spoke {
			return batchPlan{}, ClassOriginNotDescendant
		}
		for i, stack := range chain[:len(chain)-1] {
			parent := chain[i+1]
			if stack == self || direct[stack] {
				return batchPlan{}, ClassOriginNotDescendant
			}
			if p, ok := pending[stack]; ok {
				if p != parent {
					return batchPlan{}, ClassOriginNotDescendant
				}
				continue
			}
			row, known := reg[stack]
			switch {
			case known && row.parent == parent:
			case known && !row.removed:
				return batchPlan{}, ClassOriginNotDescendant
			default:
				// New, or a removed direct spoke now reached through another.
				plan.register = append(plan.register, registration{stack: stack, parent: parent})
			}
			pending[stack] = parent
			if !slices.Contains(plan.seen, stack) {
				plan.seen = append(plan.seen, stack)
			}
		}
	}
	return plan, ""
}

// store writes a checked batch in one transaction: the stacks the registry
// gets, every envelope upserted into its kind's table on the table's identity,
// and the stacks seen, the spoke's last batch with them. It returns the runs it
// stored as failed that the hub did not already hold as failed.
func (in *Ingestor) store(ctx context.Context, key string, b *contract.Batch, plan batchPlan) ([]runID, error) {
	tx, err := in.pool().Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	for _, r := range plan.register {
		if _, err := tx.Exec(ctx, `INSERT INTO `+spokeTable+` (stack_id, parent) VALUES ($1, $2)
			ON CONFLICT (stack_id) DO UPDATE SET parent = EXCLUDED.parent, removed_at = NULL`, r.stack, r.parent); err != nil {
			return nil, err
		}
	}
	var newFailed []runID
	for i := range b.Envelopes {
		e := &b.Envelopes[i]
		row, err := tableRow(e, key)
		if err != nil {
			return nil, err
		}
		var run *contract.PipelineRun
		var prev string
		if r, ok := e.Record.(*contract.PipelineRun); ok {
			run = r
			err := tx.QueryRow(ctx, `SELECT status FROM `+contract.Schema+`.`+contract.TableName(contract.KindPipelineRun)+
				` WHERE origin = $1 AND run_key = $2`, e.Origin, r.RunKey).Scan(&prev)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, upsertStatement(e.Kind), row); err != nil {
			return nil, err
		}
		if run != nil && run.Status == FailedStatus && prev != FailedStatus {
			newFailed = append(newFailed, runID{origin: e.Origin, runKey: run.RunKey})
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE `+spokeTable+` SET last_seen_at = now(), last_batch = $2,
		first_seen_at = coalesce(first_seen_at, now()) WHERE stack_id = ANY($1)`, plan.seen, key); err != nil {
		return nil, err
	}
	return newFailed, tx.Commit(ctx)
}

// FailedStatus is the status of a failed run (pipeline_execution_status.status).
const FailedStatus = "failed"

// tableRow is an envelope as a row of its kind's table, as JSON: the record's
// fields as the contract encodes them, and the bookkeeping columns. The
// statement reads it with jsonb_populate_record, whose conversions are the ones
// the hub's tables were declared for (TestHubTablesTakeTheEncodedRecords,
// jets/hub/contract).
func tableRow(e *contract.Envelope, key string) (string, error) {
	raw, err := json.Marshal(e.Record)
	if err != nil {
		return "", err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var row map[string]any
	if err := d.Decode(&row); err != nil {
		return "", err
	}
	row["origin"], row["path"], row["sender"], row["batch"] = e.Origin, e.Path, e.Sender, key
	out, err := json.Marshal(row)
	return string(out), err
}

// upsertStatements are the upsert of each telemetry kind, made once.
var upsertStatements = func() map[contract.Kind]string {
	out := map[contract.Kind]string{}
	for _, k := range contract.TelemetryKinds() {
		identity := append([]string{"origin"}, k.Identity()...)
		var cols, set []string
		for _, c := range contract.TableColumns(k) {
			if c.Name == "key" || c.Name == "received_at" {
				continue
			}
			cols = append(cols, c.Name)
			if !slices.Contains(identity, c.Name) {
				set = append(set, c.Name+" = EXCLUDED."+c.Name)
			}
		}
		set = append(set, "received_at = now()")
		table := contract.Schema + "." + contract.TableName(k)
		list := strings.Join(cols, ", ")
		out[k] = fmt.Sprintf(`INSERT INTO %s (%s) SELECT %s FROM jsonb_populate_record(NULL::%s, $1::jsonb)
			ON CONFLICT ON CONSTRAINT %s DO UPDATE SET %s`,
			table, list, list, table, contract.UniqueConstraintName(k), strings.Join(set, ", "))
	}
	return out
}()

func upsertStatement(k contract.Kind) string { return upsertStatements[k] }

// refuse records the refusal of the object at key, and moves the spoke's last
// batch to it, in one transaction: the object is not read again.
func (in *Ingestor) refuse(ctx context.Context, spoke, key, class string, rep *Report) error {
	logRefusal(spoke, key, class)
	tx, err := in.pool().Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `INSERT INTO `+refusalTable+` (batch, sender, refusal_class) VALUES ($1, $2, $3)`,
		key, spoke, class); err != nil {
		return fmt.Errorf("while recording the refusal of %s: %w", key, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE `+spokeTable+` SET last_batch = $2 WHERE stack_id = $1`, spoke, key); err != nil {
		return fmt.Errorf("while recording the refusal of %s: %w", key, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("while recording the refusal of %s: %w", key, err)
	}
	rep.Refused++
	return nil
}

// refuseOnce records the refusal of the object at key unless it is recorded
// already, and leaves the spoke's last batch where it is.
func (in *Ingestor) refuseOnce(ctx context.Context, spoke, key, class string, rep *Report) error {
	tag, err := in.pool().Exec(ctx, `INSERT INTO `+refusalTable+` (batch, sender, refusal_class)
		SELECT $1, $2, $3 WHERE NOT EXISTS (SELECT 1 FROM `+refusalTable+` WHERE batch = $1 AND sender = $2)`,
		key, spoke, class)
	if err != nil {
		return fmt.Errorf("while recording the refusal of a key: %w", err)
	}
	if tag.RowsAffected() > 0 {
		logRefusal(spoke, key, class)
		rep.Refused++
	}
	return nil
}

// logRefusal logs a refusal by its key, its spoke and its class: never the
// object's content, nor the error that refused it.
func logRefusal(spoke, key, class string) {
	log.Printf("hub ingestion: refused %q from %s: %s", key, spoke, class)
}
