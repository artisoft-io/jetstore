package compute_pipes

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// globalConfigDB answers globalConfigStmt with the three levels it holds,
// keyed by the arguments the statement is given, and records them.
type globalConfigDB struct {
	workspace, client, org map[string]string
	args                   []any
}

type globalConfigRow struct {
	values []sql.NullString
}

func (r globalConfigRow) Scan(dest ...any) error {
	if len(dest) != len(r.values) {
		return fmt.Errorf("%d destinations for %d values", len(dest), len(r.values))
	}
	for i := range dest {
		*dest[i].(*sql.NullString) = r.values[i]
	}
	return nil
}

func (db *globalConfigDB) QueryRow(_ context.Context, stmt string, args ...any) pgx.Row {
	db.args = args
	lookup := func(m map[string]string, key string) sql.NullString {
		v, ok := m[key]
		return sql.NullString{String: v, Valid: ok}
	}
	ws, client, org := args[0].(string), args[1].(string), args[2].(string)
	return globalConfigRow{values: []sql.NullString{
		lookup(db.workspace, ws), lookup(db.client, client), lookup(db.org, client+"/"+org),
	}}
}

func levels(workspace, client, org string) []globalConfigLevel {
	return []globalConfigLevel{{"workspace", workspace}, {"client", client}, {"client/org", org}}
}

// The client's level overrides the workspace's, and the organization's the
// client's, field by field and env entry by env entry; a level that sets
// nothing for a key leaves the level below it in force.
func TestGlobalConfigLevelOverridesTheLevelBelow(t *testing.T) {
	sp := &SchemaProviderSpec{}
	err := mergeGlobalConfig(levels(
		`{"encoding": "ws", "read_date_layout": "ws", "write_date_layout": "ws",
		  "env": {"$W": "ws", "$WC": "ws", "$CO": "ws"}}`,
		`{"read_date_layout": "client", "write_date_layout": "client",
		  "env": {"$WC": "client", "$CO": "client"}}`,
		`{"write_date_layout": "org", "env": {"$CO": "org"}}`,
	), sp)
	if err != nil {
		t.Fatal(err)
	}
	if sp.Encoding != "ws" || sp.ReadDateLayout != "client" || sp.WriteDateLayout != "org" {
		t.Errorf("fields: encoding %q, read_date_layout %q, write_date_layout %q; want ws, client, org",
			sp.Encoding, sp.ReadDateLayout, sp.WriteDateLayout)
	}
	want := map[string]any{"$W": "ws", "$WC": "client", "$CO": "org"}
	if !reflect.DeepEqual(sp.Env, want) {
		t.Errorf("env %v, want %v", sp.Env, want)
	}
}

// What the run's own schema provider sets (the pipeline configuration's
// main_input provider and the schema event, both merged before the global
// configuration) stays, and the global configuration fills what it leaves
// unset.
func TestGlobalConfigIsBelowTheRunsOwnSchemaProvider(t *testing.T) {
	sp := &SchemaProviderSpec{
		FileConfig: FileConfig{Encoding: "pipeline", Delimiter: '|'},
		Env:        map[string]any{"$P": "pipeline", "$EMPTY": ""},
	}
	err := mergeGlobalConfig(levels(
		`{"encoding": "ws", "delimiter": 44, "trim_columns": true, "blank_field_markers": {"markers": ["NA"]},
		  "env": {"$P": "ws", "$EMPTY": "ws", "$G": "ws"}}`, "", ""), sp)
	if err != nil {
		t.Fatal(err)
	}
	if sp.Encoding != "pipeline" || sp.Delimiter != '|' {
		t.Errorf("the run's own fields were overridden: encoding %q, delimiter %q", sp.Encoding, sp.Delimiter)
	}
	if !sp.TrimColumns || sp.BlankFieldMarkers == nil {
		t.Errorf("the global fields the run leaves unset were not set: trim_columns %v, blank_field_markers %v",
			sp.TrimColumns, sp.BlankFieldMarkers)
	}
	want := map[string]any{"$P": "pipeline", "$EMPTY": "", "$G": "ws"}
	if !reflect.DeepEqual(sp.Env, want) {
		t.Errorf("env %v, want %v", sp.Env, want)
	}
}

