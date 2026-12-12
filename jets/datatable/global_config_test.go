package datatable

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestNormaliseGlobalConfig(t *testing.T) {
	for _, blank := range []map[string]any{{}, {"schema_provider_json": nil}, {"schema_provider_json": " \n"}} {
		if err := normaliseGlobalConfig(blank); err != nil || blank["schema_provider_json"] != "" {
			t.Errorf("%v: %v", blank, err)
		}
	}
	text := "{\n  \"encoding\": \"latin1\",\n  \"env\": {\"$X\": \"x\"}\n}"
	row := map[string]any{"schema_provider_json": text}
	if err := normaliseGlobalConfig(row); err != nil || row["schema_provider_json"] != text {
		t.Errorf("a valid configuration: %v, stored %v", err, row["schema_provider_json"])
	}
	for _, bad := range []any{`[1]`, `{"format": "csv"}`, `{"delimiter": "x"}`, `{"env": {"$CLIENT": "c"}}`, 3.0, map[string]any{}} {
		if err := normaliseGlobalConfig(map[string]any{"schema_provider_json": bad}); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

// The three statements the configuration screens post, through InsertRows:
// each sets its own row's column, a blank value clears it, an invalid one is
// refused with 400 and leaves it, and a user without client_config is refused.
func TestGlobalConfigStatementsSave(t *testing.T) {
	f := newUAFixture(t)
	ctx := context.Background()
	defs := jetsSchemaTables(t)
	for _, name := range []string{"workspace_registry", "client_registry", "client_org_registry"} {
		if _, err := f.pool.Exec(ctx, "DROP TABLE IF EXISTS jetsapi."+name); err != nil {
			t.Fatal(err)
		}
		if err := defs[name].UpdateTableSchema(f.pool, true); err != nil {
			t.Fatalf("creating jetsapi.%s: %v", name, err)
		}
	}
	for _, stmt := range []string{
		`INSERT INTO jetsapi.workspace_registry (workspace_name, workspace_uri, user_email) VALUES ('ws', '', 'x'), ('ws2', '', 'x')`,
		`INSERT INTO jetsapi.client_registry (client, last_update) VALUES ('c', '2026-01-01'), ('c2', '2026-01-01')`,
		`INSERT INTO jetsapi.client_org_registry (client, org, last_update)
			VALUES ('c', 'o', '2026-01-01'), ('c', 'o2', '2026-01-01'), ('c2', 'o', '2026-01-01')`,
	} {
		if _, err := f.pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	save := func(caller, table string, row map[string]any) (int, error) {
		_, status, err := f.ctx.InsertRows(&DataTableAction{
			Action: "insert_rows", FromClauses: []FromClause{{Table: table}}, Data: []map[string]any{row},
		}, f.tokens[caller])
		return status, err
	}
	stored := func(query string) string {
		t.Helper()
		var v *string
		if err := f.pool.QueryRow(ctx, query).Scan(&v); err != nil {
			t.Fatal(err)
		}
		if v == nil {
			return "NULL"
		}
		return *v
	}
	lastUpdate := func(query string) time.Time {
		t.Helper()
		var v time.Time
		if err := f.pool.QueryRow(ctx, query).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		table  string
		key    map[string]any
		value  string // the column of the row the key names
		others string // how many other rows have the column set
		update string // last_update of the row, "" when the statement does not move it
	}{
		{"update/workspace_global_config", map[string]any{"workspace_name": "ws"},
			`SELECT schema_provider_json FROM jetsapi.workspace_registry WHERE workspace_name = 'ws'`,
			`SELECT count(*) FROM jetsapi.workspace_registry WHERE workspace_name <> 'ws' AND schema_provider_json IS NOT NULL`,
			""},
		{"update/client_global_config", map[string]any{"client": "c"},
			`SELECT schema_provider_json FROM jetsapi.client_registry WHERE client = 'c'`,
			`SELECT count(*) FROM jetsapi.client_registry WHERE client <> 'c' AND schema_provider_json IS NOT NULL`,
			`SELECT last_update FROM jetsapi.client_registry WHERE client = 'c'`},
		{"update/org_global_config", map[string]any{"client": "c", "org": "o"},
			`SELECT schema_provider_json FROM jetsapi.client_org_registry WHERE client = 'c' AND org = 'o'`,
			`SELECT count(*) FROM jetsapi.client_org_registry
				WHERE NOT (client = 'c' AND org = 'o') AND schema_provider_json IS NOT NULL`,
			`SELECT last_update FROM jetsapi.client_org_registry WHERE client = 'c' AND org = 'o'`},
	}
	const config = `{"encoding": "latin1", "env": {"$X": "x"}}`
	row := func(key map[string]any, value any) map[string]any {
		r := map[string]any{"schema_provider_json": value}
		for k, v := range key {
			r[k] = v
		}
		return r
	}
	for _, c := range cases {
		if status, err := save(uaEngineer, c.table, row(c.key, config)); err != nil || status != http.StatusOK {
			t.Fatalf("%s: %d %v", c.table, status, err)
		}
		if got := stored(c.value); got != config {
			t.Errorf("%s stored %s", c.table, got)
		}
		var others int
		if err := f.pool.QueryRow(ctx, c.others).Scan(&others); err != nil || others != 0 {
			t.Errorf("%s wrote %d other rows (%v)", c.table, others, err)
		}
		if c.update != "" {
			// Saved again unchanged: last_update stays.
			before := lastUpdate(c.update)
			if before.Year() == 2026 && before.Month() == 1 && before.Day() == 1 {
				t.Errorf("%s: a change did not move last_update", c.table)
			}
			if _, err := f.pool.Exec(ctx, strings.Replace(strings.Replace(c.update, "SELECT last_update FROM", "UPDATE", 1),
				"WHERE", "SET last_update = '2026-01-01' WHERE", 1)); err != nil {
				t.Fatal(err)
			}
			if _, err := save(uaEngineer, c.table, row(c.key, config)); err != nil {
				t.Fatal(err)
			}
			if got := lastUpdate(c.update); got.Year() != 2026 || got.Month() != 1 || got.Day() != 1 {
				t.Errorf("%s: a save that changed nothing moved last_update to %v", c.table, got)
			}
		}
		// Refused: a value that does not decode, and a caller without client_config.
		if status, err := save(uaEngineer, c.table, row(c.key, `{"format": "csv"}`)); err == nil || status != http.StatusBadRequest {
			t.Errorf("%s: an unknown key was saved: %d %v", c.table, status, err)
		}
		if status, err := save(uaOther, c.table, row(c.key, "")); err == nil || status == http.StatusOK {
			t.Errorf("%s: a user without client_config saved: %d %v", c.table, status, err)
		}
		if got := stored(c.value); got != config {
			t.Errorf("%s: a refused save stored %s", c.table, got)
		}
		// Cleared.
		if _, err := save(uaEngineer, c.table, row(c.key, " ")); err != nil {
			t.Fatal(err)
		}
		if got := stored(c.value); got != "NULL" {
			t.Errorf("%s: a blank value stored %s, want NULL", c.table, got)
		}
	}
}
