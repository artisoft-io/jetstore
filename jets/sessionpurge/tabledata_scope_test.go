package sessionpurge

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/detectrun"
	"github.com/artisoft-io/jetstore/jets/agentic/observe"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// feedOf gives client a feed, tableName, whose profile names table as its claim
// table, declared long before the runs.
func feedOf(t *testing.T, pool *pgxpool.Pool, client, tableName, table string) {
	t.Helper()
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.source_config
		(object_type, client, table_name, user_email, feed_profile_json, last_update)
		VALUES ($2, $1, $2, 'u@x', jsonb_build_object('claim_set', jsonb_build_object('table', $3::text)), $4::timestamptz)`,
		client, tableName, table, days(100))
}

// deliveryOf registers a file of the feed tableName under session id, as client's,
// and returns the registration's key.
func deliveryOf(t *testing.T, pool *pgxpool.Pool, id, client, tableName string) (key int) {
	t.Helper()
	err := pool.QueryRow(ctx, `INSERT INTO jetsapi.input_registry
		(client, object_type, file_key, source_period_key, table_name, source_type, session_id, user_email)
		VALUES ($1, 'ObjectA', 'in/' || $3 || $2, 1, $3, 'file', $2, 'system') RETURNING key`,
		client, id, tableName).Scan(&key)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// runWithSummary records a feed_detect run that started at started and ended ok
// with summary, NULL when it is nil.
func runWithSummary(t *testing.T, pool *pgxpool.Pool, ref string, started time.Time, summary any) {
	t.Helper()
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.agentic_detection_run
		(task_ref, command, trigger, status, started_at, summary)
		VALUES ($1, 'feed_detect', 'command', 'ok', $2::timestamptz, $3)`, ref, started, summary)
}

// summaryOf is the summary feed_detect records for a run of the scope.
func summaryOf(t *testing.T, scope *detectrun.Scope, dry bool) string {
	t.Helper()
	res := observe.FeedProcessResult{Feeds: observe.FeedProcessFeeds{Scope: scope}}
	doc, err := json.Marshal(res.Summary(dry, observe.FeedProcessWritten{}))
	if err != nil {
		t.Fatal(err)
	}
	return string(doc)
}

// heldBy runs the table-data purge dry and returns the sessions it holds, sorted.
func heldBy(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	now := time.Now()
	report, err := PurgeTableData(ctx, tx, now.AddDate(0, 0, -7), now.AddDate(0, 0, -30), Options{DryRun: true})
	if err != nil {
		t.Fatalf("the purge failed: %v", err)
	}
	if report.Done+report.Held != report.Candidates {
		t.Errorf("report %+v; want every candidate held or done", report)
	}
	slices.Sort(report.HeldSessions)
	return report.HeldSessions
}