// With every level blank, the schema provider is not touched: a run whose
// registries hold no global configuration starts as it did before they could.
func TestGlobalConfigBlankLevelsLeaveTheProviderUntouched(t *testing.T) {
	newProvider := func() *SchemaProviderSpec {
		return &SchemaProviderSpec{
			Type: "default", Key: "_main_input_", SourceType: "main_input", Client: "c", Vendor: "o",
			FileConfig: FileConfig{FileKey: "k", Encoding: "utf-8", Delimiter: ','},
			Env:        map[string]any{"$A": 1.0, "$B": "b"},
		}
	}
	for _, blank := range [][]globalConfigLevel{nil, levels("", "", ""), levels(" ", "\n", "")} {
		sp, before := newProvider(), newProvider()
		if err := mergeGlobalConfig(blank, sp); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(sp, before) {
			t.Errorf("%v: the schema provider changed: %+v", blank, sp)
		}
		a, _ := json.Marshal(sp)
		b, _ := json.Marshal(before)
		if string(a) != string(b) {
			t.Errorf("%v: the schema provider's json changed:\n%s\n%s", blank, a, b)
		}
	}
	// A provider with no env gets none.
	sp := &SchemaProviderSpec{}
	if err := mergeGlobalConfig(levels("", "", ""), sp); err != nil || sp.Env != nil {
		t.Errorf("env %v, err %v", sp.Env, err)
	}
}

