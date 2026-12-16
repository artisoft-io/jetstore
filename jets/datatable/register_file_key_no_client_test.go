package datatable

import (
	"net/http"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/compute_pipes"
)

// A file key with no client is staged, so it shows among the files that
// arrived, and registers nothing: it is skipped as no_client, with no session
// and no input_registry row. It was skipped as no_source_config until
// 2026-12-13, and a source_config of client "" would have registered it.
func TestRegisterFileKeysSkipsAFileOfNoClient(t *testing.T) {
	ctx := registerFileKeysFixture(t)
	seedSource(t, ctx, "Claims", 0, "{Claims}")
	noClient := map[string]any{"object_type": "Claims", "file_key": "org=" + testOrg + "/object_type=Claims/x.csv"}
	emptyClient := map[string]any{"client": "", "object_type": "Claims", "file_key": "client=/object_type=Claims/y.csv"}
	res, status, err := ctx.RegisterFileKeys(&RegisterFileKeyAction{
		Action: "register_keys", Data: []map[string]any{noClient, emptyClient}, NoAutomatedLoad: true,
	}, "")
	if err != nil || status != http.StatusOK {
		t.Fatalf("status %d, err %v; want 200", status, err)
	}
	if n, _ := (*res)["registered"].(int); n != 0 {
		t.Errorf("registered = %v, want 0", (*res)["registered"])
	}
	skipped, _ := (*res)["skipped"].([]fileKeySkip)
	if len(skipped) != 2 || skipped[0].Reason != skipNoClient || skipped[1].Reason != skipNoClient {
		t.Fatalf("skipped = %+v, want both rows as %s", skipped, skipNoClient)
	}
	for _, row := range []map[string]any{noClient, emptyClient} {
		if n, _ := countFileKeyStaging(t, ctx, row["file_key"].(string)); n != 1 {
			t.Errorf("%s was not staged", row["file_key"])
		}
	}
	for _, table := range []string{"input_registry", "session_reservation", "session_registry"} {
		if n := countRows(t, ctx, table); n != 0 {
			t.Errorf("%s has %d rows, want 0", table, n)
		}
	}

	// A schema event of no client registers nothing, and its error says why.
	event := &compute_pipes.SchemaProviderSpec{Type: "default", Vendor: testOrg, ObjectType: "Claims"}
	event.FileKey = "in/z.csv"
	err = ctx.RegisterSchemaEvent(ctx.Dbpool, event, "")
	if err == nil || !strings.Contains(err.Error(), skipNoClient) {
		t.Errorf("a schema event of no client: err %v, want one naming %s", err, skipNoClient)
	}
}
