// Package ingest is the hub's ingestion: a loop in the apiserver of a hub
// (JETS_HUB_ENABLED=true) that reads its spokes' telemetry batches from the
// hub's own bucket into the jetsapi.hub_<kind> tables, and writes the three
// counts the hub's alarms watch.
//
// Each cycle, under a PostgreSQL advisory lock so that two apiserver tasks
// during a rollout do not both run it:
//
//  1. The registry, jetsapi.hub_spoke, is brought in line with
//     JETS_HUB_SPOKES_JSON: each direct spoke with its account and group, and
//     a spoke no longer listed marked removed (removed_at). Nothing is deleted.
//  2. For each direct spoke, the keys under spokes/<account>/<stack_id>/telemetry/ after
//     its last batch (hub_spoke.last_batch) are read in order, the account being
//     the one JETS_HUB_SPOKES_JSON gives the spoke. A key under that account
//     naming another stack_id is refused (sweepStrays): the bucket policy lets
//     an account write under its own account's prefix and nowhere else, so the
//     account is who wrote the key, and only its own spoke's records are read. Each is parsed
//     (transport.ParseKey), read, decoded (contract.DecodeBatch), and checked
//     against the prefix it came from: every envelope's sender is the spoke, and
//     every origin is the spoke or a stack below it. A batch that passes is
//     stored in one transaction with the spoke's new last batch; a batch that
//     does not is recorded in jetsapi.hub_ingest_refusal, by its key, the
//     spoke, the time and a class, never its content, in one transaction with
//     the same. A batch is therefore stored once whatever the cycle that stops
//     half way.
//  3. SilentSpokes, FailedRuns and FiringAlarms are written in the namespace
//     JetStore/Hub, with no dimension (awsi.LogMetricIn), each with the stack's
//     suffix appended (transport.HubMetricName, JETS_HUB_METRIC_SUFFIX): the
//     metrics of the alarms the CDK builds on a hub (hubAlarms,
//     cdk/jetstore_one/stack/build_hub.go), which read the same names.
//
// The loop logs, and never stops the apiserver, when the bucket or the
// database cannot be reached: what it did not read it reads at the next cycle.
package ingest

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime/debug"
	"time"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/artisoft-io/jetstore/jets/hub/transport/s3store"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MetricNamespace is the namespace of the hub's metrics, the one its alarms
// watch. The names are transport's, which the CDK's alarms read too.
const MetricNamespace = transport.HubMetricNamespace

// The hub's metrics, one value of each a cycle, with no dimension
// (transport.HubMetrics). Each is written under its name with the stack's
// suffix appended (transport.HubMetricName).
const (
	MetricSilentSpokes = transport.MetricSilentSpokes
	MetricFailedRuns   = transport.MetricFailedRuns
	MetricFiringAlarms = transport.MetricFiringAlarms
)

// Metrics are the three metrics, in the order the hub's alarms list them.
func Metrics() []string { return transport.HubMetrics() }

// MaxBatchesPerSpoke bounds the batches one cycle reads from one spoke, so a
// spoke with a backlog does not hold the others back: the rest are read at the
// next cycles.
const MaxBatchesPerSpoke = 500

// metricsTimeout bounds the counting and writing of the metrics at the end of a cycle.
const metricsTimeout = 30 * time.Second

// Config is what an Ingestor reads and writes.
type Config struct {
	// Store is the hub's own bucket.
	Store transport.Store
	// Spokes are the direct spokes, JETS_HUB_SPOKES_JSON.
	Spokes []transport.Spoke
	// SilentAfter is JETS_HUB_SILENT_AFTER_MIN.
	SilentAfter time.Duration
	// Self is this hub's own stack_id in its parent's fleet when it is a spoke
	// of another hub (JETS_HUB_STACK_ID), and empty otherwise. A record naming
	// it as its origin or on its path would make a cycle, and is refused.
	Self string
	// MetricSuffix is the stack's suffix, JETS_HUB_METRIC_SUFFIX: each metric
	// is written as transport.HubMetricName(metric, MetricSuffix).
	MetricSuffix string
	// PutMetric writes one value of a metric, under the name given, which has
	// the suffix; nil writes it with awsi.LogMetricIn in MetricNamespace.
	PutMetric func(name string, count int) error
}

