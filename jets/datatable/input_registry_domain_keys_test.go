// The view jetsapi.input_registry_domain_key_check and its repair,
// RepairInputRegistryDomainKeys.
//
// Needs JETS_TEST_DSN; skipped otherwise. Locally:
//
//	docker run -d --rm -e POSTGRES_PASSWORD=pw -p 5497:5432 postgres:16
//	JETS_TEST_DSN=postgres://postgres:pw@localhost:5497/postgres \
//	  go test -count=1 ./jets/datatable/ -run DomainKey
package datatable

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// domainKeyCheckDB is a scratch database with the check view and these
// registrations:
//
//	T1 {Eligibility}           s1 PharmacyClaim           arrived before the keys were set: add Eligibility, delete PharmacyClaim
//	                           s2 PharmacyClaim, run read it: add Eligibility, keep PharmacyClaim
//	                           s6 PharmacyClaim, marked deleted: not live, not listed
//	                           s7 Eligibility              in line
//	T2 {A,B}                   s3 A, B                     in line
//	                           s8 A                        add B
//	T3 {}                      s4 X                        no domain key configured: not listed
//	T4 {Eligibility, override} s5 Eligibility              the override is not a domain key: in line
//	T5 {Eligibility}           s9 Eligibility, Other       delete Other
//	                           s10 Eligibility, Other, a run read Other: nothing to do, not listed
func domainKeyCheckDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := purgetest.DB(t, "domain_key_check")
	purgetest.Exec(t, pool, purgetest.ViewStatement(t, "input_registry_domain_key_check"))
	for _, sc := range []struct{ table, keys string }{
		{"T1", "{Eligibility}"}, {"T2", "{A,B}"}, {"T3", "{}"},
		{"T4", "{Eligibility,jets:hashing_override}"}, {"T5", "{Eligibility}"},
	} {
		purgetest.Exec(t, pool, `INSERT INTO jetsapi.source_config
			(object_type, client, org, automated, table_name, domain_keys, user_email)
			VALUES ($1, 'C', 'O', 0, $1, $2, 'test')`, sc.table, sc.keys)
	}
	register := func(table, session, objectType string, deleted bool) int {
		var key int
		err := pool.QueryRow(context.Background(), `INSERT INTO jetsapi.input_registry
			(client, org, object_type, file_key, source_period_key, table_name, source_type,
			 schema_provider_json, session_id, user_email, deleted_at)
			VALUES ('C', 'O', $3, 'in/'||$1||'/'||$2||'.csv', 1, $1, 'file', '{"p":1}', $2, 'system',
			        CASE WHEN $4 THEN now() END)
			RETURNING key`, table, session, objectType, deleted).Scan(&key)
		if err != nil {
			t.Fatalf("registering %s %s %s: %v", table, session, objectType, err)
		}
		return key
	}
	readBy := func(key int, merged bool) {
		main, mergedKeys := key, []int{}
		if merged {
			main, mergedKeys = 0, []int{key}
		}
		purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_execution_status
			(pipeline_config_key, main_input_registry_key, merged_input_registry_keys, client,
			 process_name, main_object_type, session_id, source_period_key, status, user_email)
			VALUES (1, $1, $2, 'C', 'p', 'PharmacyClaim', $3, 1, 'completed', 'system')`,
			main, mergedKeys, "run-"+strconv.Itoa(key))
	}
	register("T1", "s1", "PharmacyClaim", false)
	readBy(register("T1", "s2", "PharmacyClaim", false), false)
	register("T1", "s6", "PharmacyClaim", true)
	register("T1", "s7", "Eligibility", false)
	register("T2", "s3", "A", false)
	register("T2", "s3", "B", false)
	register("T2", "s8", "A", false)
	register("T3", "s4", "X", false)
	register("T4", "s5", "Eligibility", false)
	register("T5", "s9", "Eligibility", false)
	register("T5", "s9", "Other", false)
	register("T5", "s10", "Eligibility", false)
	readBy(register("T5", "s10", "Other", false), true)
	return pool
}

// listed is the check view's rows, as "table session registered->configured".
func listed(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT table_name, session_id,
		registered_domain_keys, configured_domain_keys
		FROM jetsapi.input_registry_domain_key_check ORDER BY table_name, session_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var table, session, registered, configured string
		if err = rows.Scan(&table, &session, &registered, &configured); err != nil {
			t.Fatal(err)
		}
		out = append(out, table+" "+session+" "+registered+"->"+configured)
	}
	return out
}

// domainKeysOf is the live domain keys of a registration, sorted.
func domainKeysOf(t *testing.T, pool *pgxpool.Pool, table, session string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT object_type FROM jetsapi.input_registry
		WHERE table_name = $1 AND session_id = $2 AND deleted_at IS NULL ORDER BY object_type`, table, session)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err = rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		out = append(out, k)
	}
	return out
}

