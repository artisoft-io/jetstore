package datatable

import (
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// lastBuiltinOID is the highest OID PostgreSQL keeps for its own types. A type
// a database defines has a higher one, and pgx reads it as text.
const lastBuiltinOID = 16383

// stringResultFormats is the format each result column is asked for by a query
// whose values are scanned into strings (execQuery).
//
// pgx asks for most types in binary and turns the value into a string itself.
// It does not for an array, a range, a multirange or a row: a string receives
// their binary encoding, {a,b} as its length and type bytes around the names.
// Those are left out of the map, so PostgreSQL writes them as text, {a,b} or
// [1,5), and every other type keeps the format pgx chooses for it: asking for
// all of them as text would change how a timestamp reads.
//
// A type missing from the map is asked for as text, which is also pgx's choice
// for a type it does not know.
var stringResultFormats = sync.OnceValue(func() pgx.QueryResultFormatsByOID {
	types := pgtype.NewMap()
	formats := pgx.QueryResultFormatsByOID{}
	for oid := uint32(1); oid <= lastBuiltinOID; oid++ {
		t, known := types.TypeForOID(oid)
		if !known || types.FormatCodeForOID(oid) != pgtype.BinaryFormatCode {
			continue
		}
		switch t.Codec.(type) {
		case *pgtype.ArrayCodec, *pgtype.RangeCodec, *pgtype.MultirangeCodec, pgtype.RecordCodec:
		default:
			formats[oid] = pgtype.BinaryFormatCode
		}
	}
	return formats
})
