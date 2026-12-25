// Package publish is a spoke's hub publisher: a loop in the apiserver that sends
// the hub contract's telemetry (jets/hub/contract) to the stack's parent hub, as
// batches under spokes/<account>/<stack_id>/telemetry/ in the parent's bucket
// (jets/hub/transport).
//
// It starts only when the stack is a spoke with a publish interval:
// JETS_HUB_STACK_ID, JETS_HUB_BUCKET and JETS_HUB_PUBLISH_INTERVAL_MIN all set
// (transport.SpokeSettingsFromEnv). With them unset Start starts nothing.
//
// Each cycle, under a PostgreSQL advisory lock so two apiserver tasks during a
// rollout do not both run it (transport.LockClass, transport.LockPublish), it sends:
//
//   - fleet_state, every cycle: the stack's versions, and the hub's heartbeat;
//   - pipeline_run, for each run whose last_update is after the last cycle's
//     start less a day (runLookBack), read as UTC, with org from the run's main
//     input's input_registry row, unless the ledger holds it as sent with the
//     fields it has now: so a run whose status transaction committed after a
//     cycle passed it is sent by the next, and a run is sent again only when a
//     field sent changes; the hub upserts it;
//   - alarm_state, for the stack's own alarms (JETS_HUB_ALARM_NAMES, which the
//     CDK sets), when an alarm's state changes and every alarm at least once a
//     day; never the state reason;
//   - detection, for each anomaly and causal hypothesis not sent yet, once;
//   - on a hub that is also a spoke, the telemetry its own spokes sent it, read
//     back from its hub_<kind> tables and forwarded with the origin kept and this
//     stack appended to the path (contract.Forward), narrowed to
//     JETS_HUB_FORWARD_KINDS (contract.Narrow). Control kinds are never
//     forwarded, and nothing is totalled.
//
// Every record goes through the contract's encoder, which applies small-count
// suppression (contract.SuppressionFromEnv, read each cycle). A record the
// encoder refuses is dropped and logged by its kind and refusal class, so one
// bad row cannot hold the others back.
//
// A watermark, and the ledger of runs, alarms and detections sent, advance only
// after every batch of the cycle was written. A cycle that cannot reach the
// bucket logs it and records the error's class (never its text, which could
// quote data) in jetsapi.spoke_publish_state, and the next cycle sends the
// window again. Nothing here stops the apiserver.
package publish

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/artisoft-io/jetstore/jets/hub/transport/s3store"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Publisher sends one stack's telemetry to its parent hub. Make one with FromEnv,
// or set the fields (a test does); Cycle runs one cycle and Run runs the loop.
type Publisher struct {
	// DB returns the apiserver's current pool, asked for at each use: a secret
	// rotation replaces the pool and closes the one the publisher was started
	// with. Until 2026-12-24 the publisher kept that one, so after a rotation
	// it sent nothing until the apiserver restarted.
	DB      func() *pgxpool.Pool
	Store   transport.Store
	StackID string
	// Account is the stack's own AWS account, JETS_HUB_SELF_ACCOUNT: with
	// StackID, the prefix the batches are written under (transport.Address).
	Account string
	// JetstoreVersion and WorkspaceName are fleet_state's required fields:
	// JETS_VERSION and WORKSPACE. A cycle where either is empty sends no
	// fleet_state, and logs the refusal.
	JetstoreVersion string
	WorkspaceName   string
	// Alarms reads the stack's alarms; nil sends no alarm_state and records
	// not_configured on its stream.
	Alarms AlarmSource
	// Forward is the kinds forwarded to the parent on a hub that is also a
	// spoke; nil on a stack that is not a hub.
	Forward *contract.KindSet
	// Suppression is the small-count policy, read at each cycle; nil reads
	// contract.SuppressionFromEnv, which suppresses unless the deployment set
	// JETS_HUB_NO_ACO_DATA=true.
	Suppression func() contract.Suppression
	// Now is the clock for sent_at and the ledger; nil is time.Now.
	Now func() time.Time
}

