package datatable

// An array, a range or a row reads as PostgreSQL writes it, not as its binary
// encoding, and no other type reads differently for it.
//
// The first test always runs. The PostgreSQL test is skipped unless
// JETS_TEST_DSN names one, and shares the rules unit test database; see the
// header of rules_unit_test_runs_test.go.

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestStringResultFormats(t *testing.T) {
	formats := stringResultFormats()
	for name, oid := range map[string]uint32{
		"text[]": pgtype.TextArrayOID, "int8[]": pgtype.Int8ArrayOID, "timestamptz[]": pgtype.TimestamptzArrayOID,
		"daterange": pgtype.DaterangeOID, "int4multirange": pgtype.Int4multirangeOID,
		"record": pgtype.RecordOID, "record[]": pgtype.RecordArrayOID,
	} {
		if formats[oid] != pgtype.TextFormatCode {
			t.Errorf("%s is asked for in binary", name)
		}
	}
	types := pgtype.NewMap()
	for name, oid := range map[string]uint32{
		"timestamptz": pgtype.TimestamptzOID, "date": pgtype.DateOID, "bool": pgtype.BoolOID, "numeric": pgtype.NumericOID,
		"text": pgtype.TextOID, "jsonb": pgtype.JSONBOID, "bytea": pgtype.ByteaOID, "money": 790,
	} {
		if got, want := formats[oid], types.FormatCodeForOID(oid); got != want {
			t.Errorf("%s is asked for in format %d, want pgx's own, %d", name, got, want)
		}
	}
}

func TestQueryReadsArraysAsText(t *testing.T) {
	pool := rutDB(t)
	for _, c := range []struct {
		expr string
		want any
	}{
		{`'{a,"b c",NULL}'::text[]`, `{a,"b c",NULL}`},
		{`'{}'::text[]`, `{}`},
		{`NULL::text[]`, nil},
		{`'{{1,2},{3,4}}'::int8[]`, `{{1,2},{3,4}}`},
		{`'{1.50,2}'::numeric[]`, `{1.50,2}`},
		{`'{t,f}'::bool[]`, `{t,f}`},
		{`'{2026-12-23}'::date[]`, `{2026-12-23}`},
		{`ARRAY['{"b":1}'::jsonb]`, `{"{\"b\": 1}"}`},
		{`int4range(1,5)`, `[1,5)`},
		{`'{[1,3),[5,8)}'::int4multirange`, `{[1,3),[5,8)}`},
		{`ROW(1,'a b')`, `(1,"a b")`},
		{`ARRAY[ROW(1,'a')]`, `{"(1,a)"}`},
		// These read as they did before arrays were asked for as text.
		{`'2026-12-23 19:48:31'::timestamp`, `2026-12-23T19:48:31Z`},
		{`'2026-12-23'::date`, `2026-12-23T00:00:00Z`},
		{`'10:11:12'::time`, `10:11:12.000000`},
		{`true`, `true`},
		{`1.50::numeric`, `1.50`},
		{`0.1::float4`, `0.10000000149011612`},
		{`42::int8`, `42`},
		{`'{"b":1,"a":2}'::jsonb`, `{"a": 2, "b": 1}`},
		{`'\x4142'::bytea`, `AB`},
		{`'a'::text`, `a`},
	} {
		query := "SELECT " + c.expr + " AS v"
		rows, _, err := execQuery(pool, &DataTableAction{}, &query)
		if err != nil {
			t.Errorf("%s: %v", c.expr, err)
			continue
		}
		if got := (*rows)[0][0]; got != c.want {
			t.Errorf("%s reads %q, want %q", c.expr, got, c.want)
		}
	}
}