// A run releases the sessions whose feeds it read under their stored profiles
// and no other: by client, by the feeds a profile file replaced, and by both,
// over a claim table that several clients' feeds share. Client names compare
// exactly. A summary that cannot be read releases nothing and fails nothing.
func TestPurgeTableDataHoldReadsTheRunsScope(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	createClaimSetSummary(t, pool)
	// Session s<i> holds a delivery of feed<i>, which is clients[i]'s.
	clients := []string{"acme", "acme_2", "acmeX2", "ac%", `q"u\o'te`, "ACME"}
	var all []string
	for i, c := range clients {
		id := fmt.Sprintf("s%d", i)
		all = append(all, id)
		purgetest.Seed(t, pool, purgetest.Session{ID: id, Client: c, Registered: true, LastUpdate: days(10),
			DomainTables: []string{"Claims"}})
		feedOf(t, pool, c, fmt.Sprintf("feed%d", i), "Claims")
		deliveryOf(t, pool, id, c, fmt.Sprintf("feed%d", i))
	}
	but := func(released ...string) []string {
		return slices.DeleteFunc(slices.Clone(all), func(id string) bool { return slices.Contains(released, id) })
	}
	limited := func(clients ...string) *detectrun.Scope { return &detectrun.Scope{Clients: clients} }
	for _, tc := range []struct {
		name      string
		summaries []any
		held      []string
	}{
		{"no run", nil, all},
		{"an unscoped run", []any{summaryOf(t, nil, false)}, nil},
		{"a row from before scopes were recorded", []any{`{"dryRun":false,"mode":"window","clients":1}`}, nil},
		{"a row with no summary", []any{nil}, nil},
		{"an unscoped dry run", []any{summaryOf(t, nil, true)}, all},
		{"a dry run written with spaces", []any{`{ "dryRun" : true }`}, all},
		{"a scoped dry run", []any{summaryOf(t, limited("acme"), true)}, all},
		{"a client whose name begins others'", []any{summaryOf(t, limited("acme"), false)}, but("s0")},
		{"a client named with _", []any{summaryOf(t, limited("acme_2"), false)}, but("s1")},
		{"a client named with %", []any{summaryOf(t, limited("ac%"), false)}, but("s3")},
		{"a client named with quotes and a backslash", []any{summaryOf(t, limited(clients[4]), false)}, but("s4")},
		{"a client that does not exist", []any{summaryOf(t, limited("acm"), false)}, all},
		{"two clients in one run", []any{summaryOf(t, limited("acme", "ac%"), false)}, but("s0", "s3")},
		{"two clients in two runs", []any{summaryOf(t, limited("acme"), false), summaryOf(t, limited("ac%"), false)},
			but("s0", "s3")},
		{"a scoped run and a full one", []any{summaryOf(t, limited("acme"), false), summaryOf(t, nil, false)}, nil},
		{"a profile file, which replaces the profiles it names only",
			[]any{summaryOf(t, &detectrun.Scope{ProfilesFromFile: []string{"feed0", "nofeed"}}, false)}, []string{"s0"}},
		{"a client and a profile file", []any{summaryOf(t,
			&detectrun.Scope{Clients: []string{"acme", "ac%"}, ProfilesFromFile: []string{"feed0"}}, false)}, but("s3")},
		{"summaries that cannot be read", []any{`{"dryRun":false`, `not json`, `[1]`,
			`{"dryRun":false,"scope":"acme"}`, `{"dryRun":false,"scope":{"clients":"acme"}}`, "{\"mode\":\"\\u0000\",}"}, all},
		{"one that cannot be read, then a full run", []any{`not json`, summaryOf(t, nil, false)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			purgetest.Exec(t, pool, `DELETE FROM jetsapi.agentic_detection_run`)
			for i, s := range tc.summaries {
				runWithSummary(t, pool, fmt.Sprint(i), days(9-i), s)
			}
			if got := heldBy(t, pool); !slices.Equal(got, tc.held) {
				t.Errorf("held %v, want %v", got, tc.held)
			}
		})
	}
}

