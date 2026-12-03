package datatable

import (
	"context"
	"testing"
)

// source_config.automated is deprecated (2026-12-03): nothing reads it, and
// pipeline_config.automated decides which pipelines start when a file arrives.
// The UI's statements no longer write it. They wrote the literal 0, so saving a
// source configuration reset the 1 a client's configuration had loaded.
func TestSourceConfigSaveLeavesAutomatedAlone(t *testing.T) {
	pool := createTablesFromSchema(t, "source_config")
	automated := func(key int) int {
		t.Helper()
		var v int
		if err := pool.QueryRow(context.Background(),
			`SELECT automated FROM jetsapi.source_config WHERE key = $1`, key).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	key, err := saveSourceConfig(t, pool, "source_config", sourceConfigRow("hc:Claim"))
	if err != nil {
		t.Fatal(err)
	}
	if got := automated(key); got != 0 {
		t.Fatalf("an insert stored automated %d, want the column's default 0", got)
	}
	// A client configuration's script sets it, as the workspaces' init scripts do.
	if _, err = pool.Exec(context.Background(),
		`UPDATE jetsapi.source_config SET automated = 1 WHERE key = $1`, key); err != nil {
		t.Fatal(err)
	}
	row := sourceConfigRow("hc:Claim")
	row["key"] = key
	if _, err = saveSourceConfig(t, pool, "update/source_config", row); err != nil {
		t.Fatal(err)
	}
	if got := automated(key); got != 1 {
		t.Fatalf("an update from the UI reset automated to %d", got)
	}
}