// PoolFunc returns the apiserver's current pool. The ingestion asks for it at
// each use, because a secret rotation replaces the pool and closes the one the
// loop was started with; until 2026-12-24 it kept that one, so after a rotation
// every cycle failed until the apiserver restarted.
type PoolFunc func() *pgxpool.Pool

// Ingestor runs the ingestion's cycles.
type Ingestor struct {
	pool PoolFunc
	cfg  Config
}

// New returns an Ingestor over pool and cfg.
func New(pool PoolFunc, cfg Config) *Ingestor {
	if cfg.PutMetric == nil {
		cfg.PutMetric = func(name string, count int) error {
			return awsi.LogMetricIn(MetricNamespace, name, nil, count)
		}
	}
	return &Ingestor{pool: pool, cfg: cfg}
}

// Report is what one cycle did.
type Report struct {
	// Ran is false when another task held the cycle's lock, and then nothing
	// else is set.
	Ran bool
	// Stored counts the batches stored, Envelopes their envelopes, and Refused
	// the objects refused.
	Stored, Envelopes, Refused int
	// The three metrics' values, as written.
	SilentSpokes, FailedRuns, FiringAlarms int
}

// newStore opens the hub's bucket; a test replaces it.
var newStore = func(ctx context.Context, bucket string) (transport.Store, error) {
	return s3store.New(ctx, bucket, "")
}

// startLoop starts the loop; a test replaces it.
var startLoop = func(ctx context.Context, in *Ingestor, every time.Duration) { go in.Loop(ctx, every) }

// Start starts the ingestion when this stack is a hub, and reports whether it
// did. With JETS_HUB_ENABLED unset, or false, it reads nothing else, opens
// nothing and starts nothing. A wrong setting, which the synth refuses first,
// or a hub with no JETS_HUB_SELF_BUCKET, is logged and nothing starts: the
// apiserver goes on without its ingestion.
func Start(ctx context.Context, pool PoolFunc) bool {
	h, isHub, err := transport.HubSettingsFromEnv()
	if err != nil {
		log.Printf("hub ingestion: not started: %v", err)
		return false
	}
	if !isHub {
		return false
	}
	bucket := os.Getenv(transport.EnvHubSelfBucket)
	if bucket == "" {
		log.Printf("hub ingestion: not started: %s=true and %s is not set; the stack's template sets it on a hub",
			transport.EnvHubEnabled, transport.EnvHubSelfBucket)
		return false
	}
	store, err := newStore(ctx, bucket)
	if err != nil {
		log.Printf("hub ingestion: not started: while opening the hub's bucket: %v", err)
		return false
	}
	in := New(pool, Config{
		Store:        store,
		Spokes:       h.Spokes,
		SilentAfter:  h.SilentAfter,
		Self:         os.Getenv(transport.EnvHubStackID),
		MetricSuffix: os.Getenv(transport.EnvHubMetricSuffix),
	})
	log.Printf("hub ingestion: started, every %v, for %d direct spoke(s)", h.IngestInterval, len(h.Spokes))
	startLoop(ctx, in, h.IngestInterval)
	return true
}

