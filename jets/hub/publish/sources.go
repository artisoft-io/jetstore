package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"time"

	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/jackc/pgx/v5"
)

// The streams' sources. Each reads the columns its kind's contract fields name
// and no other, so a column the contract does not carry (failure_details,
// main_input_file_key, user_email, the input span, an alarm's reason, an
// anomaly's subject_ref and expected basis, a hypothesis's cause and evidence)
// is never in the publisher's memory, let alone a batch.

// envelope makes a record's envelope at this stack, or logs the refusal.
func (p *Publisher) envelope(st *stream, rec contract.Record, now time.Time) {
	e, err := contract.NewEnvelope(p.StackID, rec, now)
	if err != nil {
		st.dropped++
		log.Printf("hub publisher: a %s record was not sent (%s)", rec.Kind(), ErrorClass(err))
		return
	}
	st.envelopes = append(st.envelopes, e)
}

// commitPattern is a hex sha, as contract.FieldCommit takes one.
var commitPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// fleetStream is the stack's versions: the heartbeat, every cycle.
func (p *Publisher) fleetStream(ctx context.Context, now time.Time) *stream {
	st := &stream{name: streamFleet}
	var version, commit *string
	err := p.DB().QueryRow(ctx, `SELECT NULLIF(version, ''), NULLIF(workspace_commit, '')
		FROM jetsapi.workspace_version ORDER BY version DESC, key DESC LIMIT 1`).Scan(&version, &commit)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		st.errClass = ErrorClass(err)
		return st
	}
	if commit != nil && !commitPattern.MatchString(*commit) {
		commit = nil
	}
	p.envelope(st, &contract.FleetState{
		JetstoreVersion:          p.JetstoreVersion,
		WorkspaceName:            p.WorkspaceName,
		WorkspaceVersion:         version,
		WorkspaceCommit:          commit,
		PublisherContractVersion: contract.ContractVersion,
		ObservedAt:               now,
	}, now)
	return st
}