// Start starts the publisher in its own goroutine when the stack is a spoke with
// a publish interval, and reports whether it did. With the settings unset it
// starts nothing and logs nothing. Wrong settings are logged and start nothing:
// the synth refuses them, so they are reached only by a hand-edited task.
func Start(ctx context.Context, db func() *pgxpool.Pool) bool {
	p, interval, err := FromEnv(ctx, db)
	if err != nil {
		log.Printf("hub publisher: not started: %v", err)
		return false
	}
	if p == nil {
		return false
	}
	go p.Run(ctx, interval)
	log.Printf("hub publisher: started, stack %s, every %v", p.StackID, interval)
	return true
}

// FromEnv makes the publisher the deployment's settings ask for: nil, with no
// error, when the stack is not a spoke or has no publish interval.
func FromEnv(ctx context.Context, db func() *pgxpool.Pool) (*Publisher, time.Duration, error) {
	s, ok, err := transport.SpokeSettingsFromEnv()
	if err != nil {
		return nil, 0, err
	}
	if !ok || s.PublishInterval == 0 {
		return nil, 0, nil
	}
	addr, err := s.Address()
	if err != nil {
		return nil, 0, err
	}
	store, err := s3store.New(ctx, s.Bucket, s.BucketRegion)
	if err != nil {
		return nil, 0, fmt.Errorf("while opening the parent hub's bucket: %v", err)
	}
	p := &Publisher{
		DB:              db,
		Store:           store,
		StackID:         addr.StackID,
		Account:         addr.Account,
		JetstoreVersion: os.Getenv("JETS_VERSION"),
		WorkspaceName:   os.Getenv("WORKSPACE"),
	}
	if names := ParseAlarmNames(os.Getenv(transport.EnvHubAlarmNames)); len(names) > 0 {
		cw, err := NewCloudWatchAlarms(ctx, names)
		if err != nil {
			log.Printf("hub publisher: the stack's alarms will not be sent: %v", err)
		} else {
			p.Alarms = cw
		}
	} else {
		log.Printf("hub publisher: %s is not set, so the stack's alarms will not be sent", transport.EnvHubAlarmNames)
	}
	_, isHub, err := transport.HubSettingsFromEnv()
	switch {
	case err != nil:
		log.Printf("hub publisher: the hub's settings are wrong, so nothing will be forwarded: %v", err)
	case isHub:
		kinds, err := contract.ForwardKindsFromEnv()
		if err != nil {
			log.Printf("hub publisher: nothing will be forwarded: %v", err)
		} else {
			p.Forward = &kinds
		}
	}
	return p, s.PublishInterval, nil
}

// ParseAlarmNames reads JETS_HUB_ALARM_NAMES: names separated by commas, empty
// items and repeats dropped.
func ParseAlarmNames(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range strings.Split(raw, ",") {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// firstCycleAfter is how long Run waits before its first cycle, at most: long
// enough for the apiserver to finish starting, short enough that a restarted
// stack's heartbeat is not a whole interval late.
const firstCycleAfter = time.Minute

// maxCycleTime bounds a cycle, so a bucket that does not answer does not hold
// the lock until the next cycle is due.
const maxCycleTime = 10 * time.Minute

// Run runs a cycle every interval until ctx is done. A cycle's failure, or its
// panic, is logged and the loop goes on.
func (p *Publisher) Run(ctx context.Context, interval time.Duration) {
	timer := time.NewTimer(min(interval, firstCycleAfter))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		p.runOnce(ctx, min(interval, maxCycleTime))
		timer.Reset(interval)
	}
}

func (p *Publisher) runOnce(ctx context.Context, limit time.Duration) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("hub publisher: a cycle panicked: %v", r)
		}
	}()
	cctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	r, err := p.Cycle(cctx)
	switch {
	case err != nil:
		log.Printf("hub publisher: the cycle failed (%s)", ErrorClass(err))
	case r.Skipped:
		log.Printf("hub publisher: another apiserver task is publishing; cycle skipped")
	default:
		log.Printf("hub publisher: %d batch(es), %s", len(r.Batches), r.summary())
	}
}
