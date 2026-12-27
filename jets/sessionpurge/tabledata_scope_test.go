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
// table.
func feedOf(t *testing.T, pool *pgxpool.Pool, client, tableName, table string) {
	t.Helper()
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.source_config (object_type, client, table_name, user_email, feed_profile_json)
		VALUES ($2, $1, $2, 'u@x', jsonb_build_object('claim_set', jsonb_build_object('table', $3::text)))`,
		client, tableName, table)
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
	// Session s<i> is of clients[i], whose feed is feed<i>.
	clients := []string{"acme", "acme_2", "acmeX2", "ac%", `q"u\o'te`, "ACME"}
	var all []string
	for i, c := range clients {
		id := fmt.Sprintf("s%d", i)
		all = append(all, id)
		purgetest.Seed(t, pool, purgetest.Session{ID: id, Client: c, Registered: true, LastUpdate: days(10),
			DomainTables: []string{"Claims"}})
		feedOf(t, pool, c, fmt.Sprintf("feed%d", i), "Claims")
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

// Each session is released by the runs that started after its own last_update:
// a run that covers its client but started before it does not count, whatever a
// later run of another client's did.
func TestPurgeTableDataHoldComparesEachSessionsOwnTime(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	createClaimSetSummary(t, pool)
	for id, age := range map[string]int{"early": 20, "late": 10} {
		purgetest.Seed(t, pool, purgetest.Session{ID: id, Client: "c1", Registered: true, LastUpdate: days(age),
			DomainTables: []string{"Claims"}})
	}
	feedOf(t, pool, "c1", "feed1", "Claims")
	runWithSummary(t, pool, "between", days(15), summaryOf(t, &detectrun.Scope{Clients: []string{"c1"}}, false))
	runWithSummary(t, pool, "other", days(5), summaryOf(t, &detectrun.Scope{Clients: []string{"c2"}}, false))
	if got := heldBy(t, pool); !slices.Equal(got, []string{"late"}) {
		t.Errorf("held %v, want late alone", got)
	}
}

// What a session's rows may be of decides the feeds a run must have read: every
// claim table that holds them, every feed of the session's client that names
// one, and, where the client has none, every feed that does.
func TestPurgeTableDataHoldNeedsEveryFeedTheRowsMayBeOf(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	createClaimSetSummary(t, pool)
	purgetest.Seed(t, pool, purgetest.Session{ID: "both", Client: "c1", Registered: true, LastUpdate: days(10),
		DomainTables: []string{"ClaimsA", "ClaimsB"}})
	purgetest.Seed(t, pool, purgetest.Session{ID: "nofeed", Client: "c3", Registered: true, LastUpdate: days(10),
		DomainTables: []string{"ClaimsB"}})
	feedOf(t, pool, "c1", "feedA", "ClaimsA")
	feedOf(t, pool, "c1", "feedB", "public.ClaimsB") // the same table as "ClaimsB"
	feedOf(t, pool, "c2", "feedC", "ClaimsB")
	for _, tc := range []struct {
		name  string
		scope detectrun.Scope
		held  []string
	}{
		{"one of two feeds replaced", detectrun.Scope{ProfilesFromFile: []string{"feedB"}}, []string{"both", "nofeed"}},
		{"another client's feed replaced", detectrun.Scope{ProfilesFromFile: []string{"feedC"}}, []string{"nofeed"}},
		{"the session's client", detectrun.Scope{Clients: []string{"c1"}}, []string{"nofeed"}},
		{"a client with no feed", detectrun.Scope{Clients: []string{"c3"}}, []string{"both", "nofeed"}},
		{"every client naming the table", detectrun.Scope{Clients: []string{"c1", "c2"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			purgetest.Exec(t, pool, `DELETE FROM jetsapi.agentic_detection_run`)
			runWithSummary(t, pool, "r", days(9), summaryOf(t, &tc.scope, false))
			if got := heldBy(t, pool); !slices.Equal(got, tc.held) {
				t.Errorf("held %v, want %v", got, tc.held)
			}
		})
	}
}