// Loop runs a cycle now and then every so often, until ctx is done. A cycle
// may run for at most every, and a cycle's failure, a panic included, is
// logged and the loop goes on.
func (in *Ingestor) Loop(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		in.runLogged(ctx, every)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (in *Ingestor) runLogged(ctx context.Context, timeout time.Duration) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("hub ingestion: the cycle panicked: %v\n%s", r, debug.Stack())
		}
	}()
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	rep, err := in.Cycle(cctx)
	if err != nil {
		log.Printf("hub ingestion: %v", err)
	}
	if rep.Ran && (rep.Stored > 0 || rep.Refused > 0 || err != nil) {
		log.Printf("hub ingestion: %d batch(es) stored, %d envelope(s), %d refused; %s=%d %s=%d %s=%d",
			rep.Stored, rep.Envelopes, rep.Refused, MetricSilentSpokes, rep.SilentSpokes,
			MetricFailedRuns, rep.FailedRuns, MetricFiringAlarms, rep.FiringAlarms)
	}
}

// Cycle runs one cycle: the registry, every direct spoke's new batches, and the
// three metrics. It returns with Ran false, and does nothing, when another task
// holds the cycle's lock. A spoke whose batches cannot be read, or stored, is
// left at its last batch and the cycle goes on with the others; the error
// returned names each such spoke.
func (in *Ingestor) Cycle(ctx context.Context) (Report, error) {
	var rep Report
	// The lock is transaction-scoped, on a transaction of its own held for the
	// cycle: it is released when the transaction ends, or when its connection
	// is lost, however the cycle ends.
	lockTx, err := in.pool().Begin(ctx)
	if err != nil {
		return rep, fmt.Errorf("while taking the cycle's lock: %w", err)
	}
	defer func() { _ = lockTx.Rollback(context.Background()) }()
	var locked bool
	if err := lockTx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1::int, $2::int)`, transport.LockClass, transport.LockIngest).Scan(&locked); err != nil {
		return rep, fmt.Errorf("while taking the cycle's lock: %w", err)
	}
	if !locked {
		return rep, nil
	}
	rep.Ran = true

	if err := in.seedRegistry(ctx); err != nil {
		return rep, fmt.Errorf("while updating %s.hub_spoke from %s: %w", "jetsapi", transport.EnvHubSpokesJSON, err)
	}
	direct := map[string]bool{}
	for _, s := range in.cfg.Spokes {
		direct[s.StackID] = true
	}
	failed := map[runID]bool{}
	var errs []error
	for _, s := range in.cfg.Spokes {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		if err := in.ingestSpoke(ctx, s, direct, &rep, failed); err != nil {
			errs = append(errs, fmt.Errorf("spoke %s: %w", s.StackID, err))
		}
		if err := in.sweepStrays(ctx, s, &rep); err != nil {
			errs = append(errs, fmt.Errorf("spoke %s: %w", s.StackID, err))
		}
	}
	rep.FailedRuns = len(failed)
	// The metrics are written even when the cycle ran out of time, so the
	// alarms get a count for it.
	mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), metricsTimeout)
	defer cancel()
	if err := in.writeMetrics(mctx, &rep); err != nil {
		errs = append(errs, err)
	}
	return rep, errors.Join(errs...)
}

// writeMetrics counts the silent stacks and the firing alarms of the fleet,
// and writes the three metrics.
func (in *Ingestor) writeMetrics(ctx context.Context, rep *Report) error {
	silent, firing, err := countFleet(ctx, in.pool(), in.cfg.SilentAfter)
	if err != nil {
		return fmt.Errorf("while counting the silent spokes and the firing alarms: %w", err)
	}
	rep.SilentSpokes, rep.FiringAlarms = silent, firing
	var errs []error
	for _, m := range []struct {
		name  string
		count int
	}{{MetricSilentSpokes, rep.SilentSpokes}, {MetricFailedRuns, rep.FailedRuns}, {MetricFiringAlarms, rep.FiringAlarms}} {
		if err := in.cfg.PutMetric(transport.HubMetricName(m.name, in.cfg.MetricSuffix), m.count); err != nil {
			errs = append(errs, fmt.Errorf("while writing the metric %s: %w", m.name, err))
		}
	}
	return errors.Join(errs...)
}
