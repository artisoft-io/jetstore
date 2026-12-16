package datatable

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestCheckViolation(t *testing.T) {
	if checkViolation("t", errors.New("boom")) != nil {
		t.Error("an error that is not the database's was taken for a check violation")
	}
	if checkViolation("t", &pgconn.PgError{Code: "23505", ConstraintName: "t_uk"}) != nil {
		t.Error("a unique violation was taken for a check violation")
	}
	err := checkViolation("source_config", &pgconn.PgError{Code: "23514", ConstraintName: "source_config_client_not_empty"})
	if err == nil || !strings.Contains(err.Error(), "must name a client") {
		t.Errorf("an empty client: %v", err)
	}
	err = checkViolation("t", &pgconn.PgError{Code: "23514", ConstraintName: "t_ck", Message: "violated"})
	if err == nil || !strings.Contains(err.Error(), "t_ck") {
		t.Errorf("another check: %v", err)
	}
}

// A row with an empty client is refused by the generic insert with a 400 that
// says so, for the tables whose client names a client: it was written until
// 2026-12-13, since only the screens' forms required a client.
func TestInsertRowsRefusesAnEmptyClient(t *testing.T) {
	f := newUAFixture(t)
	ctx := context.Background()
	defs := jetsSchemaTables(t)
	for _, name := range []string{"client_registry", "client_org_registry", "pipeline_config", "process_input"} {
		if _, err := f.pool.Exec(ctx, "DROP TABLE IF EXISTS jetsapi."+name); err != nil {
			t.Fatal(err)
		}
		if err := defs[name].UpdateTableSchema(f.pool, true); err != nil {
			t.Fatalf("creating jetsapi.%s: %v", name, err)
		}
	}
	insert := func(table string, row map[string]any) (int, error) {
		_, status, err := f.ctx.InsertRows(&DataTableAction{
			Action: "insert_rows", FromClauses: []FromClause{{Table: table}}, Data: []map[string]any{row},
		}, f.tokens[uaEngineer])
		return status, err
	}
	pipeline := func(client string) map[string]any {
		return map[string]any{"process_name": "p", "client": client, "process_config_key": 1,
			"main_process_input_key": 1, "merged_process_input_keys": []int{}, "injected_process_input_keys": []int{},
			"main_object_type": "O", "main_source_type": "file", "automated": 0, "description": "",
			"rule_config_json": "", "source_period_type": "day_period", "user_email": "x"}
	}
	input := func(client string) map[string]any {
		return map[string]any{"client": client, "org": "", "object_type": "O", "table_name": "t", "source_type": "file",
			"lookback_periods": 0, "entity_rdf_type": "a:O", "user_email": "x"}
	}
	for _, c := range []struct {
		table string
		empty map[string]any
		valid map[string]any
	}{
		{"client_registry", map[string]any{"client": "", "details": ""}, map[string]any{"client": "c", "details": ""}},
		{"client_org_registry", map[string]any{"client": "", "org": "o", "details": ""},
			map[string]any{"client": "c", "org": "", "details": ""}},
		{"pipeline_config", pipeline(""), pipeline("c")},
		{"process_input", input(""), input("c")},
	} {
		status, err := insert(c.table, c.empty)
		if status != http.StatusBadRequest || err == nil || !strings.Contains(err.Error(), "must name a client") {
			t.Errorf("%s: an empty client: %d %v", c.table, status, err)
		}
		var n int
		if err := f.pool.QueryRow(ctx, "SELECT count(*) FROM jetsapi."+c.table+" WHERE client = ''").Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d rows of client '' (%v)", c.table, n, err)
		}
		// An empty organisation is still one.
		if status, err := insert(c.table, c.valid); err != nil || status != http.StatusOK {
			t.Errorf("%s: a client: %d %v", c.table, status, err)
		}
	}
}
