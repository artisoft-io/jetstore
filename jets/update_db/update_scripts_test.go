package main

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// UpdateSourceConfig writes the domain keys of each row, and not the
// jets:hashing_override instruction. Skipped unless JETS_TEST_DSN names a
// PostgreSQL to write to; testmain_test.go gives the package its own database.
func TestUpdateSourceConfigLeavesOutTheHashingInstruction(t *testing.T) {
	dsn := os.Getenv("JETS_TEST_DSN")
	if dsn == "" {
		t.Skip("JETS_TEST_DSN is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	// The table alone, with the columns the script reads and writes
	if _, err = pool.Exec(ctx, `DROP SCHEMA IF EXISTS jetsapi CASCADE; CREATE SCHEMA jetsapi;
		CREATE TABLE jetsapi.source_config (key int PRIMARY KEY, object_type text, domain_keys_json text, domain_keys text[]);
		INSERT INTO jetsapi.source_config (key, object_type, domain_keys_json) VALUES
		 (1, 'Claim', NULL),
		 (2, 'Claim', '"Claim_ID"'),
		 (3, 'Claim', '{"Claim":"Claim_ID","Eligibility":["a"],"jets:hashing_override":"none"}')`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, "DROP SCHEMA IF EXISTS jetsapi CASCADE") })
	if err = UpdateSourceConfig(pool); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[int][]string{1: {"Claim"}, 2: {"Claim"}, 3: {"Claim", "Eligibility"}} {
		var got []string
		if err = pool.QueryRow(ctx, "SELECT domain_keys FROM jetsapi.source_config WHERE key = $1", key).Scan(&got); err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("row %d: domain_keys is %v, want %v", key, got, want)
		}
	}
}
