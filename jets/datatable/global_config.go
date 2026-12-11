package datatable

import (
	"fmt"
	"strings"

	"github.com/artisoft-io/jetstore/jets/compute_pipes"
)

// globalConfigStatements are the statements that save a global configuration,
// the schema provider of the workspace, a client or a client organization
// (sql_stmts.go; jets/compute_pipes/global_config.go).
var globalConfigStatements = map[string]bool{
	"update/workspace_global_config": true,
	"update/client_global_config":    true,
	"update/org_global_config":       true,
}

// normaliseGlobalConfig checks row["schema_provider_json"] before a global
// configuration statement binds it, and leaves in the row what the statement
// expects: absent, nil or blank text becomes "", which the statement stores as
// NULL, and anything else must be text compute_pipes.ValidateGlobalConfig
// accepts, stored as written. Otherwise the request is refused, and a value
// that would apply to every run of the workspace, the client or the
// organization and stop each of them at its start is never stored.
func normaliseGlobalConfig(row map[string]any) error {
	raw, ok := row["schema_provider_json"]
	if !ok || raw == nil {
		row["schema_provider_json"] = ""
		return nil
	}
	text, ok := raw.(string)
	if !ok {
		return fmt.Errorf("global configuration: schema_provider_json must be JSON text, got %T", raw)
	}
	if strings.TrimSpace(text) == "" {
		row["schema_provider_json"] = ""
		return nil
	}
	if err := compute_pipes.ValidateGlobalConfig(text); err != nil {
		return fmt.Errorf("global configuration: %v", err)
	}
	return nil
}