// runStream is the runs whose last_update is after from that the ledger does
// not hold as sent with the fields they have now: a run is sent when it first
// appears, and again when a field sent changes (its status and last_update as
// it ends, or its counts, which UpdateRunInputSummary writes after the status
// without touching last_update). to is the cycle's start, where the stream's
// watermark moves: the next cycle reads from runLookBack before it, so the
// ledger's entries from before that are pruned. The table's times are
// timestamp without time zone, written in UTC: from is compared as UTC, and
// pgx reads the columns as UTC.
//
// The fingerprint is a digest of the columns read, computed by the database so
// the ledger is compared where the rows are; nothing of it is sent.
func (p *Publisher) runStream(ctx context.Context, now, from, to time.Time) *stream {
	st := &stream{name: streamRuns}
	rows, err := p.DB().Query(ctx, `SELECT r.key, r.client, r.org, r.process_name, r.main_object_type, r.status,
		  r.failure_class, r.failure_source, r.start_time, r.last_update, r.workspace_version,
		  r.main_input_records_count, r.dropped_records_count, r.fingerprint
		FROM (
		  SELECT p.key, p.client, NULLIF(ir.org, '') AS org, p.process_name, p.main_object_type, p.status,
		    NULLIF(p.failure_class, '') AS failure_class, NULLIF(p.failure_source, '') AS failure_source,
		    p.start_time, p.last_update, NULLIF(p.workspace_version, '') AS workspace_version,
		    p.main_input_records_count, p.dropped_records_count,
		    md5(row(p.client, ir.org, p.process_name, p.main_object_type, p.status, p.failure_class,
		      p.failure_source, p.start_time, p.last_update, p.workspace_version, p.main_input_records_count,
		      p.dropped_records_count)::text) AS fingerprint
		  FROM jetsapi.pipeline_execution_status p
		  LEFT JOIN jetsapi.input_registry ir ON ir.key = p.main_input_registry_key
		  WHERE p.last_update > ($1::timestamptz AT TIME ZONE 'UTC')
		) r
		WHERE NOT EXISTS (SELECT 1 FROM `+LedgerTable+` l
		  WHERE l.stream = '`+streamRuns+`' AND l.item = r.key::text AND l.fingerprint = r.fingerprint)
		ORDER BY r.last_update, r.key`, from)
	if err != nil {
		st.errClass = ErrorClass(err)
		return st
	}
	defer rows.Close()
	for rows.Next() {
		var r contract.PipelineRun
		var client, process, objectType, status *string
		var start, last *time.Time
		var mainCount, droppedCount *int64
		var fingerprint string
		if err := rows.Scan(&r.RunKey, &client, &r.Org, &process, &objectType, &status, &r.FailureClass,
			&r.FailureSource, &start, &last, &r.WorkspaceVersion, &mainCount, &droppedCount, &fingerprint); err != nil {
			return failed(st, err)
		}
		if start == nil || last == nil {
			// A required time missing: the contract would refuse the record.
			st.dropped++
			log.Printf("hub publisher: a %s record was not sent (contract:%s)", contract.KindPipelineRun, contract.RefusedMissingField)
			continue
		}
		r.Client, r.ProcessName, r.MainObjectType, r.Status = deref(client), deref(process), deref(objectType), deref(status)
		r.StartTime, r.LastUpdate = start.UTC(), last.UTC()
		if mainCount != nil {
			r.MainInputRecordsCount = contract.CountOf(*mainCount)
		}
		if droppedCount != nil {
			r.DroppedRecordsCount = contract.CountOf(*droppedCount)
		}
		p.envelope(st, &r, now)
		st.ledger = append(st.ledger, ledgerEntry{stream: streamRuns, item: strconv.FormatInt(r.RunKey, 10),
			fingerprint: fingerprint, itemAt: r.LastUpdate})
	}
	if err := rows.Err(); err != nil {
		return failed(st, err)
	}
	pruneBefore := to.Add(-runLookBack)
	st.windowEnd, st.pruneBefore = &to, &pruneBefore
	return st
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// alarmStream is each of the stack's alarms whose state or change time differs
// from what was last sent, or that was last sent alarmResendAfter ago.
func (p *Publisher) alarmStream(ctx context.Context, now time.Time) *stream {
	st := &stream{name: streamAlarms}
	if p.Alarms == nil {
		st.errClass = ClassNotConfigured
		return st
	}
	alarms, err := p.Alarms.Alarms(ctx)
	if err != nil {
		st.errClass = ErrorClass(err)
		return st
	}
	sent, err := readLedger(ctx, p.DB(), streamAlarms)
	if err != nil {
		st.errClass = ErrorClass(err)
		return st
	}
	for _, a := range alarms {
		fp := a.State + "|" + a.ChangedAt.UTC().Format(time.RFC3339Nano)
		if li, ok := sent[a.Name]; ok && li.fingerprint == fp && now.Sub(li.sentAt) < alarmResendAfter {
			continue
		}
		p.envelope(st, &contract.AlarmState{AlarmName: a.Name, State: a.State, ChangedAt: a.ChangedAt.UTC()}, now)
		st.ledger = append(st.ledger, ledgerEntry{stream: streamAlarms, item: a.Name, fingerprint: fp, itemAt: a.ChangedAt})
	}
	return st
}

// deliverySignals are the signals whose values are a delivery period's date:
// the only signals whose date values are sent. Any other date in a value could
// be read from a data column, so one member's.
var deliverySignals = map[string]bool{"freshness": true, "arrival": true}

var datePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

// detectionValue is an anomaly's value as sent: a decimal, or a date on a
// delivery signal, and null otherwise.
func detectionValue(signal string, s *string) *contract.Value {
	if s == nil {
		return nil
	}
	if datePattern.MatchString(*s) && !deliverySignals[signal] {
		return nil
	}
	v, ok := contract.ValueOf(*s)
	if !ok || string(*v) == contract.SuppressedMarker {
		return nil
	}
	return v
}

// detectionStream is the anomalies and hypotheses detected since the horizon
// that the ledger does not hold, each once. A hypothesis has no time of its own:
// it is its incident's.
func (p *Publisher) detectionStream(ctx context.Context, now, since time.Time) *stream {
	st := &stream{name: streamDetection}
	var anomaly, hypothesis, incident *string
	if err := p.DB().QueryRow(ctx, `SELECT to_regclass('jetsapi.anomaly')::text, to_regclass('jetsapi.hypothesis')::text,
		to_regclass('jetsapi.incident')::text`).Scan(&anomaly, &hypothesis, &incident); err != nil {
		st.errClass = ErrorClass(err)
		return st
	}
	if anomaly == nil || hypothesis == nil || incident == nil {
		st.errClass = ClassSourceAbsent
		return st
	}
	runKeyOf := func(session string) string {
		return `(SELECT p.key FROM jetsapi.pipeline_execution_status p WHERE p.session_id = ` + session +
			` ORDER BY p.key DESC LIMIT 1)`
	}
	notSent := func(item string) string {
		return `NOT EXISTS (SELECT 1 FROM ` + LedgerTable + ` l WHERE l.stream = '` + streamDetection +
			`' AND l.item = ` + item + `)`
	}
	rows, err := p.DB().Query(ctx, `SELECT a.anomaly_id, a.detected_at, a.anomaly_signal_type, a.anomaly_subject_type,
		  a.anomaly_observed_value, a.anomaly_expected_min, a.anomaly_expected_max, `+runKeyOf("a.anomaly_session_id")+`
		FROM jetsapi.anomaly a
		WHERE a.detected_at >= $1 AND `+notSent("'anomaly:' || a.anomaly_id")+`
		ORDER BY a.detected_at, a.anomaly_id LIMIT $2`, since, maxDetectionsPerCycle)
	if err != nil {
		st.errClass = ErrorClass(err)
		return st
	}
	for rows.Next() {
		var id string
		var d contract.Detection
		var signal, subject string
		var observed, minV, maxV *string
		if err := rows.Scan(&id, &d.DetectedAt, &signal, &subject, &observed, &minV, &maxV, &d.RunKey); err != nil {
			rows.Close()
			return failed(st, err)
		}
		d.DetectionKind, d.DetectionRef = contract.DetectionAnomaly, contract.RefOf(id)
		d.SignalType, d.SubjectType = &signal, &subject
		d.ObservedValue = detectionValue(signal, observed)
		d.ExpectedMin = detectionValue(signal, minV)
		d.ExpectedMax = detectionValue(signal, maxV)
		d.DetectedAt = d.DetectedAt.UTC()
		p.envelope(st, &d, now)
		st.ledger = append(st.ledger, ledgerEntry{stream: streamDetection, item: "anomaly:" + id, itemAt: d.DetectedAt})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return failed(st, err)
	}

	rows, err = p.DB().Query(ctx, `SELECT h.hypothesis_id, i.incident_detected_at, h.cause_category, h.hypothesis_locus,
		  h.confidence, `+runKeyOf("i.incident_session_id")+`
		FROM jetsapi.hypothesis h JOIN jetsapi.incident i ON i.incident_id = h.hypothesis_incident_ref
		WHERE i.incident_detected_at >= $1 AND `+notSent("'hypothesis:' || h.hypothesis_id")+`
		ORDER BY i.incident_detected_at, h.hypothesis_id LIMIT $2`, since, maxDetectionsPerCycle)
	if err != nil {
		return failed(st, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, locus string
		var confidence float64
		var d contract.Detection
		if err := rows.Scan(&id, &d.DetectedAt, &d.CauseCategory, &locus, &confidence, &d.RunKey); err != nil {
			return failed(st, err)
		}
		d.DetectionKind, d.DetectionRef = contract.DetectionHypothesis, contract.RefOf(id)
		d.Locus, d.Confidence = &locus, &confidence
		d.DetectedAt = d.DetectedAt.UTC()
		p.envelope(st, &d, now)
		st.ledger = append(st.ledger, ledgerEntry{stream: streamDetection, item: "hypothesis:" + id, itemAt: d.DetectedAt})
	}
	if err := rows.Err(); err != nil {
		return failed(st, err)
	}
	st.pruneBefore = &since
	return st
}

// failed empties a stream that could not be read whole, and records why.
func failed(st *stream, err error) *stream {
	st.errClass = ErrorClass(err)
	st.envelopes, st.ledger, st.pruneBefore = nil, nil, nil
	return st
}

// forwardStream is the records of kind k this hub received after from, up to
// readTo (the database's clock), read back from its hub_<kind> table and
// forwarded to its parent, less the rows it already forwarded as they are: each
// row is
// rebuilt as the envelope it came in (its origin, path and sender, with the
// record's fields), decoded with the contract's decoder, which refuses anything
// the contract would, then Forward appends this stack to its path and Narrow
// keeps the kinds this hop forwards. Rows are forwarded as they were received:
// a count suppressed at the source stays suppressed, and nothing is totalled.
//
// **The read runs to the clock, and the watermark moves only to to** (the
// window's end, windowLag behind it), so the last windowLag is read again by
// the next cycle: a store that began before this read and commits after it is
// then forwarded, as windowLag provides. **A row is a record's latest state**:
// one row per origin and identity, whose every store sets received_at to its
// own time, so a record received each cycle (a spoke's fleet state, its
// heartbeat) is a row that keeps moving forward. Read only to to, such a row
// was forwarded never when the stores ran within windowLag before the cycle:
// each store moved it past the window being read, and the next window started
// after it. The ledger (stream forward.<kind>, item the row's key, fingerprint
// its received_at) keeps a row read twice, unchanged, from being sent twice;
// a row stored again has a new received_at, and goes. Entries from before the
// new watermark, which no cycle reads again, are pruned.
func (p *Publisher) forwardStream(ctx context.Context, now time.Time, k contract.Kind, from, to, readTo time.Time) *stream {
	st := &stream{name: forwardPrefix + string(k)}
	if !k.IsTelemetry() || !p.Forward.Has(k) {
		// Control kinds go one hop: never forwarded (contract.Forward refuses them too).
		return st
	}
	if !to.After(from) {
		return st
	}
	if readTo.Before(to) {
		readTo = to
	}
	sent, err := readLedger(ctx, p.DB(), st.name)
	if err != nil {
		return failed(st, err)
	}
	table := pgx.Identifier{contract.Schema, contract.TableName(k)}.Sanitize()
	rows, err := p.DB().Query(ctx, `SELECT t.key, t.received_at, to_jsonb(t) FROM `+table+` t
		WHERE t.received_at > $1 AND t.received_at <= $2 ORDER BY t.received_at, t.key`, from, readTo)
	if err != nil {
		return failed(st, err)
	}
	defer rows.Close()
	for rows.Next() {
		var key int64
		var at time.Time
		var row map[string]any
		if err := rows.Scan(&key, &at, &row); err != nil {
			return failed(st, err)
		}
		item, fingerprint := strconv.FormatInt(key, 10), at.UTC().Format(time.RFC3339Nano)
		if li, ok := sent[item]; ok && li.fingerprint == fingerprint {
			continue
		}
		e, err := envelopeOfRow(k, row, at)
		if err == nil {
			var fwd contract.Envelope
			if fwd, err = contract.Forward(*e, p.StackID, now); err == nil {
				st.envelopes = append(st.envelopes, fwd)
			}
		}
		if err != nil {
			st.dropped++
			log.Printf("hub publisher: a received %s record was not forwarded (%s)", k, ErrorClass(err))
		}
		// A row refused is refused again unchanged: it is not read twice either.
		st.ledger = append(st.ledger, ledgerEntry{stream: st.name, item: item, fingerprint: fingerprint, itemAt: at})
	}
	if err := rows.Err(); err != nil {
		return failed(st, err)
	}
	st.windowEnd, st.pruneBefore = &to, &to
	return st
}

// envelopeOfRow rebuilds the envelope a hub_<kind> row was received in, and
// decodes it with the contract's decoder. A count is stored as text, because it
// may be the suppressed marker; the envelope carries it as the number it was,
// or as the marker.
func envelopeOfRow(k contract.Kind, row map[string]any, receivedAt time.Time) (*contract.Envelope, error) {
	rec := map[string]any{}
	for _, f := range contract.FieldsOf(string(k)) {
		v, ok := row[f.Name]
		if !ok {
			return nil, fmt.Errorf("the hub table has no column %s", f.Name)
		}
		if s, isText := v.(string); isText && f.Type == contract.FieldCount && s != contract.SuppressedMarker {
			v = json.Number(s)
		}
		rec[f.Name] = v
	}
	path, _ := row["path"].([]any)
	if path == nil {
		path = []any{}
	}
	data, err := json.Marshal(map[string]any{
		"contract_version": contract.ContractVersion,
		"kind":             k,
		"origin":           row["origin"],
		"path":             path,
		"sender":           row["sender"],
		"sent_at":          receivedAt.UTC().Format(time.RFC3339Nano),
		"record":           rec,
	})
	if err != nil {
		return nil, err
	}
	return contract.DecodeEnvelope(data, k)
}
