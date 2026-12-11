package compute_pipes

import (
	"testing"
)

// A run whose main input is a domain table had an empty $FILE_KEY when its
// document names no main_input schema provider, since only the file-input
// branch of shardingInitializeCpipes filled the provider's file key, and it
// had no variable naming the session the table was written in. A pipeline
// over a domain table had to rebuild the file key from $PATH_FILE_KEY and
// $NAME_FILE_KEY.

func domainTableEnv(t *testing.T, sp *SchemaProviderSpec) map[string]any {
	t.Helper()
	args := &StartComputePipesArgs{
		FileKey:   "jetstore/input/client=c1/year=2026/month=12/day=1/claims.csv",
		SessionId: "session2",
	}
	setDomainTableInputEnv(sp, args.FileKey, "session1")
	startup := &CpipesStartup{
		ProcessName:                   "a_process",
		MainInputSchemaProviderConfig: sp,
		CpConfig:                      ComputePipesConfig{ClusterConfig: &ClusterSpec{}},
	}
	env, err := prepareCpipesEnv(args, startup)
	if err != nil {
		t.Fatalf("prepareCpipesEnv: %v", err)
	}
	return env
}

func TestDomainTableRunHasItsFileKeyAndInputSession(t *testing.T) {
	// The default provider shardingInitializeCpipes makes when the document has none.
	env := domainTableEnv(t, &SchemaProviderSpec{Type: "default", Key: "_main_input_", SourceType: "main_input"})
	want := "jetstore/input/client=c1/year=2026/month=12/day=1/claims.csv"
	if got := env["$FILE_KEY"]; got != want {
		t.Errorf("$FILE_KEY = %v, want the run's file key %s", got, want)
	}
	if got := env["$PATH_FILE_KEY"].(string) + "/" + env["$NAME_FILE_KEY"].(string); got != want {
		t.Errorf("$PATH_FILE_KEY/$NAME_FILE_KEY = %s, want %s", got, want)
	}
	if got := env["$DOMAIN_TABLE_SESSIONID"]; got != "session1" {
		t.Errorf("$DOMAIN_TABLE_SESSIONID = %v, want the input session session1", got)
	}
	if got := env["$SESSIONID"]; got != "session2" {
		t.Errorf("$SESSIONID = %v, want the run's own session session2", got)
	}
}

// A file key the document names is kept, as it is for a file input.
func TestDomainTableRunKeepsTheDocumentsFileKey(t *testing.T) {
	env := domainTableEnv(t, &SchemaProviderSpec{Type: "default", Key: "_main_input_", FileKey: "a/b/named.csv"})
	if got := env["$FILE_KEY"]; got != "a/b/named.csv" {
		t.Errorf("$FILE_KEY = %v, want the document's a/b/named.csv", got)
	}
}