// Each session is released by the runs that started after its own rows were
// loaded: a run that covers its feed but started before does not count, whatever a
// later run of another client's did. A session registered first and loaded again
// last, by another run of it, waits for a run after that and holds no other back.
func TestPurgeTableDataHoldComparesEachSessionsOwnTime(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	createClaimSetSummary(t, pool)
	for id, age := range map[string]int{"again": 25, "early": 20, "late": 10} {
		purgetest.Seed(t, pool, purgetest.Session{ID: id, Client: "c1", Registered: true, LastUpdate: days(age),
			DomainTables: []string{"Claims"}})
	}
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_execution_status SET last_update = $1::timestamptz
		WHERE session_id = 'again'`, days(3))
	feedOf(t, pool, "c1", "feed1", "Claims")
	runWithSummary(t, pool, "between", days(15), summaryOf(t, &detectrun.Scope{Clients: []string{"c1"}}, false))
	runWithSummary(t, pool, "other", days(5), summaryOf(t, &detectrun.Scope{Clients: []string{"c2"}}, false))
	if got := heldBy(t, pool); !slices.Equal(got, []string{"again", "late"}) {
		t.Errorf("held %v, want again and late", got)
	}
}

// What a session's rows may be of decides the feeds a run must have read: in
// every claim table that holds them, the feeds naming it that the session's
// deliveries are of, and, where they are of none, every feed naming it. The
// deliveries are found as feed_detect finds them, from the session itself and
// from its runs, and the client they are registered and mapped under says nothing.
func TestPurgeTableDataHoldNeedsEveryFeedTheRowsMayBeOf(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	createClaimSetSummary(t, pool)
	seed := func(id, client string, tables ...string) int {
		return purgetest.Seed(t, pool, purgetest.Session{ID: id, Client: client, Registered: true, LastUpdate: days(10),
			DomainTables: tables})[0]
	}
	feedOf(t, pool, "c1", "feedA", "ClaimsA")
	feedOf(t, pool, "c1", "feedB", "public.ClaimsB") // the same table as "ClaimsB"
	feedOf(t, pool, "c2", "feedC", "ClaimsB")
	// Deliveries of feedA and of feedB, rows in the claim tables of both.
	seed("both", "c1", "ClaimsA", "ClaimsB")
	deliveryOf(t, pool, "both", "c1", "feedA")
	deliveryOf(t, pool, "both", "c1", "feedB")
	// No delivery of any feed.
	seed("nofeed", "c1", "ClaimsB")
	// Deliveries of c2's feed registered and mapped under c1, which has a feed on
	// the same claim table: one read by input session, one by main input.
	run := seed("byinput", "c1", "ClaimsB")
	deliveryOf(t, pool, "in1", "c1", "feedC")
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_execution_status SET input_session_id = 'in1' WHERE key = $1`, run)
	run = seed("bymain", "c1", "ClaimsB")
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_execution_status SET main_input_registry_key = $2 WHERE key = $1`,
		run, deliveryOf(t, pool, "in2", "c1", "feedC"))
	all := []string{"both", "byinput", "bymain", "nofeed"}
	for _, tc := range []struct {
		name  string
		scope *detectrun.Scope
		held  []string
	}{
		{"an unlimited run", nil, nil},
		{"one of two feeds replaced", &detectrun.Scope{ProfilesFromFile: []string{"feedB"}}, []string{"both", "nofeed"}},
		{"another client's feed replaced", &detectrun.Scope{ProfilesFromFile: []string{"feedC"}},
			[]string{"byinput", "bymain", "nofeed"}},
		{"the client the sessions are of", &detectrun.Scope{Clients: []string{"c1"}}, []string{"byinput", "bymain", "nofeed"}},
		{"the client of the deliveries' feed", &detectrun.Scope{Clients: []string{"c2"}}, []string{"both", "nofeed"}},
		{"a client with no feed", &detectrun.Scope{Clients: []string{"c3"}}, all},
		{"every client naming the table", &detectrun.Scope{Clients: []string{"c1", "c2"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			purgetest.Exec(t, pool, `DELETE FROM jetsapi.agentic_detection_run`)
			runWithSummary(t, pool, "r", days(9), summaryOf(t, tc.scope, false))
			if got := heldBy(t, pool); !slices.Equal(got, tc.held) {
				t.Errorf("held %v, want %v", got, tc.held)
			}
		})
	}
}

// A run read the deliveries registered by its as-of time: by its start where it
// records none, as a row from before this was read, or one after its start.
func TestClaimSetRunReadsToItsAsOfTime(t *testing.T) {
	started := time.Date(2026, 6, 1, 5, 0, 7, 500e6, time.UTC)
	for _, tc := range []struct {
		name, summary string
		want          time.Time
		ok            bool
	}{
		{"no summary", "", started, true},
		{"no as-of time", `{"dryRun":false}`, started, true},
		{"a null as-of time", `{"asOf":null}`, started, true},
		{"the zero time, a run that failed to begin", `{"asOf":"0001-01-01T00:00:00Z"}`, started, true},
		{"the daily run's, its clock to the second", `{"asOf":"2026-06-01T05:00:06Z"}`, started.Add(-1500 * time.Millisecond), true},
		{"the past", `{"asOf":"2026-05-01T00:00:00Z"}`, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), true},
		{"the past in another zone", `{"asOf":"2026-05-01T00:00:00-05:00"}`, time.Date(2026, 5, 1, 5, 0, 0, 0, time.UTC), true},
		{"the future", `{"asOf":"2027-01-01T00:00:00Z"}`, started, true},
		{"not a time", `{"asOf":"yesterday"}`, started, false},
		{"a dry run", `{"dryRun":true,"asOf":"2026-06-01T05:00:06Z"}`, started, false},
	} {
		run, ok := claimSetRunOf(started, tc.summary)
		if ok != tc.ok || (ok && !run.readTo.Equal(tc.want)) {
			t.Errorf("%s: read to %s, releases %v; want %s, %v", tc.name, run.readTo, ok, tc.want, tc.ok)
		}
	}
}

// A run releases the sessions of a feed whose source configuration was last saved
// before the time it read to, since it judged the feed from what was saved then. A
// feed saved after it holds its own deliveries, not those of another feed on the
// same claim table; and a session of no known delivery waits for every feed
// naming the table. A row with no last_update holds nothing.
func TestPurgeTableDataHoldReadsWhenTheFeedWasSaved(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	createClaimSetSummary(t, pool)
	for _, id := range []string{"ofA", "ofB", "unknown"} {
		purgetest.Seed(t, pool, purgetest.Session{ID: id, Client: "c1", Registered: true, LastUpdate: days(20),
			DomainTables: []string{"Claims"}})
	}
	feedOf(t, pool, "c1", "feedA", "Claims")
	feedOf(t, pool, "c2", "feedB", "Claims")
	deliveryOf(t, pool, "ofA", "c1", "feedA")
	deliveryOf(t, pool, "ofB", "c1", "feedB")
	purgetest.Exec(t, pool, `ALTER TABLE jetsapi.source_config ALTER COLUMN last_update DROP NOT NULL`)
	for _, tc := range []struct {
		name   string
		savedB any
		runs   []int // the days before now each run started
		held   []string
	}{
		{"saved before the run", days(10), []int{9}, nil},
		{"saved after the run", days(8), []int{9}, []string{"ofB", "unknown"}},
		{"saved between two runs", days(8), []int{9, 7}, nil},
		{"saved every day, the run after the save", days(0), []int{3, 2, 1}, []string{"ofB", "unknown"}},
		{"no last_update", nil, []int{9}, nil},
		{"no last_update and no run", nil, nil, []string{"ofA", "ofB", "unknown"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			purgetest.Exec(t, pool, `DELETE FROM jetsapi.agentic_detection_run`)
			purgetest.Exec(t, pool, `UPDATE jetsapi.source_config SET last_update = $1::timestamptz WHERE table_name = 'feedB'`,
				tc.savedB)
			for _, n := range tc.runs {
				runWithSummary(t, pool, fmt.Sprint(n), days(n), summaryOf(t, nil, false))
			}
			if got := heldBy(t, pool); !slices.Equal(got, tc.held) {
				t.Errorf("held %v, want %v", got, tc.held)
			}
		})
	}

	// A run as of a time before the save releases nothing of the feed, though it
	// started after it: the hold compares one time of a run, the one it read to.
	purgetest.Exec(t, pool, `DELETE FROM jetsapi.agentic_detection_run`)
	purgetest.Exec(t, pool, `UPDATE jetsapi.source_config SET last_update = $1::timestamptz WHERE table_name = 'feedB'`, days(8))
	asOf, _ := json.Marshal(days(15))
	runWithSummary(t, pool, "asof", days(7), `{"asOf":`+string(asOf)+`}`)
	if got, want := heldBy(t, pool), []string{"ofB", "unknown"}; !slices.Equal(got, want) {
		t.Errorf("held %v after a run as of a time before the save, want %v", got, want)
	}

	// Held or not, a session past RETENTION_DAYS is the session deletion's.
	purgetest.Exec(t, pool, `DELETE FROM jetsapi.agentic_detection_run`)
	now := time.Now()
	report, err := PurgeTableData(ctx, pool, now.AddDate(0, 0, -7), now.AddDate(0, 0, -19), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Candidates != 0 || report.Held != 0 {
		t.Errorf("report %+v; want no session held past the session's own clock", report)
	}
}

// The times compared are instants: a run's as-of time carries its zone, and the
// database writes the others in its own, which need not be UTC.
func TestPurgeTableDataHoldInADatabaseOfAnotherZone(t *testing.T) {
	for _, zone := range []string{"UTC", "Pacific/Honolulu", "Asia/Tokyo"} {
		t.Run(zone, func(t *testing.T) {
			pool := purgetest.DB(t, testDB)
			purgetest.Exec(t, pool, `DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET timezone = %L',
				current_database(), '`+zone+`'); END $$`)
			pool.Reset()
			createClaimSetSummary(t, pool)
			for id, hours := range map[string]int{"read": -1, "unread": 1} {
				purgetest.Seed(t, pool, purgetest.Session{ID: id, Client: "c1", Registered: true,
					LastUpdate: days(10).Add(time.Duration(hours) * time.Hour), DomainTables: []string{"Claims"}})
			}
			feedOf(t, pool, "c1", "feed1", "Claims")
			for minutes, want := range map[int][]string{30: {"unread"}, 90: nil} {
				purgetest.Exec(t, pool, `DELETE FROM jetsapi.agentic_detection_run`)
				runWithSummary(t, pool, "r", days(10).Add(time.Duration(minutes)*time.Minute), nil)
				if got := heldBy(t, pool); !slices.Equal(got, want) {
					t.Errorf("held %v after a run started at %d minutes, want %v", got, minutes, want)
				}
			}
			purgetest.Exec(t, pool, `DELETE FROM jetsapi.agentic_detection_run`)
			asOf, _ := json.Marshal(days(10).Truncate(time.Second))
			runWithSummary(t, pool, "r", days(1), `{"asOf":`+string(asOf)+`}`)
			if got := heldBy(t, pool); !slices.Equal(got, []string{"unread"}) {
				t.Errorf("held %v, want unread alone", got)
			}
			for minutes, want := range map[int][]string{-30: {"unread"}, 30: {"read", "unread"}} {
				purgetest.Exec(t, pool, `UPDATE jetsapi.source_config SET last_update = $1::timestamptz`,
					days(10).Add(time.Duration(minutes)*time.Minute))
				if got := heldBy(t, pool); !slices.Equal(got, want) {
					t.Errorf("the feed saved %d minutes after the time the run read to: held %v, want %v", minutes, got, want)
				}
			}
		})
	}
}
