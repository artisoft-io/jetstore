package stack

import (
	"os"

	jsii "github.com/aws/jsii-runtime-go"
)

// purgeSettingNames are the deployment variables the session purge reads its
// settings from: the purge Lambda for its daily run, and the apiserver for the
// Session Registry tab's Preview Purge, which runs the same dry run on demand
// (jets/purge_database/delegate, SettingNames and Preview). Both are given them by
// addPurgeSettings, from the same variables, so a preview reads what the
// scheduled run reads. purge_settings_test.go holds this list to the
// delegate's and both environments to this list.
//
// PURGE_DRY_RUN is the Lambda's alone: the preview is a dry run whatever it says.
var purgeSettingNames = []string{"RETENTION_DAYS", "DOMAIN_TABLES_RETENTION_DAYS", "AGENT_AUDIT_RETENTION_DAYS"}

// addPurgeSettings adds the purge's settings to a container or Lambda
// environment, each as the deployment sets it; unset arrives present and empty,
// which the purge reads as unset.
func addPurgeSettings(env map[string]*string) map[string]*string {
	for _, name := range purgeSettingNames {
		env[name] = jsii.String(os.Getenv(name))
	}
	return env
}
