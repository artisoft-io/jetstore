// CHECK constraints in a table definition: added once, kept, counted before
// they are added. The DB tests need JETS_TEST_DSN, as the tests beside them.
package schema

import (
	"context"
	"strings"
	"testing"
)

func TestIsCheck(t *testing.T) {
	for def, want := range map[string]bool{
		"CONSTRAINT t_client_not_empty CHECK (client <> '')":           true,
		`CONSTRAINT "t x" CHECK ((client <> ''::text))`:                true,
		"constraint t_ck check(a > 0) NOT VALID":                       true,
		"CONSTRAINT t_unique_cstraint UNIQUE (client, org)":            false,
		"CONSTRAINT checked_unique UNIQUE (checked)":                   false,
		"CONSTRAINT t_fk FOREIGN KEY (a) REFERENCES jetsapi.other (a)": false,
	} {
		c := ConstraintDefinition{Definition: def}
		if c.IsCheck() != want {
			t.Errorf("IsCheck(%q) = %v, want %v", def, !want, want)
		}
	}
}

// The tables whose client names a client refuse an empty one, and
// pipeline_execution_status does not: a job's failure is recorded there with
// an empty client when the job serves no client (RecordJobFailure,
// jets/datatable/job_failure.go).
func TestTheSchemaKeepsAnEmptyClientOut(t *testing.T) {
	want := map[string]bool{
		"client_registry": true, "client_org_registry": true, "source_config": true,
		"input_registry": true, "pipeline_config": true,
		"process_input": true, "rule_config": true, "rule_configv2": true,
	}
	for _, td := range loadAllTableDefinitions(t) {
		has := false
		for _, c := range td.TableConstraints {
			if c.Name == td.TableName+"_client_not_empty" {
				has = c.IsCheck() && c.Definition == "CONSTRAINT "+c.Name+" CHECK (client <> '')"
			}
		}
		if has != want[td.TableName] {
			t.Errorf("table %s: CHECK (client <> '') is %v, want %v", td.TableName, has, want[td.TableName])
		}
	}
}

