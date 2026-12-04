package stack

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/purge_database/delegate"
)

// The purge's settings reach the Lambda and the apiserver under the names the
// purge reads, so a preview from the UI cannot read a setting the scheduled run
// does not, or miss one it does.
func TestPurgeSettingsAreTheDelegates(t *testing.T) {
	if !reflect.DeepEqual(purgeSettingNames, delegate.SettingNames()) {
		t.Errorf("the stack passes %v and the purge reads %v", purgeSettingNames, delegate.SettingNames())
	}
}

// The purge Lambda's environment carries each setting as the deployment sets it,
// and PURGE_DRY_RUN beside them; unset arrives present and empty.
func TestPurgeDataLambdaEnvironmentCarriesTheSettings(t *testing.T) {
	t.Setenv("RETENTION_DAYS", "30")
	t.Setenv("DOMAIN_TABLES_RETENTION_DAYS", "20")
	unsetEnv(t, "AGENT_AUDIT_RETENTION_DAYS")
	t.Setenv("PURGE_DRY_RUN", "false")
	env := *purgeDataLambdaEnvironment(nil)
	for name, want := range map[string]string{"RETENTION_DAYS": "30", "DOMAIN_TABLES_RETENTION_DAYS": "20",
		"AGENT_AUDIT_RETENTION_DAYS": "", "PURGE_DRY_RUN": "false"} {
		v, ok := env[name]
		if !ok || v == nil || *v != want {
			t.Errorf("the purge Lambda's %s is %v, want %q", name, v, want)
		}
	}
	for _, name := range delegate.SettingNames() {
		if _, ok := env[name]; !ok {
			t.Errorf("the purge Lambda's environment has no %s", name)
		}
	}
}

// Both environments are built through addPurgeSettings: the Lambda's in
// purgeDataLambdaEnvironment, the apiserver's in BuildUiService. Source-level,
// for the reason build_ui_service_test.go's grace-period test gives: what the
// container gets is decided by a synth this test cannot run.
func TestBothEnvironmentsAddThePurgeSettings(t *testing.T) {
	for file, call := range map[string]string{
		"build_lambdas.go":    "addPurgeSettings(map[string]*string{",
		"build_ui_service.go": "addPurgeSettings(uiEnvironment)",
	} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(src), call) {
			t.Errorf("%s does not call %s: the purge's settings would not reach it", file, call)
		}
	}
	env := addPurgeSettings(map[string]*string{})
	if len(env) != len(purgeSettingNames) {
		t.Errorf("addPurgeSettings added %d entries, want %d", len(env), len(purgeSettingNames))
	}
}
