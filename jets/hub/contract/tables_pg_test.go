package contract

// The hub's tables against a real database. Needs JETS_TEST_DSN and is
// skipped otherwise (jets/sessionpurge/purgetest).

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/dbtest"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

// The tables jets_schema.json declares are created with the registry's
// columns in order, and an encoded record fits its table as it is: each kind's
// record, read back from the JSON the encoder wrote, is stored with
// jsonb_populate_record and no conversion, and storing it again keeps one row
// per origin and identity.
func TestHubTablesTakeTheEncodedRecords(t *testing.T) {
	pool := purgetest.DB(t, "hub_contract_tables_test")
	ctx := context.Background()
	recs := sampleRecords()
	for _, k := range TableKinds() {
		table := TableName(k)
		rows, err := pool.Query(ctx, `SELECT column_name FROM information_schema.columns
			WHERE table_schema = $1 AND table_name = $2 ORDER BY ordinal_position`, Schema, table)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		var want []string
		for _, c := range TableColumns(k) {
			want = append(want, c.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s was created with %v, want %v", table, got, want)
		}

		e := envelopeOf(t, "spoke-a", recs[k])
		var data []byte
		if k.IsTelemetry() {
			data, err = EncodeBatch(NewBatch(t0, []Envelope{e}), SuppressSmallCounts)
		} else {
			data, err = EncodeEnvelope(e, SuppressSmallCounts)
		}
		if err != nil {
			t.Fatal(err)
		}
		tree, _ := readTree(data)
		env := tree.(map[string]any)
		if k.IsTelemetry() {
			env = env["envelopes"].([]any)[0].(map[string]any)
		}
		row := env["record"].(map[string]any)
		row["origin"], row["path"], row["sender"], row["batch"] = env["origin"], env["path"], env["sender"], "spokes/spoke-a/x.json"
		js, _ := json.Marshal(row)
		cols := strings.Join(want[1:], ", ")
		stmt := fmt.Sprintf(`INSERT INTO %[1]s.%[2]s (%[3]s)
			SELECT %[3]s FROM jsonb_populate_record(NULL::%[1]s.%[2]s, $1::jsonb)
			ON CONFLICT ON CONSTRAINT %[4]s DO UPDATE SET received_at = now()`,
			Schema, table, strings.ReplaceAll(cols, "received_at, ", ""), UniqueConstraintName(k))
		for range 2 {
			if _, err := pool.Exec(ctx, stmt, string(js)); err != nil {
				t.Fatalf("%s: storing the encoded record: %v", table, err)
			}
		}
		var n int
		if err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s.%s`, Schema, table)).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s holds %d rows after the record was stored twice (%v), want 1", table, n, err)
		}
	}
}