// A table that carries a CHECK constraint migrates again: CreateTable the
// first time, UpdateTable after, which added the constraint again and failed
// before GetTableSchema read CHECK constraints. The constraint refuses what it
// says, and one the definition no longer declares is left in place.
func TestCheckConstraintSurvivesASecondMigration(t *testing.T) {
	pool := migrationTestPool(t)
	ctx := context.Background()
	const table = "check_constraint_migration_test"
	drop := func() {
		if _, err := pool.Exec(ctx, "DROP TABLE IF EXISTS jetsapi."+table); err != nil {
			t.Fatal(err)
		}
	}
	drop()
	t.Cleanup(drop)
	td := TableDefinition{
		SchemaName: "jetsapi",
		TableName:  table,
		Columns: []ColumnDefinition{
			{ColumnName: "key", DataType: "int", IsPK: true},
			{ColumnName: "client", DataType: "text", IsNotNull: true},
		},
		TableConstraints: []ConstraintDefinition{
			{Name: table + "_uk", Definition: "CONSTRAINT " + table + "_uk UNIQUE (client)"},
			{Name: table + "_client_not_empty", Definition: "CONSTRAINT " + table + "_client_not_empty CHECK (client <> '')"},
		},
	}
	for pass := 1; pass <= 3; pass++ {
		if err := td.UpdateTableSchema(pool, false); err != nil {
			t.Fatalf("migration %d: %v", pass, err)
		}
	}
	existing, err := GetTableSchema(pool, "jetsapi", table)
	if err != nil {
		t.Fatal(err)
	}
	if len(existing.TableConstraints) != 2 {
		t.Fatalf("constraints %+v, want the unique and the check", existing.TableConstraints)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO jetsapi."+table+" (client) VALUES ('c')"); err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, "INSERT INTO jetsapi."+table+" (client) VALUES ('')")
	if err == nil || !strings.Contains(err.Error(), table+"_client_not_empty") {
		t.Fatalf("an empty client was not refused by the constraint: %v", err)
	}

	// Declared no more: the CHECK constraint stays, the UNIQUE one is dropped,
	// as it always was.
	td.TableConstraints = nil
	if err := td.UpdateTableSchema(pool, false); err != nil {
		t.Fatal(err)
	}
	if existing, err = GetTableSchema(pool, "jetsapi", table); err != nil {
		t.Fatal(err)
	}
	if len(existing.TableConstraints) != 1 || existing.TableConstraints[0].Name != table+"_client_not_empty" {
		t.Errorf("constraints %+v, want the check alone", existing.TableConstraints)
	}
}

// A CHECK constraint a table does not carry yet is counted against its rows
// before a migration adds it; one it carries, or a table that does not exist,
// is not. Adding it to a table holding a violating row fails the table's one
// ALTER TABLE statement and leaves the table as it was.
func TestNewCheckViolations(t *testing.T) {
	pool := migrationTestPool(t)
	ctx := context.Background()
	const table = "check_constraint_violation_test"
	drop := func() {
		if _, err := pool.Exec(ctx, "DROP TABLE IF EXISTS jetsapi."+table); err != nil {
			t.Fatal(err)
		}
	}
	drop()
	t.Cleanup(drop)
	old := TableDefinition{
		SchemaName: "jetsapi",
		TableName:  table,
		Columns: []ColumnDefinition{
			{ColumnName: "key", DataType: "int", IsPK: true},
			{ColumnName: "client", DataType: "text", IsNotNull: true},
		},
	}
	// Not created yet: nothing to count.
	updated := old
	updated.Columns = append(append([]ColumnDefinition{}, old.Columns...), ColumnDefinition{ColumnName: "added", DataType: "text"})
	updated.TableConstraints = []ConstraintDefinition{
		{Name: table + "_client_not_empty", Definition: "CONSTRAINT " + table + "_client_not_empty CHECK (client <> '')"}}
	if v, err := updated.NewCheckViolations(pool); err != nil || len(v) != 0 {
		t.Fatalf("a table that does not exist: %v, %v", v, err)
	}
	if err := old.UpdateTableSchema(pool, false); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO jetsapi."+table+" (client) VALUES ('c'), (''), ('')"); err != nil {
		t.Fatal(err)
	}
	v, err := updated.NewCheckViolations(pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(v) != 1 || v[0].Rows != 2 || v[0].Table != "jetsapi."+table || v[0].Constraint.Name != table+"_client_not_empty" {
		t.Fatalf("violations %+v, want 2 rows of jetsapi.%s", v, table)
	}
	if s := v[0].String(); !strings.Contains(s, "2 row(s) of jetsapi."+table) || !strings.Contains(s, "CHECK (client <> '')") {
		t.Errorf("violation reads %q", s)
	}
	// The update fails as one statement: the column it would add is not there.
	if err := updated.UpdateTableSchema(pool, false); err == nil {
		t.Fatal("the constraint was added over violating rows")
	}
	existing, err := GetTableSchema(pool, "jetsapi", table)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range existing.Columns {
		if c.ColumnName == "added" {
			t.Error("the failed update added a column")
		}
	}
	// Marked NOT VALID, the update adds it over the violating rows; a new row
	// is checked, and the old ones are left for ValidateChecks.
	updated.MarkCheckNotValid(table + "_client_not_empty")
	if err := updated.UpdateTableSchema(pool, false); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO jetsapi."+table+" (client) VALUES ('')"); err == nil {
		t.Error("a new empty client was written under a NOT VALID constraint")
	}
	if v, err := updated.NewCheckViolations(pool); err != nil || len(v) != 0 {
		t.Errorf("a constraint the table carries: %v, %v", v, err)
	}
	if v, err := updated.ValidateChecks(pool); err != nil || len(v) != 1 || v[0].Rows != 2 || v[0].Expression != "client <> ''" {
		t.Errorf("ValidateChecks with two violating rows: %+v, %v", v, err)
	}
	// Corrected, ValidateChecks validates it, and then has nothing to do.
	if _, err := pool.Exec(ctx, "DELETE FROM jetsapi."+table+" WHERE client = ''"); err != nil {
		t.Fatal(err)
	}
	if v, err := updated.ValidateChecks(pool); err != nil || len(v) != 0 {
		t.Errorf("ValidateChecks with no violating row: %+v, %v", v, err)
	}
	var validated bool
	if err := pool.QueryRow(ctx, "SELECT convalidated FROM pg_catalog.pg_constraint WHERE conname = $1",
		table+"_client_not_empty").Scan(&validated); err != nil || !validated {
		t.Errorf("the constraint is not validated: %v, %v", validated, err)
	}
	if v, err := updated.ValidateChecks(pool); err != nil || len(v) != 0 {
		t.Errorf("ValidateChecks on a valid constraint: %+v, %v", v, err)
	}
}
