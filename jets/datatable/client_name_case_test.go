package datatable

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// Add Client refuses a name that differs from an existing client's only in
// letter case, with a 400 naming the existing client, and writes nothing; the
// same name in the same case still updates the client's details. Where the
// unique index on lower(client) is not there (a migration over clashing names
// skips it), the check refuses it alone; where it is, a write that gets past
// the check is refused by the index with the same kind of message.
func TestAddClientRefusesANameDifferingOnlyInCase(t *testing.T) {
	f := newUAFixture(t)
	ctx := context.Background()
	defs := jetsSchemaTables(t)
	if _, err := f.pool.Exec(ctx, "DROP TABLE IF EXISTS jetsapi.client_registry"); err != nil {
		t.Fatal(err)
	}
	def := defs["client_registry"]
	if err := def.UpdateTableSchema(f.pool, true); err != nil {
		t.Fatalf("creating jetsapi.client_registry: %v", err)
	}
	insert := func(client, details string) (int, error) {
		_, status, err := f.ctx.InsertRows(&DataTableAction{
			Action: "insert_rows", FromClauses: []FromClause{{Table: "client_registry"}},
			Data: []map[string]any{{"client": client, "details": details}},
		}, f.tokens[uaEngineer])
		return status, err
	}
	clients := func() string {
		var s string
		if err := f.pool.QueryRow(ctx, `SELECT string_agg(client || ':' || coalesce(details, ''), ',' ORDER BY client COLLATE "C")
			FROM jetsapi.client_registry`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if status, err := insert("Client_A", "first"); err != nil || status != http.StatusOK {
		t.Fatalf("a new client: %d %v", status, err)
	}
	for _, name := range []string{"client_a", "CLIENT_A", "cLiEnT_a"} {
		status, err := insert(name, "second")
		if status != http.StatusBadRequest || err == nil ||
			!strings.Contains(err.Error(), "client "+name+" is refused: client Client_A exists") {
			t.Errorf("%s: %d %v", name, status, err)
		}
	}
	if status, err := insert("Client_A", "updated"); err != nil || status != http.StatusOK {
		t.Errorf("the same client again: %d %v", status, err)
	}
	if status, err := insert("Client_A2", ""); err != nil || status != http.StatusOK {
		t.Errorf("another client: %d %v", status, err)
	}
	if got, want := clients(), "Client_A:updated,Client_A2:"; got != want {
		t.Errorf("clients %q, want %q", got, want)
	}

	// Without the index, as a migration over clashing names leaves it, the
	// check alone refuses it.
	if _, err := f.pool.Exec(ctx, "DROP INDEX jetsapi."+lowerClientIndex); err != nil {
		t.Fatal(err)
	}
	if status, err := insert("client_a", ""); status != http.StatusBadRequest || err == nil {
		t.Errorf("without the index: %d %v", status, err)
	}
	if got, want := clients(), "Client_A:updated,Client_A2:"; got != want {
		t.Errorf("without the index, clients %q, want %q", got, want)
	}

	// The index's own refusal reads as the check's.
	if err := def.UpdateTableSchema(f.pool, false); err != nil {
		t.Fatal(err)
	}
	_, err := f.pool.Exec(ctx, `INSERT INTO jetsapi.client_registry (client) VALUES ('CLIENT_A')`)
	if refusal := lowerClientViolation("CLIENT_A", err); refusal == nil ||
		!strings.Contains(refusal.Error(), "client CLIENT_A is refused") {
		t.Errorf("the index's refusal: %v (from %v)", refusal, err)
	}
	if lowerClientViolation("x", nil) != nil {
		t.Error("no error was taken for a refusal")
	}
}
