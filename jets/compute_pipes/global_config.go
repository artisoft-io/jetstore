package compute_pipes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// Global configuration: a schema provider as JSON on three registry rows, the
// workspace's (workspace_registry), the client's (client_registry) and the
// client organization's (client_org_registry), each in a column named
// schema_provider_json. Each holds what a source configuration's
// schema_provider_json may hold (schemaProviderSourceConfig): file settings
// such as encoding or delimiter, and env entries.
//
// They are the three lowest levels of the configuration a pipeline run's main
// input schema provider is assembled from, the workspace lowest:
//
//	1 workspace, 2 client, 3 client organization  (this file)
//	   the run's own configuration, as shardingInitializeCpipes assembles it:
//	   the pipeline configuration's main_input schema provider, the schema
//	   event (input_registry.schema_provider_json), process_config.env_json
//	   (env entries only) and source_config.schema_provider_json
//
// A level sets a field, or an env entry, only where every level above it
// leaves it unset. Among the three, a higher level replaces a lower one's field
// or env entry. A field set to its zero value (false, 0, "") is not set, as in a
// source configuration's merge (mergeSourceConfigSchemaProvider).
//
// The levels are read when a run starts (shardingInitializeCpipes) and merged
// into the main input schema provider there, so they are in the run's
// cpipes_startup_json and every later step of the run reads what its start
// read. With the three columns empty a run starts as it did before they
// existed: nothing is merged and the schema provider is not touched.

// globalConfigLevel is one level's schema_provider_json, and the name of the
// row it was read from, for the error message.
type globalConfigLevel struct {
	name string
	json string
}

// globalConfigStmt reads the three levels of a run, NULL where a row or its
// value is missing: $1 the workspace name, $2 the client, $3 the organization.
const globalConfigStmt = `SELECT
	(SELECT schema_provider_json FROM jetsapi.workspace_registry WHERE workspace_name = $1),
	(SELECT schema_provider_json FROM jetsapi.client_registry WHERE client = $2),
	(SELECT schema_provider_json FROM jetsapi.client_org_registry WHERE client = $2 AND org = $3)`

// queryGlobalConfig reads the three levels of a run of workspace, client and
// org, lowest first.
func queryGlobalConfig(ctx context.Context, db rowQuerier, workspace, client, org string) ([]globalConfigLevel, error) {
	var ws, cl, co sql.NullString
	err := db.QueryRow(ctx, globalConfigStmt, workspace, client, org).Scan(&ws, &cl, &co)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42703" { // undefined_column
			return nil, fmt.Errorf("the registries' schema_provider_json is missing: the database schema predates this release "+
				"and needs update_db -migrateDb (%v)", err)
		}
		return nil, fmt.Errorf("while reading the global configuration of workspace %q, client %q and organization %q: %v",
			workspace, client, org, err)
	}
	return []globalConfigLevel{
		{name: fmt.Sprintf("workspace %q", workspace), json: ws.String},
		{name: fmt.Sprintf("client %q", client), json: cl.String},
		{name: fmt.Sprintf("client %q organization %q", client, org), json: co.String},
	}, nil
}

// applyGlobalConfig reads the global configuration of the run and merges it
// below what sp already holds (mergeGlobalConfig). The run's client and
// organization are runClientOrg's, and a run whose client is empty is refused
// (errNoClient) before anything is read.
func applyGlobalConfig(ctx context.Context, db rowQuerier, workspace, client, org string, sp *SchemaProviderSpec) error {
	client, org = runClientOrg(sp, client, org)
	if client == "" {
		return errNoClient(workspace)
	}
	levels, err := queryGlobalConfig(ctx, db, workspace, client, org)
	if err != nil {
		return err
	}
	return mergeGlobalConfig(levels, sp)
}

// runClientOrg is the client and organization whose levels a run reads: sp's
// env $CLIENT and $ORG when its schema event (or the pipeline configuration's
// main input provider) sets them, as the Jets_Loader's does (its registration's
// client is Any), and the input registration's, client and org, otherwise.
//
// The two are not read alike, deliberately:
//
//   - An empty $ORG is an organization. Some clients' organizations are the
//     empty string, for historical reasons (input_registry.org and
//     source_config.org default to it), so a $ORG of "" is taken as given and
//     the client/organization level read is the client's row of org "".
//   - A client cannot be empty, so an empty $CLIENT names no client and the
//     registration's is used. A run whose resolved client is still empty is
//     refused at its start (applyGlobalConfig). From 2026-12-13 nothing
//     upstream can give it one: input_registry, source_config and
//     pipeline_config refuse an empty client (CHECK client <> '' in
//     jets_schema.json). Until then the run was only reported, with a warning,
//     because input_registry.client was NOT NULL with no check against "".
func runClientOrg(sp *SchemaProviderSpec, client, org string) (string, string) {
	if v, ok := sp.Env["$CLIENT"].(string); ok && v != "" {
		client = v
	}
	if v, ok := sp.Env["$ORG"].(string); ok {
		org = v
	}
	return client, org
}

