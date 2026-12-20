package contract

import "strings"

// The hub's tables, declared in jets/jets_schema.json. TestHubTablesMatchTheRegistry
// holds each kind's table to these columns, so a field added to the registry
// without its column, or a column added without its field, fails.

// Schema is the PostgreSQL schema of the hub's tables.
const Schema = "jetsapi"

// Column is one column of a hub table, as jets_schema.json declares it.
type Column struct {
	Name     string
	DataType string
	IsArray  bool
	NotNull  bool
	IsPK     bool
	Default  string
	// Description is the column's description in jets_schema.json: a
	// field's Meaning, or what a bookkeeping column holds.
	Description string
}

// Table is one kind's table, as jets_schema.json declares it.
type Table struct {
	Name        string
	Description string
	Columns     []Column
	// Indexes and Constraints are their whole clauses, as jets_schema.json
	// spells indexDef and a table constraint's definition.
	Indexes     map[string]string
	Constraints map[string]string
}

// BookkeepingColumns open every kind's table, before the record's fields:
// what the hub knows of an object rather than what the record says.
var bookkeepingColumns = []Column{
	{Name: "key", DataType: "int", IsPK: true},
	{Name: "origin", DataType: "text", NotNull: true,
		Description: "The stack the record describes (the envelope's origin)."},
	{Name: "path", DataType: "text", IsArray: true, NotNull: true, Default: "'{}'",
		Description: "The hubs the record passed through before this one (the envelope's path)."},
	{Name: "sender", DataType: "text", NotNull: true,
		Description: "The stack that wrote the object the record was read from (the envelope's sender)."},
	{Name: "batch", DataType: "text", NotNull: true,
		Description: "The key of the object the record was read from, in the hub's bucket."},
	{Name: "received_at", DataType: "timestamptz", NotNull: true, Default: "now()",
		Description: "When the hub last stored the record."},
}

// BookkeepingColumns returns the columns every kind's table opens with: key,
// origin, path, sender, batch (the object key it was read from) and
// received_at.
func BookkeepingColumns() []Column { return append([]Column(nil), bookkeepingColumns...) }

// TableKinds are the kinds the hub keeps a table for: every kind a spoke
// writes. A request is the hub's own, in jetsapi.hub_request.
func TableKinds() []Kind {
	var out []Kind
	for _, k := range Kinds() {
		if k.IsUp() {
			out = append(out, k)
		}
	}
	return out
}

// TableName is the hub's table for kind k, without its schema: hub_<kind>.
func TableName(k Kind) string { return "hub_" + string(k) }

// UniqueConstraintName is the name of the constraint that keeps one row per
// origin and identity in k's table.
func UniqueConstraintName(k Kind) string { return TableName(k) + "_identity_unique" }

// TableColumns returns k's table's columns: the bookkeeping columns, then one
// per field of the kind, in the registry's order.
func TableColumns(k Kind) []Column {
	cols := BookkeepingColumns()
	for _, f := range FieldsOf(string(k)) {
		cols = append(cols, columnOf(f))
	}
	return cols
}

// KindTable returns k's table: its columns (TableColumns), the constraint
// that keeps one row per origin and identity, and an index on received_at,
// the watermark a hub that forwards reads by.
func KindTable(k Kind) Table {
	name := TableName(k)
	unique := append([]string{"origin"}, k.Identity()...)
	return Table{
		Name: name,
		Description: "The " + string(k) + " records the hub's spokes send (jets/hub/contract), one row per origin" +
			" and identity, the latest received. The columns after the bookkeeping ones are the contract's" +
			" fields, held equal to its registry by a test.",
		Columns: TableColumns(k),
		Indexes: map[string]string{
			name + "_received_at_idx": "INDEX " + name + "_received_at_idx ON " + Schema + "." + name + " (received_at)",
		},
		Constraints: map[string]string{
			UniqueConstraintName(k): "CONSTRAINT " + UniqueConstraintName(k) + " UNIQUE (" + strings.Join(unique, ", ") + ")",
		},
	}
}

func columnOf(f Field) Column {
	c := Column{Name: f.Name, NotNull: f.Required, Description: f.Meaning}
	switch f.Type {
	case FieldTimestamp:
		c.DataType = "timestamptz"
	case FieldInteger:
		c.DataType = "long"
	case FieldNumber:
		c.DataType = "double"
	case FieldParameters, FieldRows, FieldList:
		c.DataType = "jsonb"
	case FieldStackIDs:
		c.DataType = "text"
		c.IsArray = true
	default:
		// Names, tokens, enums, ids, refs, values, and counts: a count is
		// text because it may be SuppressedMarker, which also makes a sum
		// over it fail rather than quietly undo the suppression.
		c.DataType = "text"
	}
	return c
}

// The hub's other tables, which hold no record of the contract.
const (
	// SpokeTable is the registry of the spokes a hub knows.
	SpokeTable = "hub_spoke"
	// IngestRefusalTable records a batch the ingestion refused: its object
	// key, sender, time and refusal class, never its content.
	IngestRefusalTable = "hub_ingest_refusal"
	// RequestTable is the hub's record of the requests it sent.
	RequestTable = "hub_request"
)

// OtherTableColumns are the column names of the hub's other tables, in
// order.
var otherTableColumns = map[string][]string{
	SpokeTable:         {"stack_id", "account", "group_name", "parent", "first_seen_at", "last_seen_at", "last_batch", "registered_at", "removed_at"},
	IngestRefusalTable: {"key", "batch", "sender", "refused_at", "refusal_class"},
	RequestTable:       {"key", "request_id", "stack_id", "request_kind", "runbook", "parameters", "requested_by", "requested_at", "status"},
}

// OtherTableColumns returns the column names of one of the hub's other
// tables, in order.
func OtherTableColumns(table string) []string {
	return append([]string(nil), otherTableColumns[table]...)
}