func TestDomainKeyCheckListsWhatARepairChanges(t *testing.T) {
	pool := domainKeyCheckDB(t)
	got := listed(t, pool)
	want := []string{
		"T1 s1 PharmacyClaim->Eligibility",
		"T1 s2 PharmacyClaim->Eligibility",
		"T2 s8 A->A,B",
		"T5 s9 Eligibility,Other->Eligibility",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("the check lists\n  %v\nwant\n  %v", got, want)
	}
}

func TestDomainKeyRepairOfOneSourceConfig(t *testing.T) {
	pool := domainKeyCheckDB(t)
	repair, err := RepairInputRegistryDomainKeys(context.Background(), pool, "T1", "ann@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if repair.Registrations != 2 || repair.Added != 2 || repair.Deleted != 1 ||
		!slices.Equal(repair.Kept, []string{"T1, session s2, domain key PharmacyClaim"}) {
		t.Fatalf("repair = %+v", repair)
	}
	for session, want := range map[string][]string{
		"s1": {"Eligibility"},
		"s2": {"Eligibility", "PharmacyClaim"},
		"s7": {"Eligibility"},
	} {
		if got := domainKeysOf(t, pool, "T1", session); !slices.Equal(got, want) {
			t.Errorf("T1 %s has %v, want %v", session, got, want)
		}
	}
	// The added row is a copy of the registration's: file, period, provider.
	var fileKey, provider, user string
	var period int
	if err = pool.QueryRow(context.Background(), `SELECT file_key, source_period_key, schema_provider_json, user_email
		FROM jetsapi.input_registry WHERE table_name = 'T1' AND session_id = 's1' AND object_type = 'Eligibility'`).
		Scan(&fileKey, &period, &provider, &user); err != nil {
		t.Fatal(err)
	}
	if fileKey != "in/T1/s1.csv" || period != 1 || provider != `{"p":1}` || user != "ann@example.com" {
		t.Errorf("added row: file %q, period %d, provider %q, user %q", fileKey, period, provider, user)
	}
	// The marked registration is left marked, and the other tables untouched.
	if got := listed(t, pool); !slices.Equal(got, []string{"T2 s8 A->A,B", "T5 s9 Eligibility,Other->Eligibility"}) {
		t.Fatalf("after repairing T1 the check lists %v", got)
	}
	var marked int
	if err = pool.QueryRow(context.Background(), `SELECT count(*) FROM jetsapi.input_registry
		WHERE table_name = 'T1' AND session_id = 's6' AND deleted_at IS NOT NULL`).Scan(&marked); err != nil || marked != 1 {
		t.Fatalf("the marked registration: %d rows marked, %v", marked, err)
	}
	if !strings.Contains(repair.Message(), "kept") {
		t.Errorf("message %q does not name the kept row", repair.Message())
	}
}

func TestDomainKeyRepairOfEverySourceConfig(t *testing.T) {
	pool := domainKeyCheckDB(t)
	repair, err := RepairInputRegistryDomainKeys(context.Background(), pool, "", "ann@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if repair.Registrations != 4 || repair.Added != 3 || repair.Deleted != 2 || len(repair.Kept) != 1 {
		t.Fatalf("repair = %+v", repair)
	}
	if got := listed(t, pool); len(got) != 0 {
		t.Fatalf("after the repair the check lists %v", got)
	}
	for _, c := range []struct {
		table, session string
		want           []string
	}{
		{"T2", "s8", []string{"A", "B"}},
		{"T5", "s9", []string{"Eligibility"}},
		{"T5", "s10", []string{"Eligibility", "Other"}},
		{"T3", "s4", []string{"X"}},
	} {
		if got := domainKeysOf(t, pool, c.table, c.session); !slices.Equal(got, c.want) {
			t.Errorf("%s %s has %v, want %v", c.table, c.session, got, c.want)
		}
	}
	// A second repair finds nothing to do.
	again, err := RepairInputRegistryDomainKeys(context.Background(), pool, "", "ann@example.com")
	if err != nil || again.Registrations != 0 || again.Message() != "No file registration needed a repair." {
		t.Fatalf("second repair = %+v, %v", again, err)
	}
}