// errNoClient is the refusal of a run of workspace whose client is empty, and
// names where the client was looked for.
func errNoClient(workspace string) error {
	return fmt.Errorf("error: the run of workspace %q has no client: neither its main input schema provider's $CLIENT "+
		"(the pipeline configuration's main_input schema provider or the schema event) nor its main input registration "+
		"(input_registry.client) names one, and a run cannot start without a client", workspace)
}

// mergeGlobalConfig merges levels, lowest first, below what sp holds: a field
// of schemaProviderSourceConfig is set where sp's is unset (zero), and an env
// entry where sp.Env has no such key. A level that is blank is skipped, and
// when every level is, sp is left untouched.
func mergeGlobalConfig(levels []globalConfigLevel, sp *SchemaProviderSpec) error {
	fields := map[string]json.RawMessage{}
	env := map[string]any{}
	for _, level := range levels {
		if strings.TrimSpace(level.json) == "" {
			continue
		}
		var sub schemaProviderSourceConfig
		if err := json.Unmarshal([]byte(level.json), &sub); err != nil {
			return fmt.Errorf("while unmarshaling the schema_provider_json of %s (global configuration): %v", level.name, err)
		}
		set, err := setFields(&sub)
		if err != nil {
			return fmt.Errorf("while reading the schema_provider_json of %s (global configuration): %v", level.name, err)
		}
		for k, v := range set {
			fields[k] = v
		}
		for k, v := range sub.Env {
			env[k] = v
		}
	}
	if len(fields) == 0 && len(env) == 0 {
		return nil
	}

	// What sp already sets of the same fields stays.
	if len(fields) > 0 {
		b, err := json.Marshal(sp)
		if err != nil {
			return fmt.Errorf("while marshaling the main input schema provider: %v", err)
		}
		var current schemaProviderSourceConfig
		if err = json.Unmarshal(b, &current); err != nil {
			return fmt.Errorf("while reading the main input schema provider: %v", err)
		}
		set, err := setFields(&current)
		if err != nil {
			return fmt.Errorf("while reading the main input schema provider: %v", err)
		}
		for k := range set {
			delete(fields, k)
		}
	}
	if len(fields) > 0 {
		b, err := json.Marshal(fields)
		if err != nil {
			return fmt.Errorf("while marshaling the global configuration: %v", err)
		}
		if err = json.Unmarshal(b, sp); err != nil {
			return fmt.Errorf("while merging the global configuration: %v", err)
		}
	}
	if len(env) > 0 && sp.Env == nil {
		sp.Env = make(map[string]any, len(env))
	}
	for k, v := range env {
		if _, ok := sp.Env[k]; !ok {
			sp.Env[k] = v
		}
	}
	return nil
}

// setFields returns the fields sub sets, env excepted, each as its JSON value.
// A field at its zero value is not set: it is omitted when marshaled.
func setFields(sub *schemaProviderSourceConfig) (map[string]json.RawMessage, error) {
	withoutEnv := *sub
	withoutEnv.Env = nil
	b, err := json.Marshal(&withoutEnv)
	if err != nil {
		return nil, err
	}
	set := map[string]json.RawMessage{}
	if err = json.Unmarshal(b, &set); err != nil {
		return nil, err
	}
	return set, nil
}

// GlobalConfigKeys are the keys a global configuration's schema provider may
// hold: those of a source configuration's schema_provider_json, and comment,
// free text JetStore does not read.
func GlobalConfigKeys() []string {
	keys := []string{"comment"}
	t := reflect.TypeOf(schemaProviderSourceConfig{})
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			keys = append(keys, name)
		}
	}
	sort.Strings(keys)
	return keys
}

// Why a global configuration may not set an env entry a run sets itself.
const (
	// The start sets it after the global levels are merged, on every run.
	runEnvOverwritten = "set by every run's start over any global value, so a global value does nothing"
	// The start fills it only where no level has: a global value would
	// replace the run's own.
	runEnvFilledWhenUnset = "filled by the run's start only when no configuration sets it, so a global value would replace every run's own"
	// The start sets it for some runs only: a global value would apply to
	// the others.
	runEnvSomeRuns = "set by the run's start for some runs only, so a global value would apply to every other run"
)