// A level that is not a JSON object stops the start, naming the level.
func TestGlobalConfigRefusesALevelThatDoesNotDecode(t *testing.T) {
	for _, bad := range []string{`[1]`, `{"encoding": 3}`, `{`} {
		err := mergeGlobalConfig(levels("", bad, ""), &SchemaProviderSpec{})
		if err == nil || !strings.Contains(err.Error(), "client") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// The levels are read for the run's workspace, client and organization: the
// input registration's, or the schema event's $CLIENT and $ORG when it sets
// them (the Jets_Loader's registration is client Any).
func TestApplyGlobalConfigReadsTheRunsWorkspaceClientAndOrg(t *testing.T) {
	db := &globalConfigDB{
		workspace: map[string]string{"ws": `{"env": {"$L": "ws"}}`},
		client:    map[string]string{"c": `{"env": {"$L": "client c"}}`, "real": `{"env": {"$L": "client real"}}`},
		org:       map[string]string{"c/o": `{"env": {"$L": "c/o"}}`, "real/ro": `{"env": {"$L": "real/ro"}}`},
	}
	sp := &SchemaProviderSpec{Env: map[string]any{}}
	if err := applyGlobalConfig(context.Background(), db, "ws", "c", "o", sp); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(db.args, []any{"ws", "c", "o"}) || sp.Env["$L"] != "c/o" {
		t.Errorf("args %v, $L %v", db.args, sp.Env["$L"])
	}
	sp = &SchemaProviderSpec{Env: map[string]any{"$CLIENT": "real", "$ORG": "ro"}}
	if err := applyGlobalConfig(context.Background(), db, "ws", "Any", "", sp); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(db.args, []any{"ws", "real", "ro"}) || sp.Env["$L"] != "real/ro" {
		t.Errorf("args %v, $L %v", db.args, sp.Env["$L"])
	}
	// Nothing registered: nothing set.
	sp = &SchemaProviderSpec{Env: map[string]any{}}
	if err := applyGlobalConfig(context.Background(), db, "other", "x", "y", sp); err != nil || len(sp.Env) != 0 {
		t.Errorf("env %v, err %v", sp.Env, err)
	}
}

// An empty $ORG is an organization, taken as given, and its client/organization
// level is read: some clients' organizations are the empty string. An empty
// $CLIENT names no client, so the registration's is used.
func TestApplyGlobalConfigReadsAnEmptyOrgAndNotAnEmptyClient(t *testing.T) {
	db := &globalConfigDB{
		client: map[string]string{"c": `{"env": {"$L": "client c"}}`, "real": `{"env": {"$L": "client real"}}`},
		org:    map[string]string{"c/o": `{"env": {"$L": "c/o"}}`, "real/": `{"env": {"$L": "real/ empty org"}}`, "c/": `{"env": {"$L": "c/ empty org"}}`},
	}
	for _, tc := range []struct {
		name      string
		env       map[string]any
		wantArgs  []any
		wantLevel string
	}{
		{"an empty $ORG is the organization", map[string]any{"$CLIENT": "real", "$ORG": ""}, []any{"ws", "real", ""}, "real/ empty org"},
		{"an empty $ORG replaces the registration's", map[string]any{"$ORG": ""}, []any{"ws", "c", ""}, "c/ empty org"},
		{"an empty $CLIENT is the registration's", map[string]any{"$CLIENT": "", "$ORG": "o"}, []any{"ws", "c", "o"}, "c/o"},
		{"no $ORG is the registration's", map[string]any{"$CLIENT": ""}, []any{"ws", "c", "o"}, "c/o"},
	} {
		sp := &SchemaProviderSpec{Env: tc.env}
		if err := applyGlobalConfig(context.Background(), db, "ws", "c", "o", sp); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !reflect.DeepEqual(db.args, tc.wantArgs) || sp.Env["$L"] != tc.wantLevel {
			t.Errorf("%s: args %v, $L %v; want %v, %v", tc.name, db.args, sp.Env["$L"], tc.wantArgs, tc.wantLevel)
		}
	}
}

// A run whose client resolves to nothing is in error, and is reported rather
// than refused: nothing that registers a run's input refuses an empty client
// yet (runClientOrg). The start goes on and the warning names the run's
// workspace.
func TestApplyGlobalConfigReportsARunWithNoClient(t *testing.T) {
	var logged strings.Builder
	saved := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(saved) })

	db := &globalConfigDB{workspace: map[string]string{"ws": `{"env": {"$L": "ws"}}`}}
	sp := &SchemaProviderSpec{Env: map[string]any{"$CLIENT": ""}}
	if err := applyGlobalConfig(context.Background(), db, "ws", "", "", sp); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(db.args, []any{"ws", "", ""}) || sp.Env["$L"] != "ws" {
		t.Errorf("args %v, $L %v", db.args, sp.Env["$L"])
	}
	if !strings.Contains(logged.String(), `WARNING the run of workspace "ws" has no client`) {
		t.Errorf("no warning for a run with no client; logged %q", logged.String())
	}

	// A run with a client is not reported.
	logged.Reset()
	if err := applyGlobalConfig(context.Background(), db, "ws", "c", "", &SchemaProviderSpec{Env: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logged.String(), "has no client") {
		t.Errorf("a run with a client was reported: %q", logged.String())
	}
}

func TestValidateGlobalConfig(t *testing.T) {
	for _, ok := range []string{"", "  ", `{}`, `{"comment": "why", "encoding": "latin1", "delimiter": 124,
		"blank_field_markers": {"markers": ["NA"]}, "env": {"$X": 1, "$Y": "y"}}`} {
		if err := ValidateGlobalConfig(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for bad, says := range map[string]string{
		`[1]`:                               "JSON object",
		`null`:                              "JSON object",
		`{"encoding": "x"`:                  "JSON object",
		`{"format": "csv", "encodng": "x"}`: "sets encodng, format, which",
		`{"delimiter": "x"}`:                "does not decode",
		`{"env": ["x"]}`:                    "does not decode",
	} {
		err := ValidateGlobalConfig(bad)
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want an error saying %q", bad, err, says)
		}
	}
	keys := GlobalConfigKeys()
	for _, k := range []string{"comment", "encoding", "env", "delimiter"} {
		found := false
		for _, have := range keys {
			found = found || have == k
		}
		if !found {
			t.Errorf("GlobalConfigKeys %v lacks %s", keys, k)
		}
	}
}

// A global configuration's env may not set what a run's start sets: the keys
// it overwrites on every run (a global value does nothing), the keys it fills
// only when unset (a global value would replace every run's own), and the keys
// it sets for some runs only (a global value would apply to the others). Each
// is refused by name, with why; other env entries are still accepted.
func TestValidateGlobalConfigRefusesWhatARunsStartSets(t *testing.T) {
	for key, why := range map[string]string{
		"$DATE_FILE_KEY":          "set by every run's start",
		"$YEAR":                   "set by every run's start",
		"$MONTH":                  "set by every run's start",
		"$DAY":                    "set by every run's start",
		"${MONTH_PERIOD}":         "set by every run's start",
		"${WEEK_PERIOD}":          "set by every run's start",
		"${DAY_PERIOD}":           "set by every run's start",
		"$INFER_BACKEND":          "set by every run's start",
		"${TABLE_NAME}":           "set by every run's start",
		"${SOURCE_TYPE}":          "set by every run's start",
		"$FILE_KEY":               "set by every run's start",
		"$SESSIONID":              "set by every run's start",
		"$PROCESS_NAME":           "set by every run's start",
		"$PATH_FILE_KEY":          "set by every run's start",
		"$NAME_FILE_KEY":          "set by every run's start",
		"$FULL_INPUT_FILE_KEY":    "set by every run's start",
		"$INPUT_BUCKET":           "set by every run's start",
		"$MAIN_SCHEMA_NAME":       "set by every run's start",
		"$SHARD_ID":               "set by every run's start",
		"$JETS_PARTITION_LABEL":   "set by every run's start",
		"$MULTI_STEP_SHARDING":    "set by every run's start",
		"multi_step_sharding":     "set by every run's start",
		"${TOTAL_FILE_SIZE}":      "set by every run's start",
		"total_file_size_bytes":   "set by every run's start",
		"${TOTAL_FILE_SIZE_GB}":   "set by every run's start",
		"total_file_size_gb":      "set by every run's start",
		"$NBR_PARTITIONS":         "set by every run's start",
		"nbr_partitions":          "set by every run's start",
		"$MAIN_INPUT_ROW_COUNT":   "set by every run's start",
		"main_input_row_count":    "set by every run's start",
		"$CLIENT":                 "filled by the run's start only when no configuration sets it",
		"$OBJECT_TYPE":            "filled by the run's start only when no configuration sets it",
		"$ORG":                    "set by the run's start for some runs only",
		"${REQUEST_ID}":           "set by the run's start for some runs only",
		"$DOMAIN_TABLE_SESSIONID": "set by the run's start for some runs only",
	} {
		text := fmt.Sprintf(`{"encoding": "latin1", "env": {"$X": "x", %q: "v"}}`, key)
		err := ValidateGlobalConfig(text)
		if err == nil || !strings.Contains(err.Error(), key+" ("+why) {
			t.Errorf("%s: %v, want an error naming %s and saying %q", text, err, key, why)
		}
	}
	// Every such key is named, in order, in one error.
	err := ValidateGlobalConfig(`{"env": {"$ORG": "o", "$CLIENT": "c", "$X": "x"}}`)
	if err == nil || !strings.Contains(err.Error(), ": $CLIENT (") || !strings.Contains(err.Error(), "; $ORG (") ||
		strings.Contains(err.Error(), "$X") {
		t.Errorf("$CLIENT and $ORG: %v", err)
	}
	// A key that only resembles one is the configuration's own.
	for _, ok := range []string{`{"env": {"$CLIENT_NAME": "c", "$DATE": "d", "${PERIOD}": 1}}`, `{"env": {}}`} {
		if err := ValidateGlobalConfig(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
}
