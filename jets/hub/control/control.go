// Package control is the hub's pulled control and its released results: a hub
// proposes a runbook run to one of its direct spokes, and the spoke decides.
//
// **Nothing listens on a spoke.** A hub writes a request into its own bucket,
// under spokes/<stack_id>/requests/ (Hub.Propose). The spoke polls that prefix
// over its own outbound connection (Spoke.Cycle), and answers each request
// once, with an ack under acks/: accepted with the run it started, or refused
// with a class. When a person at the spoke releases the run, the spoke writes
// its result under results/. The hub reads both (Hub.Cycle) into
// jetsapi.hub_ack and jetsapi.hub_runbook_result and moves its
// jetsapi.hub_request on.
//
// **The spoke decides what runs.**
//
//   - Its workspace names the runbooks a hub may request, in
//     hub/allowed_requests.json (package allowed). A runbook the list does not
//     name is refused as not_permitted, and with no list every request is.
//   - A run starts through the runbook executor's StartRun, as the hub control
//     user (datatable.RunbookHubControlUser), a user the poll creates (identity.go) who cannot sign in
//     and holds runbook_execute and jetstore_read only. Each step checks its
//     capability when it runs, as it does for a person, so a step that needs
//     more pauses the run for a person.
//   - A ddl still stops for a person's Accept, as does a pipeline step or a
//     compile that asks for confirmation: they run as the person who accepts.
//   - Nothing leaves before a person releases the run, and the result carries
//     what jets/hub/contract names: each step's id, type, status, row count
//     and assert outcome, the releaser's role, and the steps' rows only when
//     the releaser chose to send them. No SQL, no preview, no bound value and
//     no email.
//   - **Only a run a hub requested is ever sent to the hub**: the result is
//     built from a run joined to the request that started it, and started by
//     the hub control user.
//
// **Control goes one hop.** A hub proposes only to a spoke of its own
// JETS_HUB_SPOKES_JSON, and the contract refuses a control record with a path.
//
// **Off by default.** The spoke's poll starts when the stack is a spoke
// (JETS_HUB_STACK_ID and JETS_HUB_BUCKET) and JETS_HUB_POLL_INTERVAL_MIN is
// set; the hub's intake when JETS_HUB_ENABLED is true. With neither, Start
// starts nothing, creates no user or role (identity.go) and installs no
// release hook (TestNothingStartsWithTheSettingsUnset).
//
// Each loop runs its cycles under a PostgreSQL advisory lock of its own
// (lockClass), so two apiserver tasks during a rollout do not both run one,
// and logs and goes on when the bucket cannot be reached.
package control

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/artisoft-io/jetstore/jets/hub/transport/s3store"
	"github.com/artisoft-io/jetstore/jets/user"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ServiceUser is the identity a run a hub requested starts as, on a spoke.
const ServiceUser = datatable.RunbookHubControlUser

// RequestCapability is the hub user's authority to propose a run to a spoke
// (jets_init_db.sql).
const RequestCapability = "hub_request"

// lockClass is the first key of the control loops' advisory locks: the class
// the hub's loops share ("HUB", lockClass in jets/hub/ingest), whose second
// keys are 1 for the ingestion and 2 for the publisher.
const lockClass int32 = 0x48554200

// The second keys of the control loops' locks.
const (
	lockSpokePoll int32 = 3
	lockHubIntake int32 = 4
)

// PoolFunc returns the apiserver's current pool: a secret rotation replaces
// it (datatable.RunbookExecutor.Pool).
type PoolFunc func() *pgxpool.Pool

