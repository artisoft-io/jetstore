package contract

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/schema"
)

// schemaTables reads the shipped jets/jets_schema.json, which the migration
// applies (migratedb.MigrateSystemTables). Run with -count=1: the file is
// outside this package, so a cached pass says nothing about it.
func schemaTables(t *testing.T) map[string]schemaTable {
	t.Helper()
	buf, err := os.ReadFile("../../jets_schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var defs []schemaTable
	if err := json.Unmarshal(buf, &defs); err != nil {
		t.Fatal(err)
	}
	out := map[string]schemaTable{}
	for _, d := range defs {
		if d.SchemaName == Schema && !d.Deleted {
			out[d.TableName] = d
		}
	}
	return out
}

// schemaTable is a table as the migration reads it, with the description the
// migration does not read and the docs generator does.
type schemaTable struct {
	schema.TableDefinition
	Description string `json:"description"`
}

// Each kind's table has exactly the bookkeeping columns, then the contract's
// fields for that kind, in order, of the types the fields map to, with the
// fields' meanings as their descriptions; its constraint keeps one row per
// origin and identity.
func TestHubTablesMatchTheRegistry(t *testing.T) {
	tables := schemaTables(t)
	for _, k := range TableKinds() {
		want := KindTable(k)
		got, ok := tables[want.Name]
		if !ok {
			t.Errorf("jets_schema.json has no table %s.%s", Schema, want.Name)
			continue
		}
		if got.Description != want.Description {
			t.Errorf("%s: description %q, want %q", want.Name, got.Description, want.Description)
		}
		var gotCols, wantCols []string
		for _, c := range got.Columns {
			if c.Deleted {
				continue
			}
			gotCols = append(gotCols, strings.Join([]string{c.ColumnName, c.DataType, flag(c.IsArray, "array"),
				flag(c.IsNotNull, "not null"), flag(c.IsPK, "pk"), c.Default, c.Description}, " | "))
		}
		for _, c := range want.Columns {
			wantCols = append(wantCols, strings.Join([]string{c.Name, c.DataType, flag(c.IsArray, "array"),
				flag(c.NotNull, "not null"), flag(c.IsPK, "pk"), c.Default, c.Description}, " | "))
		}
		if !slices.Equal(gotCols, wantCols) {
			t.Errorf("%s's columns differ from the registry's fields:\n got %s\nwant %s",
				want.Name, strings.Join(gotCols, "\n     "), strings.Join(wantCols, "\n     "))
		}
		gotIdx := map[string]string{}
		for _, i := range got.Indexes {
			gotIdx[i.IndexName] = i.IndexDef
		}
		gotCon := map[string]string{}
		for _, c := range got.TableConstraints {
			gotCon[c.Name] = c.Definition
		}
		if !mapsEqual(gotIdx, want.Indexes) || !mapsEqual(gotCon, want.Constraints) {
			t.Errorf("%s: indexes %v and constraints %v, want %v and %v", want.Name, gotIdx, gotCon, want.Indexes, want.Constraints)
		}
	}
}

func flag(b bool, s string) string {
	if b {
		return s
	}
	return ""
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// No field takes a bookkeeping column's name, and every column type is one
// the migration knows.
func TestHubColumnsAreDistinctAndKnown(t *testing.T) {
	for _, k := range TableKinds() {
		seen := map[string]bool{}
		for _, c := range TableColumns(k) {
			if seen[c.Name] {
				t.Errorf("%s has two columns %s", TableName(k), c.Name)
			}
			seen[c.Name] = true
			if _, err := schema.ToPgType(c.DataType); err != nil {
				t.Errorf("%s.%s: %v", TableName(k), c.Name, err)
			}
		}
	}
}

// The hub's other tables exist with the columns the design names, and no
// other hub_ table does: a table of hub data that is not here is one this
// package does not know about.
func TestTheHubsOtherTables(t *testing.T) {
	tables := schemaTables(t)
	known := map[string]bool{}
	for _, k := range TableKinds() {
		known[TableName(k)] = true
	}
	for _, name := range []string{SpokeTable, IngestRefusalTable, RequestTable} {
		known[name] = true
		def, ok := tables[name]
		if !ok {
			t.Errorf("jets_schema.json has no table %s", name)
			continue
		}
		var cols []string
		for _, c := range def.Columns {
			if !c.Deleted {
				cols = append(cols, c.ColumnName)
			}
		}
		if !slices.Equal(cols, OtherTableColumns(name)) {
			t.Errorf("%s has columns %v, want %v", name, cols, OtherTableColumns(name))
		}
	}
	for name := range tables {
		if strings.HasPrefix(name, "hub_") && !known[name] {
			t.Errorf("jets_schema.json has %s, which jets/hub/contract does not know", name)
		}
	}
	// The refusal record holds no content: its columns are its key, sender,
	// time and class.
	for _, c := range tables[IngestRefusalTable].Columns {
		if c.DataType == "jsonb" {
			t.Errorf("%s.%s is jsonb: a refusal records its class, never the content", IngestRefusalTable, c.ColumnName)
		}
	}
}
