package datatable

// A registered input that starts no pipeline says why, in the log, naming its
// file key and the domain key it is registered under. It said nothing: a
// process_input naming the file's object type rather than the domain key
// matched nothing and the start returned without a word. The tests skip unless
// JETS_TEST_DSN is set; see the header of scratch_postgres_test.go.

import (
	"bytes"
	"context"
	"log"
	"os"
	"strconv"
	"strings"
	"testing"
)

// startNotStartedFixture creates the three tables the start reads before it
// would write, and registers one input under domain key "MemberKey" for the
// file key it returns, with its input_registry key.
func startNotStartedFixture(t *testing.T) (*DataTableContext, int, string) {
	t.Helper()
	pool := createTablesFromSchema(t, "input_registry", "process_input", "pipeline_config")
	ctx := &DataTableContext{Dbpool: pool}
	fileKey := "client=C1/org=O1/object_type=Member/2026/members.txt"
	var irKey int
	err := pool.QueryRow(context.Background(),
		`INSERT INTO jetsapi.input_registry
			(client, org, object_type, file_key, source_period_key, table_name, source_type, session_id, user_email)
		 VALUES ('C1', 'O1', 'MemberKey', $1, 7, 'c1_o1_member', 'file', '100', 'system') RETURNING key`,
		fileKey).Scan(&irKey)
	if err != nil {
		t.Fatalf("seeding input_registry: %v", err)
	}
	return ctx, irKey, fileKey
}

func seedProcessInput(t *testing.T, ctx *DataTableContext, objectType string) int {
	t.Helper()
	var key int
	err := ctx.Dbpool.QueryRow(context.Background(),
		`INSERT INTO jetsapi.process_input (client, org, object_type, table_name, source_type, entity_rdf_type, user_email)
		 VALUES ('C1', 'O1', $1, 'c1_o1_member', 'file', 'ex:Member', 'system') RETURNING key`,
		objectType).Scan(&key)
	if err != nil {
		t.Fatalf("seeding process_input: %v", err)
	}
	return key
}

// captureLog returns what f logs.
func captureLog(t *testing.T, f func()) string {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	f()
	return buf.String()
}

func wantAll(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("the log does not say %q:\n%s", w, got)
		}
	}
}

// The case found in the field: process_input names the file's object type, the
// input is registered under the domain key, and nothing matches.
func TestStartNoProcessInputSaysSo(t *testing.T) {
	ctx, irKey, fileKey := startNotStartedFixture(t)
	piKey := seedProcessInput(t, ctx, "Member")
	var err error
	out := captureLog(t, func() {
		err = ctx.StartPipelinesForInputRegistryV2(irKey, 7, "100", "C1", "MemberKey", fileKey, "")
	})
	if err != nil {
		t.Fatalf("StartPipelinesForInputRegistryV2: %v", err)
	}
	wantAll(t, out,
		"WARNING", "no pipeline started", `file_key "`+fileKey+`"`,
		"no process_input row matches", `object_type "MemberKey"`, `table_name "c1_o1_member"`,
		"must name the domain key",
		// the process_input row a reader compares it with
		`object_type "Member"`)
	if !strings.Contains(out, strconv.Itoa(piKey)+": object_type") {
		t.Errorf("the log does not list process_input %d:\n%s", piKey, out)
	}
}

// process_input matches, but no automated pipeline takes it.
func TestStartNoAutomatedPipelineSaysSo(t *testing.T) {
	ctx, irKey, fileKey := startNotStartedFixture(t)
	piKey := seedProcessInput(t, ctx, "MemberKey")
	_, err := ctx.Dbpool.Exec(context.Background(),
		`INSERT INTO jetsapi.pipeline_config (process_name, client, process_config_key, main_process_input_key,
			main_object_type, main_source_type, automated, user_email)
		 VALUES ('LoadMembers', 'C1', 1, $1, 'MemberKey', 'file', 0, 'system')`, piKey)
	if err != nil {
		t.Fatalf("seeding pipeline_config: %v", err)
	}
	out := captureLog(t, func() {
		err = ctx.StartPipelinesForInputRegistryV2(irKey, 7, "100", "C1", "MemberKey", fileKey, "")
	})
	if err != nil {
		t.Fatalf("StartPipelinesForInputRegistryV2: %v", err)
	}
	wantAll(t, out, "WARNING", "no pipeline started", `file_key "`+fileKey+`"`, `domain key "MemberKey"`,
		"no pipeline_config with automated = 1")
}

// An automated pipeline takes it with a merged input not yet registered for the
// period: an ordinary wait, logged without a warning.
func TestStartWaitingForMergedInputSaysSo(t *testing.T) {
	ctx, irKey, fileKey := startNotStartedFixture(t)
	piKey := seedProcessInput(t, ctx, "MemberKey")
	otherKey := seedProcessInput(t, ctx, "ClaimKey")
	_, err := ctx.Dbpool.Exec(context.Background(),
		`INSERT INTO jetsapi.pipeline_config (process_name, client, process_config_key, main_process_input_key,
			merged_process_input_keys, main_object_type, main_source_type, automated, user_email)
		 VALUES ('JoinMembers', 'C1', 1, $1, ARRAY[$2::int], 'MemberKey', 'file', 1, 'system')`, piKey, otherKey)
	if err != nil {
		t.Fatalf("seeding pipeline_config: %v", err)
	}
	out := captureLog(t, func() {
		err = ctx.StartPipelinesForInputRegistryV2(irKey, 7, "100", "C1", "MemberKey", fileKey, "")
	})
	if err != nil {
		t.Fatalf("StartPipelinesForInputRegistryV2: %v", err)
	}
	wantAll(t, out, "no pipeline started", `file_key "`+fileKey+`"`, "waiting for another input of source period 7",
		"JoinMembers (process_input "+strconv.Itoa(otherKey)+")")
	if strings.Contains(out, "WARNING") {
		t.Errorf("a pipeline waiting for its other input is logged as a warning:\n%s", out)
	}
}