// withLock runs fn while this task holds the advisory lock (lockClass, id) on
// a connection of its own, and does not run it when another task holds it. The
// lock is released before the connection is closed (as the runbook executor's
// releaseConn does), so the next cycle's try does not find it still held.
func withLock(ctx context.Context, pool *pgxpool.Pool, id int32, fn func() error) (ran bool, err error) {
	c, err := pool.Acquire(ctx)
	if err != nil {
		return false, fmt.Errorf("while acquiring a connection: %v", err)
	}
	conn := c.Hijack()
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if ran {
			_, _ = conn.Exec(cctx, `SELECT pg_advisory_unlock($1::int, $2::int)`, lockClass, id)
		}
		conn.Close(cctx)
	}()
	var locked bool
	if err = conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1::int, $2::int)`, lockClass, id).Scan(&locked); err != nil {
		return false, err
	}
	if !locked {
		return false, nil
	}
	ran = true
	return true, fn()
}

// loop runs cycle every interval, and when woken, until ctx ends. A cycle that
// fails is logged; the next one runs as usual.
func loop(ctx context.Context, name string, interval time.Duration, wake <-chan struct{}, cycle func(context.Context) error) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := runCycle(ctx, cycle); err != nil {
			log.Printf("hub control: %s: %v", name, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-wake:
		}
	}
}

func runCycle(ctx context.Context, cycle func(context.Context) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return cycle(ctx)
}

// Started says which loops Start started.
type Started struct {
	Poll   bool
	Intake bool
}

var (
	hubMu      sync.Mutex
	currentHub *Hub
)

// CurrentHub is the hub's control, nil on a stack that is not a hub. The
// apiserver's /hubRequest route reads it.
func CurrentHub() *Hub {
	hubMu.Lock()
	defer hubMu.Unlock()
	return currentHub
}

func setHub(h *Hub) {
	hubMu.Lock()
	defer hubMu.Unlock()
	currentHub = h
}

// Start starts the spoke's poll and the hub's intake, each only when its
// settings are set, and installs the release hook on exec for the spoke. It
// returns at once. A setting that does not parse is logged, and that side does
// not start.
func Start(ctx context.Context, exec *datatable.RunbookExecutor) Started {
	return start(ctx, exec, func(ctx context.Context, bucket, region string) (transport.Store, error) {
		return s3store.New(ctx, bucket, region)
	})
}

type storeFactory func(ctx context.Context, bucket, region string) (transport.Store, error)

// startPoll starts a spoke's poll for its hub's requests, when the spoke's
// settings and its poll interval are set, after ensuring the identity its runs
// start as.
func startPoll(ctx context.Context, exec *datatable.RunbookExecutor, newStore storeFactory) bool {
	spokeSettings, isSpoke, err := transport.SpokeSettingsFromEnv()
	if err != nil {
		log.Printf("hub control: the spoke's settings: %v; the poll for requests is not started", err)
	}
	if !isSpoke || spokeSettings.PollInterval <= 0 {
		return false
	}
	store, err := newStore(ctx, spokeSettings.Bucket, spokeSettings.BucketRegion)
	if err != nil {
		log.Printf("hub control: the parent hub's bucket: %v; the poll for requests is not started", err)
		return false
	}
	if err = EnsureServiceIdentity(ctx, exec.Pool()); err != nil {
		log.Printf("hub control: the %s user: %v; the poll for requests is not started", ServiceUser, err)
		return false
	}
	s := NewSpoke(exec.Pool, store, spokeSettings.StackID, exec)
	exec.SetReleaseHook(func(int64) { s.Wake() })
	go loop(ctx, "poll for requests", spokeSettings.PollInterval, s.wake, s.Cycle)
	log.Printf("hub control: polling for requests every %v as spoke %s", spokeSettings.PollInterval, spokeSettings.StackID)
	return true
}

func start(ctx context.Context, exec *datatable.RunbookExecutor, newStore storeFactory) Started {
	var started Started
	if exec == nil {
		return started
	}
	started.Poll = startPoll(ctx, exec, newStore)
	hubSettings, isHub, err := transport.HubSettingsFromEnv()
	if err != nil {
		log.Printf("hub control: the hub's settings: %v; the intake of acks and results is not started", err)
	}
	if isHub {
		bucket := os.Getenv(transport.EnvHubSelfBucket)
		if bucket == "" {
			log.Printf("hub control: %s is not set; the intake of acks and results is not started", transport.EnvHubSelfBucket)
			return started
		}
		store, err := newStore(ctx, bucket, "")
		if err != nil {
			log.Printf("hub control: the hub's bucket: %v; the intake of acks and results is not started", err)
			return started
		}
		h := NewHub(exec.Pool, store, hubSettings.Spokes)
		setHub(h)
		go loop(ctx, "intake of acks and results", hubSettings.IngestInterval, nil, h.Cycle)
		started.Intake = true
		log.Printf("hub control: reading the acks and results of %d spoke(s) every %v", len(hubSettings.Spokes), hubSettings.IngestInterval)
	}
	return started
}

// tokenPattern is the contract's token (released_by_role, requested_by_role).
var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9._:+*$-]{1,128}$`)

// roleOf is a user's role as the contract carries it: the user's roles that
// are tokens, sorted and joined with '+', or "admin" for the installation's
// administrator. Nil when the user has no such role, or when the join is over
// a token's length. Never the email.
func roleOf(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, email string) *string {
	if email != "" && email == user.AdminEmail {
		s := "admin"
		return &s
	}
	var roles []string
	if err := q.QueryRow(ctx, `SELECT encrypted_roles FROM jetsapi.users WHERE user_email = $1`, email).Scan(&roles); err != nil {
		return nil
	}
	var kept []string
	for _, r := range roles {
		if tokenPattern.MatchString(r) && !strings.Contains(r, "+") {
			kept = append(kept, r)
		}
	}
	sort.Strings(kept)
	s := strings.Join(kept, "+")
	if !tokenPattern.MatchString(s) {
		return nil
	}
	return &s
}

// workspaceRoot is the active workspace's root, where its runbooks and its
// allowed list are read.
func workspaceRoot() (root, name string) {
	name = os.Getenv("WORKSPACE")
	return filepath.Join(strings.TrimSpace(os.Getenv("WORKSPACES_HOME")), name), name
}