// runEnvKeys are the env entries a run's start sets itself, each with why a
// global configuration may not set it. The global levels are merged into the
// main input schema provider first (applyGlobalConfig, in
// shardingInitializeCpipes); the start then sets these:
//
//   - every run: the date and period variables, $INFER_BACKEND, ${TABLE_NAME}
//     and ${SOURCE_TYPE} (shardingInitializeCpipes); $FILE_KEY to
//     $MAIN_SCHEMA_NAME (prepareCpipesEnv); the sharding sizes
//     (setClusterShardingEnv, and StartReducingComputePipes); $SHARD_ID and
//     $JETS_PARTITION_LABEL (CoordinateComputePipes).
//   - when unset: $CLIENT and $OBJECT_TYPE, from the run's registration
//     (shardingInitializeCpipes).
//   - some runs: $ORG, with $CLIENT and $OBJECT_TYPE, from the source
//     configuration of a file input; ${REQUEST_ID} when the run has one
//     (prepareCpipesEnv); $DOMAIN_TABLE_SESSIONID for a domain table input
//     (setDomainTableInputEnv).
var runEnvKeys = map[string]string{
	"$DATE_FILE_KEY":          runEnvOverwritten,
	"$YEAR":                   runEnvOverwritten,
	"$MONTH":                  runEnvOverwritten,
	"$DAY":                    runEnvOverwritten,
	"${MONTH_PERIOD}":         runEnvOverwritten,
	"${WEEK_PERIOD}":          runEnvOverwritten,
	"${DAY_PERIOD}":           runEnvOverwritten,
	"$INFER_BACKEND":          runEnvOverwritten,
	"${TABLE_NAME}":           runEnvOverwritten,
	"${SOURCE_TYPE}":          runEnvOverwritten,
	"$FILE_KEY":               runEnvOverwritten,
	"$SESSIONID":              runEnvOverwritten,
	"$PROCESS_NAME":           runEnvOverwritten,
	"$PATH_FILE_KEY":          runEnvOverwritten,
	"$NAME_FILE_KEY":          runEnvOverwritten,
	"$FULL_INPUT_FILE_KEY":    runEnvOverwritten,
	"$INPUT_BUCKET":           runEnvOverwritten,
	"$MAIN_SCHEMA_NAME":       runEnvOverwritten,
	"$SHARD_ID":               runEnvOverwritten,
	"$JETS_PARTITION_LABEL":   runEnvOverwritten,
	"$MULTI_STEP_SHARDING":    runEnvOverwritten,
	"multi_step_sharding":     runEnvOverwritten,
	"${TOTAL_FILE_SIZE}":      runEnvOverwritten,
	"total_file_size_bytes":   runEnvOverwritten,
	"${TOTAL_FILE_SIZE_GB}":   runEnvOverwritten,
	"total_file_size_gb":      runEnvOverwritten,
	"$NBR_PARTITIONS":         runEnvOverwritten,
	"nbr_partitions":          runEnvOverwritten,
	"$MAIN_INPUT_ROW_COUNT":   runEnvOverwritten,
	"main_input_row_count":    runEnvOverwritten,
	"$CLIENT":                 runEnvFilledWhenUnset,
	"$OBJECT_TYPE":            runEnvFilledWhenUnset,
	"$ORG":                    runEnvSomeRuns,
	"${REQUEST_ID}":           runEnvSomeRuns,
	"$DOMAIN_TABLE_SESSIONID": runEnvSomeRuns,
}

// ValidateGlobalConfig is the check a save of a global configuration makes:
// blank text is no configuration, and anything else must be a JSON object
// whose keys are GlobalConfigKeys and whose values decode. A run reads a
// key it does not know as nothing, as it does a source configuration's; the
// save refuses it, since at this level it would otherwise apply to every run
// and change none. Its env may not set an entry a run sets itself
// (runEnvKeys): at this level it would either change nothing or replace the
// run's own value in every run.
//
// A value saved before this check is not migrated: a run reads it as before,
// and its next save is refused until the entry is removed.
func ValidateGlobalConfig(text string) error {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &object); err != nil {
		return fmt.Errorf("the schema provider must be a JSON object: %v", err)
	}
	if object == nil {
		return errors.New("the schema provider must be a JSON object, not null")
	}
	known := map[string]bool{}
	for _, k := range GlobalConfigKeys() {
		known[k] = true
	}
	var unknown []string
	for k := range object {
		if !known[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return fmt.Errorf("the schema provider sets %s, which a global configuration does not hold; it may hold %s",
			strings.Join(unknown, ", "), strings.Join(GlobalConfigKeys(), ", "))
	}
	delete(object, "comment")
	b, err := json.Marshal(object)
	if err != nil {
		return err
	}
	var sub schemaProviderSourceConfig
	if err = json.Unmarshal(b, &sub); err != nil {
		return fmt.Errorf("the schema provider does not decode: %v", err)
	}
	var runSet []string
	for k := range sub.Env {
		if why, ok := runEnvKeys[k]; ok {
			runSet = append(runSet, fmt.Sprintf("%s (%s)", k, why))
		}
	}
	if len(runSet) > 0 {
		sort.Strings(runSet)
		return fmt.Errorf("the schema provider's env sets what a run's start sets, which a global configuration does not hold: %s",
			strings.Join(runSet, "; "))
	}
	return nil
}
