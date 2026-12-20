package main

// A client script that leaves a pipeline configuration reading another
// client's process input loads nothing, and says which (jets/crossclient).
// Needs JETS_TEST_DSN; see jets/sessionpurge/purgetest. Run with -count=1.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

// oldFormatScript is a client's script in the form the export wrote until
// 2026-11-29: its process input and its pipeline's reference to it are the
// literal key the source database had assigned.
func oldFormatScript(client string, key string) string {
	return `DELETE FROM jetsapi."process_input" WHERE "client" = '` + client + `';
INSERT INTO jetsapi."process_input" (key,client,org,object_type,table_name,source_type,lookback_periods,entity_rdf_type,key_column,status,user_email) VALUES
  (` + key + `, '` + client + `', '', 'Claim', '` + client + `_Claim', 'file', 0, 'a:Claim', NULL, 'created', 'u@example.com')
ON CONFLICT DO NOTHING;
SELECT setval(pg_get_serial_sequence('jetsapi.process_input', 'key'), max(key)) FROM jetsapi.process_input;

DELETE FROM jetsapi."pipeline_config" WHERE "client" = '` + client + `';
INSERT INTO jetsapi."pipeline_config" (process_name,client,process_config_key,main_process_input_key,merged_process_input_keys,injected_process_input_keys,main_object_type,main_source_type,description,user_email) VALUES
  ('Map_A', '` + client + `', 1, ` + key + `, '{}', '{}', 'Claim', 'file', 'from the script', 'u@example.com')
ON CONFLICT DO NOTHING;
`
}

// Two installations' scripts whose process inputs both carry key 320: the
// first loads; the second, whose input is skipped as a conflict, would leave
// its pipeline reading the first client's input, so it loads nothing, and the
// second client keeps what it had.
func TestLoadRefusesAScriptWhosePipelineReadsAnotherClientsInput(t *testing.T) {
	pool := purgetest.DB(t, "cross_client_load")
	ctx := context.Background()
	dir := t.TempDir()
	for name, script := range map[string]string{
		"client_a_workspace_init_db.sql": oldFormatScript("client_a", "320"),
		"client_b_workspace_init_db.sql": oldFormatScript("client_b", "320"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// What client_b had before the load: its own input and a pipeline on it.
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.process_input (key, client, org, object_type, table_name, source_type,
		lookback_periods, entity_rdf_type, user_email) VALUES (330, 'client_b', '', 'Claim', 'client_b_Claim', 'file', 0, 'a:Old', 'u');
		INSERT INTO jetsapi.pipeline_config (process_name, client, process_config_key, main_process_input_key, main_object_type,
		main_source_type, description, user_email) VALUES ('Map_A', 'client_b', 1, 330, 'Claim', 'file', 'before the load', 'u')`)

	clients := "client_a"
	if err := InitializeJetsapiDb4Clients(pool, &dir, &clients, nil); err != nil {
		t.Fatalf("the first client's script: %v", err)
	}
	clients = "client_b"
	err := InitializeJetsapiDb4Clients(pool, &dir, &clients, nil)
	if err == nil || !strings.Contains(err.Error(), "client_b_workspace_init_db.sql") ||
		!strings.Contains(err.Error(), "(process Map_A, client client_b) reads, as its main input, process_input 320 of client client_a") ||
		!strings.Contains(err.Error(), "export the client's configuration again") {
		t.Fatalf("the second client's script: %v", err)
	}
	var desc, rdf string
	if err := pool.QueryRow(ctx, `SELECT pc.description, pi.entity_rdf_type FROM jetsapi.pipeline_config pc
		JOIN jetsapi.process_input pi ON pi.key = pc.main_process_input_key WHERE pc.client = 'client_b'`).Scan(&desc, &rdf); err != nil ||
		desc != "before the load" || rdf != "a:Old" {
		t.Errorf("client_b after the refused load: %q on %q (%v), want what it had", desc, rdf, err)
	}

	// Loading every client stops at the same script.
	if err := InitializeJetsapiDb(pool, &dir, nil); err == nil || !strings.Contains(err.Error(), "process_input 320 of client client_a") {
		t.Errorf("loading every client: %v", err)
	}

	// A script that does not write such a row loads as it did, the first
	// client's again included.
	clients = "client_a"
	if err := InitializeJetsapiDb4Clients(pool, &dir, &clients, nil); err != nil {
		t.Errorf("the first client's script, again: %v", err)
	}
}
