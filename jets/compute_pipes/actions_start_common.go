package compute_pipes

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var workspaceHome, wsPrefix string

func init() {
	workspaceHome = os.Getenv("WORKSPACES_HOME")
	wsPrefix = os.Getenv("WORKSPACE")
}

func WorkspaceHome() string {
	return workspaceHome
}

func WorkspacePrefix() string {
	return wsPrefix
}

// Collect and prepare cpipes configuration for both sharding and reducing steps.
// InputColumns correspond to the domain column in the main input file, which
// can be a subset of the columns in the main_input schema provider based on
// source_config table.
// InputColumns can be empty if needs to be read from the input file.
// InputColumnsOriginal: the input columns before uniquefying, empty if InputColumns is empty or unique.
// MainInputDomainKeysSpec contains the domain keys spec based on source_config
// table, which can be overriden by value from the main schema provider.
// MainInputDomainClass applies when input_registry.input_type = 'domain_table'
// IsMergeFileOnly is for the special case of a pipeline with ONLY a merge file step.
type CpipesStartup struct {
	CpConfig                      ComputePipesConfig         `json:"compute_pipes_config"`
	ProcessName                   string                     `json:"process_name,omitempty"`
	InputColumns                  []string                   `json:"input_columns,omitempty"`
	InputColumnsOriginal          []string                   `json:"input_columns_original,omitempty"`
	MainInputSchemaProviderConfig *SchemaProviderSpec        `json:"main_input_schema_provider_config,omitzero"`
	MainInputDomainKeysSpec       *DomainKeysSpec            `json:"main_input_domain_keys_spec,omitzero"`
	MainInputDomainClass          string                     `json:"main_input_domain_class,omitempty"`
	DomainKeysSpecByClass         map[string]*DomainKeysSpec `json:"domain_keys_spec_by_class,omitzero"`
	EnvSettings                   map[string]any             `json:"env_settings,omitzero"`
	PipelineConfigKey             int                        `json:"pipeline_config_key,omitempty"`
	InputSessionId                string                     `json:"input_session_id,omitempty"`
	SourcePeriodKey               int                        `json:"source_period_key,omitempty"`
	OperatorEmail                 string                     `json:"operator_email,omitempty"`
	IsMergeFileOnly               bool                       `json:"is_merge_file_only,omitempty"`
	inputColumnsSelection         *inputColumnsSelection     // input_columns on csv or xlsx (input_columns.go)
	firstFile                     *mainInputFirstFile        // the first file's header (takeFileHeader)
}

func (args *StartComputePipesArgs) reducingInitializeCpipes(ctx context.Context, dbpool *pgxpool.Pool) (*CpipesStartup, error) {
	// Get the cpipes startup info from cpipes_execution_status table
	stmt := "SELECT cpipes_startup_json, input_parquet_schema_json, input_row_columns_json FROM jetsapi.cpipes_execution_status WHERE session_id = $1"
	var cpipesStartupJson string
	var inputParquetSchemaJson string
	var inputRowColumnsJson string
	var cpipesStartup = CpipesStartup{}
	err := dbpool.QueryRow(ctx, stmt, args.SessionId).Scan(&cpipesStartupJson, &inputParquetSchemaJson, &inputRowColumnsJson)
	if err != nil {
		return nil, fmt.Errorf("error while getting cpipes startup info: %v", err)
	}
	// Unmarshal the cpipesStartupJson
	err = json.Unmarshal([]byte(cpipesStartupJson), &cpipesStartup)
	if err != nil {
		return nil, fmt.Errorf("error while unmarshalling cpipes startup json: %v", err)
	}

	// Connect the MainInputSchemaProviderConfig pointer
	cpipesStartup.MainInputSchemaProviderConfig = GetSchemaProviderConfigBySourceType(cpipesStartup.CpConfig.SchemaProviders, "main_input")
	if cpipesStartup.MainInputSchemaProviderConfig == nil {
		return nil, fmt.Errorf("error: main_input schema provider not found in cpipes config")
	}

	// Unmarshal the inputParquetSchemaJson into MainInputSchemaProvider.ParquetSchema
	var schema ParquetSchemaInfo
	err = json.Unmarshal([]byte(inputParquetSchemaJson), &schema)
	if err != nil {
		return nil, fmt.Errorf("while unmarshalling input_parquet_schema_json ->%s<-: %v", inputParquetSchemaJson, err)
	}
	if len(schema.Fields) > 0 {
		cpipesStartup.MainInputSchemaProviderConfig.ParquetSchema = &schema
	}

	// Unmarshal the inputRowColumnsJson into InputColumns and InputColumnsOriginal
	var inputRowColumns InputRowColumns
	err = json.Unmarshal([]byte(inputRowColumnsJson), &inputRowColumns)
	if err != nil {
		return nil, fmt.Errorf("while unmarshalling input_row_columns_json ->%s<-: %v", inputRowColumnsJson, err)
	}
	cpipesStartup.InputColumns = inputRowColumns.MainInput
	cpipesStartup.InputColumnsOriginal = inputRowColumns.OriginalHeaders

	// Set the Cpipes env settings to be the same as the  schema provider env
	cpipesStartup.EnvSettings = cpipesStartup.MainInputSchemaProviderConfig.Env
	return &cpipesStartup, nil
}

func (args *StartComputePipesArgs) shardingInitializeCpipes(ctx context.Context, dbpool *pgxpool.Pool) (*CpipesStartup, error) {
	cpipesStartup := &CpipesStartup{}
	var err error

	// Check if we need to sync the workspace files (a sync that brings new files
	// clears what is cached from the old ones)
	_, err = syncComputePipesWorkspace(dbpool)
	if err != nil {
		return nil, fmt.Errorf("error while synching workspace files from db: %v", err)
	}

	// get pe info and pipeline config
	// cpipesConfigFN is cpipes config file name within workspace
	// tableName is the input_registry.table_name, needed when source_type = 'domain_table' since it correspond to className
	// Read schema_provider_json from source_config and env_json from process_config.
	log.Println("CPIPES, loading pipeline configurations")
	row, err := queryPipelineConfig(ctx, dbpool, args.PipelineExecKey)
	if err != nil {
		return cpipesStartup, fmt.Errorf("query pipeline configurations failed: %v", err)
	}
	// A run naming a pipeline configuration that no longer exists would run
	// without the pipeline's rule configuration and fail when it registers its
	// domain tables: refuse it at its start.
	if err = row.pipelineMissing(args.PipelineExecKey); err != nil {
		return cpipesStartup, err
	}
	client, org, objectType, tableName, sourceType := row.client, row.org, row.objectType, row.tableName, row.sourceType
	schemaProviderJson, cpipesConfigFN, envJson := row.schemaProviderJson, row.cpipesConfigFN, row.envJson
	monthPeriod, weekPeriod, dayPeriod := row.monthPeriod, row.weekPeriod, row.dayPeriod
	year, month, day := row.year, row.month, row.day
	cpipesStartup.SourcePeriodKey, cpipesStartup.PipelineConfigKey = row.sourcePeriodKey, row.pipelineConfigKey
	cpipesStartup.ProcessName, cpipesStartup.InputSessionId, cpipesStartup.OperatorEmail =
		row.processName, row.inputSessionId, row.operatorEmail
	if !cpipesConfigFN.Valid || len(cpipesConfigFN.String) == 0 {
		return cpipesStartup, fmt.Errorf("error: process_config table does not have a cpipes config file name in main_rules column")
	}

	// Get the cpipes_config json from workspace
	configFile := fmt.Sprintf("%s/%s/%s", workspaceHome, wsPrefix, cpipesConfigFN.String)
	err = loadStartConfig(configFile, cpipesConfigFN.String, &cpipesStartup.CpConfig)
	if err != nil {
		return cpipesStartup, err
	}

	// Get the schema provider from schemaProviderJson:
	//   - Populate the input columns (cpipesStartup.InputColumns)
	//   - Populate inputFormat, compression, delimiter, detect_encoding
	//   - Populate inputFormatDataJson for xlsx
	//   - Put SchemaName into env (done in CoordinateComputePipes)
	//   - Put the schema provider in compute pipes json
	// First find if a schema provider already exist for "main_input"
	cpipesStartup.MainInputSchemaProviderConfig = GetSchemaProviderConfigBySourceType(cpipesStartup.CpConfig.SchemaProviders, "main_input")
	if cpipesStartup.MainInputSchemaProviderConfig == nil {
		// Create and initialize a default SchemaProviderSpec
		cpipesStartup.MainInputSchemaProviderConfig = &SchemaProviderSpec{
			Type:       "default",
			Key:        "_main_input_",
			SourceType: "main_input",
			Client:     client,
			Vendor:     org,
			ObjectType: objectType,
			Env:        make(map[string]any),
		}
		if cpipesStartup.CpConfig.SchemaProviders == nil {
			cpipesStartup.CpConfig.SchemaProviders = make([]*SchemaProviderSpec, 0)
		}
		cpipesStartup.CpConfig.SchemaProviders = append(cpipesStartup.CpConfig.SchemaProviders, cpipesStartup.MainInputSchemaProviderConfig)
	} else {
		if cpipesStartup.MainInputSchemaProviderConfig.Env == nil {
			cpipesStartup.MainInputSchemaProviderConfig.Env = make(map[string]any)
		}
		// Initialize unspecified value in main schema provider using the source_config table values
		if cpipesStartup.MainInputSchemaProviderConfig.Client == "" {
			cpipesStartup.MainInputSchemaProviderConfig.Client = client
		}
		if cpipesStartup.MainInputSchemaProviderConfig.Vendor == "" {
			cpipesStartup.MainInputSchemaProviderConfig.Vendor = org
		}
		if cpipesStartup.MainInputSchemaProviderConfig.ObjectType == "" {
			cpipesStartup.MainInputSchemaProviderConfig.ObjectType = objectType
		}
		if awsi.IsJetStoreBucket(cpipesStartup.MainInputSchemaProviderConfig.Bucket) {
			cpipesStartup.MainInputSchemaProviderConfig.Bucket = bucketName
		}
		if cpipesStartup.MainInputSchemaProviderConfig.FileKey == "" {
			cpipesStartup.MainInputSchemaProviderConfig.FileKey = args.FileKey
		}
	}
	mainInputSchemaProvider := cpipesStartup.MainInputSchemaProviderConfig
	if len(schemaProviderJson) > 0 {
		err = json.Unmarshal([]byte(schemaProviderJson), mainInputSchemaProvider)
		if err != nil {
			return cpipesStartup, fmt.Errorf("while unmarshaling schema_provider_json: %s", err)
		}
	}

	// The global configuration of the workspace, the client and the client
	// organization (global_config.go). It sets only what the run's own
	// configuration leaves unset: the pipeline configuration and the schema
	// event, merged above, keep their values, and process_config.env_json and
	// source_config.schema_provider_json, merged further down, replace its.
	if err = applyGlobalConfig(ctx, dbpool, wsPrefix, client, org, mainInputSchemaProvider); err != nil {
		return cpipesStartup, err
	}

	// Set the period ID env vars for lookback_periods
	mainInputSchemaProvider.Env["${MONTH_PERIOD}"] = monthPeriod
	mainInputSchemaProvider.Env["${WEEK_PERIOD}"] = weekPeriod
	mainInputSchemaProvider.Env["${DAY_PERIOD}"] = dayPeriod
	mainInputSchemaProvider.Env["$DATE_FILE_KEY"] = time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	mainInputSchemaProvider.Env["$YEAR"] = year
	mainInputSchemaProvider.Env["$MONTH"] = month
	mainInputSchemaProvider.Env["$DAY"] = day
	// Copy INFER_BACKEND from the process environment into the cpipes env, so that a
	// conditional_config can replace an infer operator with the backend the deployment
	// is actually running without editing the workspace. The value names a backend
	// ("vllm"), and the pipeline decides what it means: the host operator stays the
	// default and the `then` names the alternative.
	//
	// Set unconditionally rather than only when present, so a `when` node reading it
	// with a select leaf gets the empty string rather than nil. That keeps the
	// comparison total: an unset INFER_BACKEND is a value that matches nothing, not an
	// absent key whose behaviour depends on the operator it is compared with.
	//
	// Set *before* the env_json merge below, which is what makes a process_config able
	// to override it. The deployment says what is running; a pipeline may still pin a
	// backend, for a bake-off or while one server is being replaced.
	//
	// Only this path reads the process environment. reducingInitializeCpipes replays
	// this map out of cpipes_startup_json, so every step of one run sees the value
	// sharding captured -- a service redeployed mid-run cannot move a pipeline from one
	// backend to the other between steps.
	mainInputSchemaProvider.Env["$INFER_BACKEND"] = os.Getenv("INFER_BACKEND")

	// Merge the env var from process_config with mainInputSchemaProvider.Env
	if envJson.Valid && len(envJson.String) > 0 {
		err = json.Unmarshal([]byte(envJson.String), &mainInputSchemaProvider.Env)
		if err != nil {
			return cpipesStartup, fmt.Errorf("while unmarshaling env_json: %s", err)
		}
	}

	// Don't overrite client and object type if already set (Jets_Loader use case)
	if mainInputSchemaProvider.Env["$CLIENT"] == nil {
		mainInputSchemaProvider.Env["$CLIENT"] = client
	}
	if mainInputSchemaProvider.Env["$OBJECT_TYPE"] == nil {
		mainInputSchemaProvider.Env["$OBJECT_TYPE"] = objectType
	}

	// Add tableName and source_type to mainInputSchemaProvider.Env
	mainInputSchemaProvider.Env["${TABLE_NAME}"] = tableName
	mainInputSchemaProvider.Env["${SOURCE_TYPE}"] = sourceType

	var classNames map[string]bool
	var icJson, icDomainKeys, icPosCsv sql.NullString

	// Check if we have a special case of a pipeline containing only a merge file step,
	// in which case we want to skip the sharding step and go directly to the merge file step
	// with the main input file (submitted file key) as the input of the merge file step.
	if len(cpipesStartup.CpConfig.ConditionalPipesConfig) == 1 &&
		len(cpipesStartup.CpConfig.ConditionalPipesConfig[0].PipesConfig) > 0 &&
		cpipesStartup.CpConfig.ConditionalPipesConfig[0].PipesConfig[0].Type == "merge_files" {
		cpipesStartup.IsMergeFileOnly = true
		goto wrapUp
	}

	if sourceType == "file" {
		// log.Printf("*** sourceType is 'file', mainInputSchemaProvider after merging with process_config env: %+v\n", mainInputSchemaProvider)
		// Get the source_config information
		var scClient, scOrg, scObjectType string
		var isPartFile int
		var inputFormat, compression string
		var inputFormatDataJson, scSchemaProviderJson sql.NullString
		scTableName := tableName
		if mainInputSchemaProvider.UseOriginSourceConfig {
			env := mainInputSchemaProvider.Env
			scTableName, _ = env["${TABLE_NAME}"].(string)
		}
		stmt := `
			SELECT sc.client, sc.org, sc.object_type,
				sc.input_columns_json, sc.input_columns_positions_csv, sc.domain_keys_json, 
				sc.input_format, sc.compression, sc.is_part_files, sc.input_format_data_json, sc.schema_provider_json
			FROM 
				jetsapi.source_config sc
			WHERE sc.table_name = $1`
		err = dbpool.QueryRow(ctx, stmt, scTableName).Scan(
			&scClient, &scOrg, &scObjectType,
			&icJson, &icPosCsv, &icDomainKeys, &inputFormat, &compression, &isPartFile, &inputFormatDataJson, &scSchemaProviderJson)
		if err != nil {
			return cpipesStartup, fmt.Errorf("query source_config failed for table: %s, error: %v", scTableName, err)
		}

		// Merge a sub-set of fields from the source_config schema_provider_json into mainInputSchemaProvider
		if scSchemaProviderJson.Valid && len(scSchemaProviderJson.String) > 0 {
			if err = mergeSourceConfigSchemaProvider(scSchemaProviderJson.String, mainInputSchemaProvider); err != nil {
				return cpipesStartup, err
			}
		}

		// Put the scource_config client, org, and object_type in mainInputSchemaProvider.Env
		mainInputSchemaProvider.Env["$CLIENT"] = scClient
		mainInputSchemaProvider.Env["$ORG"] = scOrg
		mainInputSchemaProvider.Env["$OBJECT_TYPE"] = scObjectType

		if isPartFile == 1 {
			mainInputSchemaProvider.IsPartFiles = true
		}

		if mainInputSchemaProvider.FileKey == "" {
			mainInputSchemaProvider.FileKey = args.FileKey
		}

		if mainInputSchemaProvider.Format == "" {
			mainInputSchemaProvider.Format = inputFormat
		}

		if mainInputSchemaProvider.Compression == "" {
			mainInputSchemaProvider.Compression = compression
		}

		if mainInputSchemaProvider.InputFormatDataJson == "" {
			mainInputSchemaProvider.InputFormatDataJson = inputFormatDataJson.String
		}
	}
	// Adjust ChannelSpec having columns specified by a jetrules class
	// ----------------------------------------------------------------
	classNames = make(map[string]bool)
	if sourceType == "domain_table" {
		classNames[tableName] = true // since domain class name is the table_name for source_type = 'domain_table'
	}
	for i := range cpipesStartup.CpConfig.Channels {
		chSpec := &cpipesStartup.CpConfig.Channels[i]
		if len(chSpec.ClassName) > 0 {
			// Apply env var substitution to the class name
			chSpec.ClassName = utils.ReplaceEnvVars(chSpec.ClassName, mainInputSchemaProvider.Env)
			// Get the columns from the local workspace
			columns, err := GetDomainProperties(chSpec.ClassName, chSpec.DirectPropertiesOnly)
			if err != nil {
				return cpipesStartup, fmt.Errorf(
					"while getting domain properties for channel spec class name %s: %v (does the class as_table: true needs to be set?)",
					chSpec.ClassName, err)
			}
			if len(chSpec.Columns) > 0 {
				columns = append(columns, chSpec.Columns...)
			}
			chSpec.Columns = columns
			if len(chSpec.DomainKeys) == 0 {
				// Only get the DomainKeyInfo from domain_keys_registry if not specified
				// in cpipes config via DomainKeys
				classNames[chSpec.ClassName] = true
			}
		}
	}

	cpipesStartup.DomainKeysSpecByClass = make(map[string]*DomainKeysSpec, len(classNames))
	// log.Printf("***@@@ initialize CPIPES Class Names are %v\n", classNames)
	if len(classNames) > 0 {
		// Get the domain_key_json from domain_keys_registry table
		// Example of how this table is populated from base__workspace_init_db.sql:
		// INSERT INTO jetsapi.domain_keys_registry (entity_rdf_type, object_types, domain_keys_json) VALUES
		// ('ex:Eligibility', '{"Eligibility"}', '{"Eligibility":"ex:Generated_ID","jets:hashing_override":"none"}'),
		// The class names come from the pipeline configuration, so they are
		// bound as one text array rather than written into the statement.
		names := make([]string, 0, len(classNames))
		for c := range classNames {
			names = append(names, c)
		}
		rows, err := dbpool.Query(ctx, domainKeysRegistryQuery, names)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				// scan the row
				var className string
				var domainKeysJson sql.NullString
				var objTypes []string
				if err = rows.Scan(&className, &objTypes, &domainKeysJson); err != nil {
					return cpipesStartup, fmt.Errorf("while querying domain_keys_json from domain_keys_registry: %s", err)
				}
				if len(domainKeysJson.String) == 0 {
					domainKeysJson.String = "\"jets:key\""
				}
				var v any
				err = json.Unmarshal([]byte(domainKeysJson.String), &v)
				if err != nil {
					return cpipesStartup, fmt.Errorf(
						"while unmarshaling domain_keys_json from domain_keys_registry for class %s: %v", className, err)
				}
				// mainObjectType here is the default object_type for the domain key json, it is needed when the
				// json contains only a string/array (column names) and not a struct with {object_type: column_names}
				mainObjectType := ""
				if len(objTypes) == 1 {
					mainObjectType = objTypes[0]
				}
				dkSpec, err := ParseDomainKeyInfo(mainObjectType, v)
				if err != nil {
					return cpipesStartup, fmt.Errorf("while parsing domain_keys_info2: %s", err)
				}
				cpipesStartup.DomainKeysSpecByClass[className] = dkSpec
			}
		} else {
			log.Printf("WARNING: Error while querying table domain_keys_registry: %v\n", err)
		}
	}
	// Set the DomainKeysSpec to the ChannelSpec
	for i := range cpipesStartup.CpConfig.Channels {
		chSpec := &cpipesStartup.CpConfig.Channels[i]
		if len(chSpec.DomainKeys) > 0 {
			// chSpec.DomainKeys must use a struct with {object_type: column_names}
			dkSpec, err := ParseDomainKeyInfo("", chSpec.DomainKeys)
			if err != nil {
				return cpipesStartup, fmt.Errorf("while parsing domain_keys_info2: %s", err)
			}
			chSpec.DomainKeysInfo = dkSpec
		} else {
			if len(chSpec.ClassName) > 0 {
				// log.Printf("*** Channel %s chSpec.ClassName %s\n", chSpec.Name, chSpec.ClassName)
				chSpec.DomainKeysInfo = cpipesStartup.DomainKeysSpecByClass[chSpec.ClassName]
			}
		}
	}

	// Parse the Domain Key Info from source_config and main input schema provider
	switch sourceType {
	case "file":
		// Main input file
		log.Printf("*** sourceType is 'file', icDomainKeys: %s\n", icDomainKeys.String)
		var dkInfo any
		switch {
		case len(mainInputSchemaProvider.DomainKeys) > 0:
			dkInfo = mainInputSchemaProvider.DomainKeys
		default:
			if len(icDomainKeys.String) == 0 {
				icDomainKeys.String = "\"jets:key\""
			}
			err = json.Unmarshal([]byte(icDomainKeys.String), &dkInfo)
			if err != nil {
				return cpipesStartup,
					fmt.Errorf("while unmarshaling domain_keys_json for the main input source (case source_type is file): %s", err)
			}
		}
		dkSpec, err := ParseDomainKeyInfo(objectType, dkInfo)
		if err != nil {
			return cpipesStartup, fmt.Errorf("while parsing domain_keys_info for the main input source (case source_type is file): %s", err)
		}
		cpipesStartup.MainInputDomainKeysSpec = dkSpec
	case "domain_table":
		// Main input file is a domain entity, ie, an entity mapped into a jetstore data model
		cpipesStartup.MainInputDomainClass = tableName
		cpipesStartup.MainInputDomainKeysSpec = cpipesStartup.DomainKeysSpecByClass[tableName]
		setDomainTableInputEnv(mainInputSchemaProvider, args.FileKey, cpipesStartup.InputSessionId)
	}

wrapUp:

	// The main_input schema provider should always have the key _main_input_.
	// Note: cpipesStartup.CpConfig.MainInputChannel() returns the sharding first input channel
	// regardless if we are currently in reducing step.
	// This is to ensure mainInputSchemaProvider is always in sync with the mainInputChannel at each step.
	mainInputSchemaProvider.Key = "_main_input_"
	inputChannelConfig := cpipesStartup.CpConfig.MainInputChannel()

	// Sync the inputChannelConfig and mainInputSchemaProvider
	// Priority: inputChannelConfig, mainInputSchemaProvider, and then source_config table (which served
	// as defaults to mainInputSchemaProvider)
	syncInputChannelWithSchemaProvider(inputChannelConfig, mainInputSchemaProvider)

	// Input channel for sharding step always have the _main_input_ schema provider
	inputChannelConfig.SchemaProvider = mainInputSchemaProvider.Key

	// Set the fixed_width column spec to the schema provider
	if len(icPosCsv.String) > 0 {
		mainInputSchemaProvider.FixedWidthColumnsCsv = icPosCsv.String
	}

	// Setup the cpipes env variable
	cpipesStartup.EnvSettings, err = prepareCpipesEnv(args, cpipesStartup)
	if err != nil {
		return cpipesStartup, fmt.Errorf("while preparing cpipes env: %s", err)
	}

	// The client's cumulative object types (source_config.is_cumulative), read here
	// once and replayed with the env by every later step: a stage channel naming one
	// in source_object_type reads only the latest delivery of its lookback
	// (cumulative_source.go).
	runClient, _ := cpipesStartup.EnvSettings["$CLIENT"].(string)
	err = loadCumulativeObjectTypes(ctx, dbpool, runClient, cpipesStartup.EnvSettings)
	if err != nil {
		return cpipesStartup, err
	}
	// The client's sessions a user deleted (session_deletion, reason 'user'), read
	// here and replayed the same way: every lookback read skips their folders.
	err = loadDeletedSessions(ctx, dbpool, runClient, cpipesStartup.EnvSettings)
	if err != nil {
		return cpipesStartup, err
	}

	// InputColumns - the main input file domain columns, order of priority
	// (resolveMainInputColumns, input_columns.go, which logs the source used):
	//	- fixed_width: the column positions (icPosCsv, or the schema provider's
	//	  columns), the whole layout; input_channel.input_columns is refused.
	//	- the main input channel's input_columns: the columns the pipeline
	//	  retains, by name, so that a column added to a client's files needs one
	//	  pipeline configuration change rather than every client's source_config.
	//	  parquet, parquet_select, csv and xlsx (csv, xlsx: from the columns below).
	//	- source_config.input_columns_json: by name for parquet (a subset of the
	//	  file's columns), by position for csv, headerless_csv and xlsx (the
	//	  file's first columns, whatever its header says).
	//	- the schema provider's columns.
	//	- otherwise, left empty: the sharding start reads them from the first
	//	  file's header (csv, xlsx), or the parquet read from its schema.
	// Each input_columns element accepts env vars, substituted with the run's env
	// (cpipesStartup.EnvSettings, prepared above) and checked after: no empty
	// name, none twice. Where the document puts input_columns, and its names as
	// written, are checked with the document (validateInputColumns). A name the
	// file lacks fails the parquet read as one of input_columns_json does.
	//*TODO Read a subset of the fixed_width columns
	err = cpipesStartup.resolveMainInputColumns(dbpool, mainInputSchemaProvider, icJson.String)
	if err != nil {
		return cpipesStartup, err
	}
	// The columns are made unique, and the partfile_key_component and input_row
	// columns appended, by the sharding start (actions_start_sharding_cp.go).

	// Last, once the main input schema provider is resolved, so that a refusal reaches
	// the starter's failure notification like any other start error.
	err = validateNoRulesOnCpipesSM(&cpipesStartup.CpConfig, cpipesStartup.ProcessName, row.stateMachine.String)
	if err == nil {
		err = validateJetrulesProcessNames(&cpipesStartup.CpConfig, cpipesStartup.ProcessName, cpipesStartup.EnvSettings, GetWorkspaceControl)
	}
	return cpipesStartup, err
}

// pipelineConfigStmt reads what the sharding start needs about a pipeline execution:
// its input registry entry, its process (process_config) and its source period,
// and whether its pipeline configuration exists (plc.key is NULL when it does
// not).
const pipelineConfigStmt = `
	SELECT	ir.client, ir.org, ir.object_type, ir.source_period_key, ir.schema_provider_json, 
		ir.table_name, ir.source_type,
		pe.pipeline_config_key, pe.process_name, pe.input_session_id, pe.user_email,
		pc.main_rules, pc.env_json, pc.state_machine_name,
		sp.month_period, sp.week_period, sp.day_period,
		sp.year, sp.month, sp.day,
		pe.session_id, plc.key
	FROM 
		jetsapi.pipeline_execution_status pe
		LEFT JOIN jetsapi.pipeline_config plc ON plc.key = pe.pipeline_config_key,
		jetsapi.input_registry ir,
		jetsapi.process_config pc,
		jetsapi.source_period sp
	WHERE pe.main_input_registry_key = ir.key
		AND pe.key = $1
		AND pc.process_name = pe.process_name
		AND sp.key = ir.source_period_key`

// pipelineConfigRow is pipelineConfigStmt's row. cpipesConfigFN is the cpipes config
// file name within the workspace (process_config.main_rules); tableName is the
// input_registry.table_name, needed when source_type = 'domain_table' since it is the
// class name; stateMachine is process_config.state_machine_name.
type pipelineConfigRow struct {
	client, org, objectType                    string
	sourcePeriodKey                            int
	schemaProviderJson, tableName, sourceType  string
	pipelineConfigKey                          int
	processName, inputSessionId, operatorEmail string
	cpipesConfigFN, envJson, stateMachine      sql.NullString
	monthPeriod, weekPeriod, dayPeriod         int
	year, month, day                           int
	sessionId                                  string
	// pipelineKey is the run's pipeline configuration's key, not valid when no
	// pipeline_config row has the key the run names.
	pipelineKey sql.NullInt64
}

// rowQuerier is the one method of *pgxpool.Pool queryPipelineConfig uses, so that a
// test can give it a row.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// pipelineMissing is the refusal of the run peKey, whose row r is, when its
// pipeline configuration does not exist.
func (r pipelineConfigRow) pipelineMissing(peKey int) error {
	if r.pipelineKey.Valid {
		return nil
	}
	return fmt.Errorf("error: run %d of session %s names pipeline configuration %d, which no longer exists "+
		"(the pipeline was deleted, or its client's configuration was loaded again with new keys): start the pipeline again",
		peKey, r.sessionId, r.pipelineConfigKey)
}

// queryPipelineConfig reads pipelineConfigStmt's row for the pipeline execution peKey.
func queryPipelineConfig(ctx context.Context, db rowQuerier, peKey int) (r pipelineConfigRow, err error) {
	err = db.QueryRow(ctx, pipelineConfigStmt, peKey).Scan(
		&r.client, &r.org, &r.objectType, &r.sourcePeriodKey, &r.schemaProviderJson, &r.tableName, &r.sourceType,
		&r.pipelineConfigKey, &r.processName, &r.inputSessionId, &r.operatorEmail,
		&r.cpipesConfigFN, &r.envJson, &r.stateMachine, &r.monthPeriod, &r.weekPeriod, &r.dayPeriod, &r.year, &r.month, &r.day,
		&r.sessionId, &r.pipelineKey)
	return r, err
}

func GetMaxConcurrency(nbrNodes, defaultMaxConcurrency int) int {
	if nbrNodes < 1 {
		return 1
	}
	if defaultMaxConcurrency == 0 {
		v := os.Getenv("TASK_MAX_CONCURRENCY")
		if v != "" {
			var err error
			defaultMaxConcurrency, err = strconv.Atoi(os.Getenv("TASK_MAX_CONCURRENCY"))
			if err != nil {
				defaultMaxConcurrency = 10
			}
		}
	}

	maxConcurrency := max(defaultMaxConcurrency, 1)
	return maxConcurrency
}

// domainKeysRegistryQuery reads the domain keys of the classes named by $1, a
// text array.
const domainKeysRegistryQuery = `SELECT entity_rdf_type, object_types, domain_keys_json
	FROM jetsapi.domain_keys_registry WHERE entity_rdf_type = ANY($1)`

// Function to prune the lookupConfig and return only the lookup used in the pipeConfig
// Returns an error if pipeConfig has reference to a lookup not in lookupConfig
func SelectActiveLookupTable(lookupConfig []*LookupSpec, pipeConfig []PipeSpec) ([]*LookupSpec, error) {
	// get a mapping of lookup table name to lookup table spec -- all lookup tables
	lookupMap := make(map[string]*LookupSpec)
	for _, config := range lookupConfig {
		if config != nil {
			lookupMap[config.Key] = config
		}
	}
	// Identify the used lookup tables in this step
	activeTables := make([]*LookupSpec, 0)
	for i := range pipeConfig {
		for j := range pipeConfig[i].Apply {
			transformationSpec := &pipeConfig[i].Apply[j]
			// Check for column transformation of type lookup
			for k := range transformationSpec.Columns {
				name := pipeConfig[i].Apply[j].Columns[k].LookupName
				if name != nil {
					spec := lookupMap[*name]
					if spec == nil {
						return nil,
							fmt.Errorf("error: (1) lookup table '%s' is not defined, please verify the column transformation", *name)
					}
					activeTables = append(activeTables, spec)
				}
			}
			// A site operator's declared lookups. Before the switch and outside
			// it on purpose: a site token is by construction none of the cases
			// below, and this pass runs in the starter where no operator
			// registry exists -- so the document is the only thing that can say
			// a site operator reads a table, and a table nothing says is read is
			// pruned away and never loaded.
			for _, key := range siteLookupKeys(transformationSpec) {
				spec := lookupMap[key]
				if spec == nil {
					return nil, fmt.Errorf(
						"error: lookup table '%s' declared in site_config.lookups of operator '%s' is not defined "+
							"in lookup_tables, please verify the configuration", key, transformationSpec.Type)
				}
				activeTables = append(activeTables, spec)
			}
			switch transformationSpec.Type {
			case "analyze":
				// Check for Analyze transformation using lookup tables
				if transformationSpec.AnalyzeConfig != nil {
					if transformationSpec.AnalyzeConfig.LookupTokens != nil {
						for k := range transformationSpec.AnalyzeConfig.LookupTokens {
							lookupTokenNode := &transformationSpec.AnalyzeConfig.LookupTokens[k]
							spec := lookupMap[lookupTokenNode.Name]
							if spec == nil {
								return nil,
									fmt.Errorf(
										"error: (2) lookup table '%s' is not defined, please verify the column transformation", lookupTokenNode.Name)
							}
							activeTables = append(activeTables, spec)
						}
					}
					for i := range transformationSpec.AnalyzeConfig.FunctionTokens {
						functionTokenNode := &transformationSpec.AnalyzeConfig.FunctionTokens[i]
						if functionTokenNode.ParseDateConfig != nil && functionTokenNode.ParseDateConfig.DateFormatLookup != nil {
							lookupName := functionTokenNode.ParseDateConfig.DateFormatLookup.LookupName
							spec := lookupMap[lookupName]
							if spec == nil {
								return nil,
									fmt.Errorf(
										"error: (3) lookup table '%s' is not defined, please verify the column transformation", lookupName)
							}
							activeTables = append(activeTables, spec)
						}
					}
				}
			case "anonymize":
				// Check for Anonymize transformation using lookup tables
				if transformationSpec.AnonymizeConfig != nil {
					name := transformationSpec.AnonymizeConfig.LookupName
					if len(name) > 0 {
						spec := lookupMap[name]
						if spec == nil {
							return nil,
								fmt.Errorf(
									"error: lookup table '%s' used by anonymize operator is not defined, please verify the configuration", name)
						}
						activeTables = append(activeTables, spec)
					}
					for _, lookupTable := range transformationSpec.AnonymizeConfig.DeidLookups {
						spec := lookupMap[lookupTable]
						if spec == nil {
							return nil,
								fmt.Errorf(
									"error: lookup table '%s' used by anonymize operator is not defined, please verify the configuration", lookupTable)
						}
						activeTables = append(activeTables, spec)
					}
				}
			case "shuffling":
				// Check for Shuffling transformation using lookup tables
				if transformationSpec.ShufflingConfig != nil && transformationSpec.ShufflingConfig.FilterColumns != nil {
					name := transformationSpec.ShufflingConfig.FilterColumns.LookupName
					if len(name) > 0 {
						spec := lookupMap[name]
						if spec == nil {
							return nil,
								fmt.Errorf(
									"error: lookup table '%s' used by shuffling operator is not defined, please verify the configuration", name)
						}
						activeTables = append(activeTables, spec)
					}
				}
			case "clustering":
				// Check for Clustering transformation using lookup tables
				if transformationSpec.ClusteringConfig != nil {
					name := transformationSpec.ClusteringConfig.TargetColumnsLookup.LookupName
					if len(name) > 0 {
						spec := lookupMap[name]
						if spec == nil {
							return nil,
								fmt.Errorf(
									"error: lookup table '%s' used by clustering operator is not defined, please verify the configuration", name)
						}
						activeTables = append(activeTables, spec)
					}
				}
			}
		}
	}
	return activeTables, nil
}

// Function to apply all conditional transformation spec in the pipeConfig
func ApplyAllConditionalTransformationSpec(pipeConfig []PipeSpec, env map[string]any) error {
	// Need to convert the conditional expression to evalExpression for evaluation
	builderContext := ExprBuilderContext(env)

	// Visit all transformation spec in the pipeConfig
	for i := range pipeConfig {
		pipeSpec := &pipeConfig[i]
		for j := range pipeSpec.Apply {
			transformationSpec := &pipeSpec.Apply[j]
			if transformationSpec.ConditionalConfig != nil {

				// build the evalExpression for each when condition
				for _, conditionalSpec := range transformationSpec.ConditionalConfig {
					evaluator, err := builderContext.BuildExprNodeEvaluator("conditional_config", nil, &conditionalSpec.When)
					if err != nil {
						return fmt.Errorf("error building evaluator for conditional transformation %d: %v", j, err)
					}

					// Evaluate the when condition
					v, err := evaluator.Eval(env)
					if err != nil {
						return fmt.Errorf("error evaluating when condition for transformation %d: %v", j, err)
					}
					if ToBool(v) {
						// Apply the Then spec
						if len(conditionalSpec.Then.Type) > 0 {
							// Replace the host transformationSpec altogether
							*transformationSpec = conditionalSpec.Then
						} else {
							// Override the fields in the host transformationSpec
							err := MergeTransformationSpec(transformationSpec, &conditionalSpec.Then)
							if err != nil {
								return fmt.Errorf("error merging conditional transformation %d: %v", j, err)
							}
						}
					}
				}
			}
		}
	}
	return nil
}

func MergeTransformationSpec(host, override *TransformationSpec) error {
	// Merge the fields from the override spec into the host spec
	if override == nil || host == nil {
		return nil
	}
	// Check if we replace the host spec altogether
	if len(override.Type) > 0 {
		*host = *override
		return nil
	}
	// Merge the non scalar fields
	if len(override.Columns) > 0 {
		host.Columns = override.Columns
	}
	if override.MapRecordConfig != nil {
		host.MapRecordConfig = override.MapRecordConfig
	}
	if override.AnalyzeConfig != nil {
		host.AnalyzeConfig = override.AnalyzeConfig
	}
	if len(override.HighFreqColumns) > 0 {
		host.HighFreqColumns = override.HighFreqColumns
	}
	if override.PartitionWriterConfig != nil {
		host.PartitionWriterConfig = override.PartitionWriterConfig
	}
	if override.AnonymizeConfig != nil {
		host.AnonymizeConfig = override.AnonymizeConfig
	}
	if override.DistinctConfig != nil {
		host.DistinctConfig = override.DistinctConfig
	}
	if override.ShufflingConfig != nil {
		host.ShufflingConfig = override.ShufflingConfig
	}
	if override.GroupByConfig != nil {
		host.GroupByConfig = override.GroupByConfig
	}
	if override.FilterConfig != nil {
		host.FilterConfig = override.FilterConfig
	}
	if override.SortConfig != nil {
		host.SortConfig = override.SortConfig
	}
	if override.JetrulesConfig != nil {
		host.JetrulesConfig = override.JetrulesConfig
	}
	if override.ClusteringConfig != nil {
		host.ClusteringConfig = override.ClusteringConfig
	}
	if override.OutputChannel.Name != "" {
		host.OutputChannel = override.OutputChannel
	}
	return nil
}

// Function to prune the output tables and return only the tables used in pipeConfig
// Returns an error if pipeConfig makes reference to a non-existent table
//
// A table is used when a channel of type sql names it by its output_table_key: an
// apply's output_channel, or one of the further channels an operator writes
// (outputChannelConfigs), the jetrules output_channels among them.
//
// An error channel names a table too. A synthesised default error channel is bound
// to the default process_errors table by its spec name (isDefaultErrorChannel), and
// without reading that here the table would be pruned away before the node ever saw
// it -- the same shape as an unreferenced output table never reaching the node,
// which is why this function exists.
//
// The result is deduplicated by table key. Every synthesised error channel of a step
// names the one default table, and one table spec means one WriteTableSource holding
// one pooled connection, so returning the entry once per channel would start one
// writer per operator on a channel only one of them drains. Deduplication is not
// scoped to the synthesised entries: two applies naming the same output_table_key
// would have raced two writers over one channel before, and there are 0 such pairs
// in the 45 configurations of the rule corpus.
func SelectActiveOutputTable(tableConfig []*TableSpec, pipeConfig []PipeSpec) ([]*TableSpec, error) {
	// get a mapping of table name to table spec
	tableMap := make(map[string]*TableSpec)
	for i := range tableConfig {
		if tableConfig[i] != nil {
			tableMap[tableConfig[i].Key] = tableConfig[i]
		}
	}
	// Identify the used tables
	activeTables := make([]*TableSpec, 0)
	seen := make(map[string]bool)
	addTable := func(key, usedIn string) error {
		if len(key) == 0 || seen[key] {
			return nil
		}
		spec := tableMap[key]
		if spec == nil {
			return fmt.Errorf("error: Output Table spec %s not found, is used in %s", key, usedIn)
		}
		seen[key] = true
		activeTables = append(activeTables, spec)
		return nil
	}
	// Three passes rather than one, so the tables an output_channel names keep the
	// positions and the order they had before the other channels were read here at
	// all. The order is the order the writers are started in and the order their
	// results reach Copy2DbResultCh; nothing observed depends on it, and a change
	// that reshuffles an author's writers would be a change nobody asked for.
	for i := range pipeConfig {
		for j := range pipeConfig[i].Apply {
			if err := addTable(pipeConfig[i].Apply[j].OutputChannel.OutputTableKey, "output_channel"); err != nil {
				return nil, err
			}
		}
	}
	// The channels an operator writes beyond its output_channel name tables too: a
	// jetrules step's jetrules_config.output_channels, which replace its
	// output_channel, and the further outputs of anonymize, clustering and a site
	// operator (outputChannelConfigs). Until December 2026 only the output_channel
	// was read, so a sql entry among those naming a table no output_channel named
	// had its table pruned here: the channel was registered on the node and
	// written, and nothing drained it. Only a channel of type sql is read: it is the
	// one validateOutputChConfig binds to its output_table_key, and a key left on a
	// channel of another type names nothing the node registers. A site operator's
	// declared sql channel is bound the same way since December 2026, at the start
	// (validateSiteOperator); before that, named other than its key, its table's
	// writer found no channel and the step failed (outputTableChannel).
	for i := range pipeConfig {
		for j := range pipeConfig[i].Apply {
			for _, outCh := range outputChannelConfigs(&pipeConfig[i].Apply[j]) {
				if outCh.Type != "sql" {
					continue
				}
				if err := addTable(outCh.OutputTableKey, "the output channel "+outCh.Name); err != nil {
					return nil, err
				}
			}
		}
	}
	for i := range pipeConfig {
		for j := range pipeConfig[i].Apply {
			if isDefaultErrorChannel(errorChannelConfig(&pipeConfig[i].Apply[j])) {
				if err := addTable(DefaultErrorTableKey, "a default error_channel"); err != nil {
					return nil, err
				}
			}
		}
	}
	return activeTables, nil
}

func GetOutputFileConfig(cpConfig *ComputePipesConfig, outputFileKey string) *OutputFileSpec {
	for i := range cpConfig.OutputFiles {
		if outputFileKey == cpConfig.OutputFiles[i].Key {
			return &cpConfig.OutputFiles[i]
		}
	}
	return nil
}

// Function to validate the PipeSpec output channel config
// Apply a default snappy compression if compression is not specified
// and channel Type 'stage'.
// Set the bucket to jetstore_bucket for input_channel of type stage.
// This function also syncs the input and ouput channels with the associated schema provider.
// An output channel setting both use_original_headers and put_headers_on_first_partition
// requires both flags on the stage channels leading to it (validateOriginalHeadersStagePath).
func (args *CpipesStartup) ValidatePipeSpecConfig(cpConfig *ComputePipesConfig, pipeConfig []PipeSpec) error {
	for i := range cpConfig.ConditionalPipesConfig {
		if len(cpConfig.ConditionalPipesConfig[i].PipesConfig) == 0 {
			return fmt.Errorf("configuration error: conditional_pipes_config step %d has an empty pipes_config", i)
		}
	}
	for i := range cpConfig.Channels {
		for _, encoding := range cpConfig.Channels[i].ColumnEncodings {
			if encoding == nil || len(encoding.Column) == 0 {
				return fmt.Errorf("configuration error: channel '%s' has a column_encodings entry with no column specified",
					cpConfig.Channels[i].Name)
			}
		}
	}
	if err := validateTextTemplates(cpConfig); err != nil {
		return err
	}
	if err := validateInputChannelsCarryNoWriterFields(cpConfig); err != nil {
		return err
	}
	if err := validateLatestSessionOnly(cpConfig); err != nil {
		return err
	}
	if err := firstError(validateNoGoEngine(cpConfig), validateOutputTableColumnTypes(cpConfig), validateDistinctOn(cpConfig), validateMergeChannelPlacement(cpConfig), validateMergeChannelFormats(cpConfig), validateInputColumns(cpConfig), validateSplitterInputs(cpConfig), validateCompressions(cpConfig), validateSourcePosition(cpConfig), validateSqliteLookups(cpConfig), validateFilterWhenLiterals(cpConfig), validateCaseColumnKinds(cpConfig), resolveMergeChannels(cpConfig, pipeConfig)); err != nil {
		return err
	}
	for i := range pipeConfig {
		pipeSpec := &pipeConfig[i]
		// log.Printf("VALIDATE PIPESPEC %s\n", pipeSpec.Type)
		if pipeSpec.InputChannel.Type == "" {
			pipeSpec.InputChannel.Type = "memory"
		}
		switch pipeSpec.InputChannel.Type {
		case "input":
			if i != 0 {
				return fmt.Errorf("configuration error: Only the first input_channel can be of type 'input'")
			}
		case "stage":
			if i != 0 {
				return fmt.Errorf("configuration error: Only the first input_channel can be of type 'stage'")
			}
			if len(pipeSpec.InputChannel.SchemaProvider) > 0 {
				sp := cpConfig.GetSchemaProviderSpec(pipeSpec.InputChannel.SchemaProvider)
				if sp == nil {
					return fmt.Errorf("configuration error: input_channel has reference to "+
						"schema_provider %s, but does not exists", pipeSpec.InputChannel.SchemaProvider)
				}
				syncInputChannelWithSchemaProvider(&pipeSpec.InputChannel, sp)
			}
			// Make sure we read from jetstore_bucket
			pipeSpec.InputChannel.Bucket = "jetstore_bucket"
			// Apply defaults
			if pipeSpec.InputChannel.Delimiter == 0 {
				pipeSpec.InputChannel.Delimiter = ','
			}
			if len(pipeSpec.InputChannel.Format) == 0 {
				pipeSpec.InputChannel.Format = "headerless_csv"
			}
			if len(pipeSpec.InputChannel.Compression) == 0 {
				pipeSpec.InputChannel.Compression = "snappy"
			}
		case "memory", "generator":
		default:
			return fmt.Errorf("configuration error: unknown input_channel.type: %s", pipeSpec.InputChannel.Type)
		}
		// An input channel must be authored with a name: every pipe reads from its
		// channel by name, resolved in the channel registry at DAG-build time - so an
		// unnamed one fails inside a running task, for what is a configuration error.
		// An absent input_channel decodes to the zero value, so this also catches a
		// pipe with no input_channel at all.
		if pipeSpec.InputChannel.Name == "" {
			return fmt.Errorf(
				"configuration error: input_channel.name is required (pipe %d of type '%s')",
				i, pipeSpec.Type)
		}
		// Check that we don't have two input channel reading from the same channel,
		// this creates record lost since they steal records from each other
		for k := range pipeConfig {
			if i != k && pipeSpec.InputChannel.Name == pipeConfig[k].InputChannel.Name {
				return fmt.Errorf("configuration error: two input_channel reading from "+
					"the same channel %s, this will create record loss", pipeSpec.InputChannel.Name)
			}
		}
		// PipeSpec Type specific validations (fan-out, merge_file, splitter, etc) defined in pipe_executor_*.go
		switch pipeSpec.Type {
		case "merge_files":
			// Merge files must always read from stage
			if pipeSpec.InputChannel.Type != "stage" {
				return fmt.Errorf("configuration error: merge_files must read from input_channel of type 'stage'")
			}
			pipeSpec.InputChannel.Bucket = "jetstore_bucket"

			if pipeSpec.OutputFile == nil || len(*pipeSpec.OutputFile) == 0 {
				return fmt.Errorf("configuration error: merge_files must have output_file set")
			}
			outputFileSpec := GetOutputFileConfig(cpConfig, *pipeSpec.OutputFile)
			if outputFileSpec == nil {
				return fmt.Errorf("configuration error: Output file config '%s' not found", *pipeSpec.OutputFile)
			}
			if outputFileSpec.OutputLocation() == "" {
				outputFileSpec.SetOutputLocation("jetstore_s3_output")
			}
			//TODO: Add cases for other pipeSpec.Type validations, see above
		}
		// Validate the transformation pipe config - defined in pipe_transformation_*.go
		for j := range pipeSpec.Apply {
			transformationConfig := &pipeSpec.Apply[j]
			outputChConfig := &transformationConfig.OutputChannel
			// log.Printf("*** VALIDATE PIPESPEC %s APPLY %s OUTPUT %s SP %s\n",
			// 	pipeSpec.Type, transformationConfig.Type, transformationConfig.OutputChannel.Name,
			// 	transformationConfig.OutputChannel.SchemaProvider)
			sp := cpConfig.GetSchemaProviderSpec(outputChConfig.SchemaProvider)

			if err := firstError(args.validateSiteOperator(cpConfig, transformationConfig), validateClaimSetSummaryOperator(cpConfig, pipeSpec, transformationConfig, &outputChConfig)); err != nil {
				return err
			}

			// validate transformation pipe config
			//TODO: Add other transformation pipe config validations for the other types, see above
			switch transformationConfig.Type {
			case "partition_writer":
				if transformationConfig.PartitionWriterConfig == nil {
					return fmt.Errorf(
						"configuration error: must provide 'partition_writer_config'" +
							" for transformation pipe of type 'partition_writer'")
				}
				config := transformationConfig.PartitionWriterConfig
				switch config.DeviceWriterType {
				case "csv_writer", "parquet_writer", "fixed_width_writer":
				default:
					if config.DeviceWriterType == "" && sp == nil {
						return fmt.Errorf(
							"configuration error: must provide 'device_writer_type' or 'output_channel.schema_provider'"+
								" for output channel %s of transformation pipe of type 'partition_writer'", outputChConfig.Name)
					}
					if config.DeviceWriterType == "" {
						var deviceWriterType string
						switch sp.Format {
						case "csv", "headerless_csv":
							deviceWriterType = "csv_writer"
						case "parquet", "parquet_select":
							deviceWriterType = "parquet_writer"
						case "fixed_width":
							deviceWriterType = "fixed_width_writer"
						default:
							err := fmt.Errorf("configuration error: unsupported output file format: %s (in NewPartitionWriterTransformationPipe)", sp.Format)
							log.Println(err)
							return err
						}
						config.DeviceWriterType = deviceWriterType
						outputChConfig.Format = sp.Format
					} else {
						return fmt.Errorf(
							"configuration error: unknown/invalid device_writer_type '%s' for partition_writer (valid type: csv_writer, parquet_writer, fixed_width_writer)",
							config.DeviceWriterType)
					}
				}
			case "anonymize":
				if transformationConfig.AnonymizeConfig == nil {
					return fmt.Errorf("configuration error: missing anonymize_config for anonymize operator")
				}
				keyOutputChannel := transformationConfig.AnonymizeConfig.KeysOutputChannel
				if keyOutputChannel != nil {
					err := args.validateOutputChConfig(keyOutputChannel, cpConfig.GetSchemaProviderSpec(keyOutputChannel.SchemaProvider))
					if err != nil {
						return err
					}
				}
			case "jetrules":
				jrConfig := transformationConfig.JetrulesConfig
				if jrConfig == nil {
					return fmt.Errorf("configuration error: missing jetrules_config for jetrules operator")
				}
				if jrConfig.PoolSize < 1 {
					log.Println("WARNING: jetrules pool worker size is unset, setting to 1")
					jrConfig.PoolSize = 1
				}
				outputChConfig = nil // output_channel is replaced by jetrules_config.output_channels
				// Validate the output channels in jetrules config
				if len(jrConfig.OutputChannels) == 0 {
					return fmt.Errorf("configuration error: jetrules operator must have at least one output channel defined in output_channels")
				}
				for k := range jrConfig.OutputChannels {
					outCh := &jrConfig.OutputChannels[k]
					if err := validateJetrulesOutputChannelName(k, outCh); err != nil {
						return err
					}
					err := args.validateOutputChConfig(outCh, cpConfig.GetSchemaProviderSpec(outCh.SchemaProvider))
					if err != nil {
						return err
					}
					// Get the associated ChannelSpec
					chSpec := cpConfig.GetChannelSpec(outCh.SpecName)
					if chSpec == nil {
						return fmt.Errorf("configuration error: jetrules operator output channel %s has no associated channel spec (missing channel_spec_name)", outCh.Name)
					}
					// Validate the special encodings in the channel spec
					for _, encoding := range chSpec.ColumnEncodings {
						if len(encoding.Column) == 0 {
							return fmt.Errorf("configuration error: jetrules operator output channel %s has a special_encoding with no column specified", outCh.Name)
						}
						switch encoding.EntityEncoding {
						case "json", "toon", "briefing_prose":
						default:
							return fmt.Errorf("configuration error: jetrules operator output channel %s has a special_encoding with unknown entity_encoding type '%s' (valid types: json, toon, briefing_prose)", outCh.Name, encoding.EntityEncoding)
						}
					}
				}
			case "ollama":
				if transformationConfig.OllamaConfig == nil {
					return fmt.Errorf("configuration error: missing ollama_config for ollama operator")
				}
				if transformationConfig.OllamaConfig.PoolSize < 1 {
					transformationConfig.OllamaConfig.PoolSize = 1
				}
			case "embed":
				if transformationConfig.EmbedConfig == nil {
					return fmt.Errorf("configuration error: missing embed_config for embed operator")
				}
				if transformationConfig.EmbedConfig.PoolSize < 1 {
					transformationConfig.EmbedConfig.PoolSize = 1
				}
			case "vllm":
				if transformationConfig.VllmConfig == nil {
					return fmt.Errorf("configuration error: missing vllm_config for vllm operator")
				}
				if transformationConfig.VllmConfig.PoolSize < 1 {
					transformationConfig.VllmConfig.PoolSize = 1
				}
			case RenderOperatorType:
				// The render operator's build-time failures are the operator's
				// own (see NewRenderTransformationPipe): the template name, the
				// template's own twelve compile failures, the two column names
				// and the input encoding are all resolved there, against the
				// channels, which this validation does not have. What is owed
				// here is the part that is answerable without them -- that the
				// config element is present at all, and that the three fields a
				// step cannot do without were written. Catching those here means
				// an author gets them from the startup rather than from a worker
				// node.
				renderConfig := transformationConfig.RenderConfig
				if renderConfig == nil {
					return fmt.Errorf("configuration error: missing render_config for render operator")
				}
				if len(renderConfig.TemplateName) == 0 {
					return fmt.Errorf(
						"configuration error: render_config must specify a template_name, naming one of the text_templates")
				}
				if len(renderConfig.InputColumn) == 0 || len(renderConfig.OutputColumn) == 0 {
					return fmt.Errorf(
						"configuration error: render_config must specify input_column and output_column")
				}
			case "clustering":
				if transformationConfig.ClusteringConfig == nil ||
					transformationConfig.ClusteringConfig.CorrelationOutputChannel == nil {
					return fmt.Errorf(
						"configuration error: missing clustering_config or correlation_output_channel for clustering operator")
				}
				outCh := transformationConfig.ClusteringConfig.CorrelationOutputChannel
				err := args.validateOutputChConfig(outCh, cpConfig.GetSchemaProviderSpec(outCh.SchemaProvider))
				if err != nil {
					return err
				}
			case "sort":
				// A sort with no key silently emits the records in arrival order: the
				// builder resolves domain_key (via the domain key spec) or sort_by into
				// the sortBy positions and used to accept both empty.
				if transformationConfig.SortConfig == nil {
					return fmt.Errorf("configuration error: missing sort_config for sort operator")
				}
				if len(transformationConfig.SortConfig.DomainKey) == 0 &&
					len(transformationConfig.SortConfig.SortByColumn) == 0 {
					return fmt.Errorf(
						"configuration error: sort_config must set domain_key or sort_by, otherwise the sort has no key")
				}
			}
			// Validate the error channel of the operators that report row level errors,
			// see errorChannelConfig.
			if errorChannel := errorChannelConfig(transformationConfig); errorChannel != nil {
				err := args.validateOutputChConfig(errorChannel,
					cpConfig.GetSchemaProviderSpec(errorChannel.SchemaProvider))
				if err != nil {
					return err
				}
			}
			err := args.validateOutputChConfig(outputChConfig, sp)
			if err != nil {
				return err
			}
			// An output channel with both use_original_headers and
			// put_headers_on_first_partition needs the stage channels leading to
			// it to carry both flags too — see validateOriginalHeadersStagePath.
			err = validateOriginalHeadersStagePath(cpConfig, pipeConfig, transformationConfig)
			if err != nil {
				return err
			}
		}
	}
	return validateErrorChannelSpecs(cpConfig, pipeConfig)
}

// errorChannelConfig returns the error channel of a transformation, nil when it has none.
// These are the operators that report row level errors, typically to the process_errors
// table.
//
// **A site-supplied operator is answered from site_config rather than from the
// type**, and that is the one arm here that is not keyed on the token. It has to
// be: the three callers that make an error channel exist -- the channel registry
// construction, SynthesizeDefaultErrorChannels and
// warnMissingErrorChannelDiscriminators -- run in processes with no operator
// registry, so which site tokens exist is not knowable to them and only the
// document can say.
//
// It also makes this function and reportsRowLevelFailures deliberately
// asymmetric for the first time, which the tests assert rather than tolerate: a
// site operator carrying an error channel gets one here and gets `false` there,
// so it keeps the channel it authored and is never given a synthesised one.
func errorChannelConfig(transformationConfig *TransformationSpec) *OutputChannelConfig {
	if transformationConfig.SiteConfig != nil && !reservedOperatorTypes[transformationConfig.Type] {
		// A site operator reports row-level failures iff it configured a channel
		// to report them on; nil here is the author's choice rather than an
		// omission JetStore should fill in.
		//
		// The built-in guard is not defensive padding. A `site_config` on a
		// built-in token is a configuration error -- validateSiteOperatorSpec
		// refuses it -- and without the guard this function would answer for an
		// operator the dispatch is never going to build, which is the quietest
		// possible way to send an error row to the wrong channel.
		return transformationConfig.SiteConfig.ErrorChannel
	}
	switch transformationConfig.Type {
	case "map_record":
		if transformationConfig.MapRecordConfig != nil {
			return transformationConfig.MapRecordConfig.ErrorChannel
		}
	case "jetrules":
		if transformationConfig.JetrulesConfig != nil {
			return transformationConfig.JetrulesConfig.ErrorChannel
		}
	case "ollama":
		if transformationConfig.OllamaConfig != nil {
			return transformationConfig.OllamaConfig.ErrorChannel
		}
	case "embed":
		if transformationConfig.EmbedConfig != nil {
			return transformationConfig.EmbedConfig.ErrorChannel
		}
	case "vllm":
		if transformationConfig.VllmConfig != nil {
			return transformationConfig.VllmConfig.ErrorChannel
		}
	case RenderOperatorType:
		if transformationConfig.RenderConfig != nil {
			return transformationConfig.RenderConfig.ErrorChannel
		}
	}
	return nil
}

// siteOutputChannelConfigs returns the channels a *site* operator's step
// declared in `site_config.output_channels`, beyond the step's own
// `output_channel`. Nil when there is no site_config, no list, or the token is
// one the dispatch handles itself.
//
// It is errorChannelConfig's shape one field over and exists for the same
// reason that one does: the passes that make a channel exist -- the channel
// registry construction and the executors' close pass -- run in processes where
// no operator registry is present, so which site tokens exist is not knowable
// to them and only the document can say.
//
// **The built-in guard is not defensive padding**, and the argument is
// errorChannelConfig's verbatim: a `site_config` on a built-in token is a
// configuration error that validateSiteOperatorSpec refuses, and without the
// guard this function would answer for an operator the dispatch is never going
// to build -- registering channels for a step that will not write them.
func siteOutputChannelConfigs(transformationConfig *TransformationSpec) []*OutputChannelConfig {
	if transformationConfig.SiteConfig == nil || reservedOperatorTypes[transformationConfig.Type] {
		return nil
	}
	channels := transformationConfig.SiteConfig.OutputChannels
	if len(channels) == 0 {
		return nil
	}
	configs := make([]*OutputChannelConfig, 0, len(channels))
	for i := range channels {
		configs = append(configs, &channels[i])
	}
	return configs
}

// siteLookupKeys returns the `lookup_tables` keys a *site* operator's step
// declared in `site_config.lookups`. Nil when there is no site_config, no list,
// or the token is one the dispatch handles itself.
//
// siteOutputChannelConfigs' shape one field over, with the same built-in guard
// for the same reason: a `site_config` on a built-in token is a configuration
// error validateSiteOperatorSpec refuses, and answering for it here would keep a
// lookup table loaded for a step the dispatch is never going to build.
func siteLookupKeys(transformationConfig *TransformationSpec) []string {
	if transformationConfig.SiteConfig == nil || reservedOperatorTypes[transformationConfig.Type] {
		return nil
	}
	if len(transformationConfig.SiteConfig.Lookups) == 0 {
		return nil
	}
	return transformationConfig.SiteConfig.Lookups
}

// outputChannelConfigs returns the channels a transformation writes its results
// to, excluding its error channel.
func outputChannelConfigs(transformationConfig *TransformationSpec) []*OutputChannelConfig {
	configs := make([]*OutputChannelConfig, 0, 2)
	configs = append(configs, &transformationConfig.OutputChannel)
	// A site operator's declared channels. Outside the switch on purpose: a site
	// token is by construction none of the cases below, so a case for it would
	// be a case no document can reach.
	configs = append(configs, siteOutputChannelConfigs(transformationConfig)...)
	switch transformationConfig.Type {
	case "jetrules":
		if transformationConfig.JetrulesConfig != nil {
			for i := range transformationConfig.JetrulesConfig.OutputChannels {
				configs = append(configs, &transformationConfig.JetrulesConfig.OutputChannels[i])
			}
		}
	case "anonymize":
		if transformationConfig.AnonymizeConfig != nil && transformationConfig.AnonymizeConfig.KeysOutputChannel != nil {
			configs = append(configs, transformationConfig.AnonymizeConfig.KeysOutputChannel)
		}
	case "clustering":
		if transformationConfig.ClusteringConfig != nil && transformationConfig.ClusteringConfig.CorrelationOutputChannel != nil {
			configs = append(configs, transformationConfig.ClusteringConfig.CorrelationOutputChannel)
		}
	}
	return configs
}

// outputChannelNames returns the names of the channels a transformation writes its
// results to, excluding its error channel.
func outputChannelNames(transformationConfig *TransformationSpec) []string {
	names := make([]string, 0, 2)
	for _, outputCh := range outputChannelConfigs(transformationConfig) {
		if len(outputCh.Name) > 0 {
			names = append(names, outputCh.Name)
		}
	}
	return names
}

// allComputePipesSteps returns every step's pipes as authored in the document:
// pipes_config (the runtime shape), then reducing_pipes_config, then the
// conditional steps. Used to look across step boundaries at validation time.
func allComputePipesSteps(cpConfig *ComputePipesConfig) [][]PipeSpec {
	steps := make([][]PipeSpec, 0, len(cpConfig.ReducingPipesConfig)+len(cpConfig.ConditionalPipesConfig)+1)
	if len(cpConfig.PipesConfig) > 0 {
		steps = append(steps, cpConfig.PipesConfig)
	}
	steps = append(steps, cpConfig.ReducingPipesConfig...)
	for i := range cpConfig.ConditionalPipesConfig {
		steps = append(steps, cpConfig.ConditionalPipesConfig[i].PipesConfig)
	}
	return steps
}

// stageReadStepIds returns the step ids a step's pipes read from stage.
func stageReadStepIds(step []PipeSpec) []string {
	ids := make([]string, 0, 1)
	for i := range step {
		inputChannel := &step[i].InputChannel
		if inputChannel.Type == "stage" && len(inputChannel.ReadStepId) > 0 {
			ids = append(ids, inputChannel.ReadStepId)
		}
	}
	return ids
}

// validateOriginalHeadersStagePath enforces the header contract of an output
// channel carrying both use_original_headers and put_headers_on_first_partition:
// such a channel gets the header line of the final merged file from the part
// files themselves — the merge concatenates them (s3 multipart copy) without
// rewriting them, so the header line must already sit, once and with the
// original headers, in the first part file written upstream. Every stage
// channel on the path leading to this output channel (followed backward through
// read_step_id/write_step_id across the document's steps) must therefore carry
// both flags as well; a stage channel missing either one leaves the final file
// with uniquefied headers, no header line at all, or a header line per part.
//
// Config-level limits, accepted deliberately: step ids are compared as authored
// (env vars unsubstituted), the other steps are seen as their base specs (a
// conditional_config override of another step is not evaluated here), and a
// stage read by file_key (historical data) has no writer in this document.
func validateOriginalHeadersStagePath(cpConfig *ComputePipesConfig, pipeConfig []PipeSpec,
	transformationConfig *TransformationSpec) error {
	for _, outputCh := range outputChannelConfigs(transformationConfig) {
		if outputCh.Type != "output" || !outputCh.UseOriginalHeaders || !outputCh.PutHeadersOnFirstPartition {
			continue
		}
		allSteps := allComputePipesSteps(cpConfig)
		visited := make(map[string]bool)
		pending := stageReadStepIds(pipeConfig)
		for len(pending) > 0 {
			readStepId := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			if visited[readStepId] {
				continue
			}
			visited[readStepId] = true
			for _, step := range allSteps {
				stepWritesToIt := false
				for i := range step {
					for j := range step[i].Apply {
						for _, stageCh := range outputChannelConfigs(&step[i].Apply[j]) {
							if stageCh.Type != "stage" || stageCh.WriteStepId != readStepId {
								continue
							}
							if !stageCh.UseOriginalHeaders || !stageCh.PutHeadersOnFirstPartition {
								return fmt.Errorf(
									"configuration error: output_channel '%s' has both use_original_headers and "+
										"put_headers_on_first_partition set, but the stage output_channel '%s' "+
										"(write_step_id '%s') leading to it does not; the final output file is a "+
										"concatenation of the stage part files, so every stage channel leading to "+
										"this output channel must also set both flags",
									outputCh.Name, stageCh.Name, stageCh.WriteStepId)
							}
							stepWritesToIt = true
						}
					}
				}
				if stepWritesToIt {
					pending = append(pending, stageReadStepIds(step)...)
				}
			}
		}
	}
	return nil
}

// inputChannelWriterFields names the FileConfig settings that govern how a file is
// written. They belong on output channels and schema providers; on an input channel no
// reader consults them.
func inputChannelWriterFields(ic *InputChannelConfig) []string {
	fields := make([]string, 0)
	if ic.NbrRowsInRecord != 0 {
		fields = append(fields, "nbr_rows_in_record")
	}
	if ic.PutHeadersOnFirstPartition {
		fields = append(fields, "put_headers_on_first_partition")
	}
	if ic.QuoteAllRecords {
		fields = append(fields, "quote_all_records")
	}
	if ic.WriteDateLayout != "" {
		fields = append(fields, "write_date_layout")
	}
	return fields
}

// validateInputChannelsCarryNoWriterFields refuses an input channel, or one of its
// merge_channels, that sets a writer setting: nbr_rows_in_record,
// put_headers_on_first_partition, quote_all_records or write_date_layout.
//
// No reader consults them on an input channel, so authoring one there is a setting that
// does nothing, and it used to leak through syncInputChannelWithSchemaProvider onto the
// shared schema provider and from there onto output channels. The sync no longer carries
// them onto input channels; this keeps an authored one from reintroducing the leak.
//
// Every step of the document is checked, not only the one starting, so a document
// carrying one fails when its first step starts rather than part way through a run.
func validateInputChannelsCarryNoWriterFields(cpConfig *ComputePipesConfig) error {
	for stepId, step := range allComputePipesSteps(cpConfig) {
		for i := range step {
			channels := []*InputChannelConfig{&step[i].InputChannel}
			for j := range step[i].InputChannel.MergeChannels {
				channels = append(channels, &step[i].InputChannel.MergeChannels[j])
			}
			for _, ic := range channels {
				if fields := inputChannelWriterFields(ic); len(fields) > 0 {
					return fmt.Errorf(
						"configuration error: input_channel '%s' (step %d, pipe %d) sets %s, which "+
							"govern how a file is written and belong on an output channel or a "+
							"schema_provider; no reader consults them on an input channel",
						ic.Name, stepId, i, strings.Join(fields, ", "))
				}
			}
		}
	}
	return nil
}

// validateLatestSessionOnly refuses latest_session_only on an input channel that
// does not read the stage through file_key: no other read lists session folders,
// so the field would be silently ignored (latest_session.go).
func validateLatestSessionOnly(cpConfig *ComputePipesConfig) error {
	for stepId, step := range allComputePipesSteps(cpConfig) {
		for i := range step {
			channels := []*InputChannelConfig{&step[i].InputChannel}
			for j := range step[i].InputChannel.MergeChannels {
				channels = append(channels, &step[i].InputChannel.MergeChannels[j])
			}
			for _, ic := range channels {
				if ic.LatestSessionOnly && (ic.Type != "stage" || len(ic.FileKey) == 0) {
					return fmt.Errorf(
						"configuration error: input_channel '%s' (step %d, pipe %d) sets latest_session_only, which "+
							"applies only to a channel of type 'stage' that reads a file_key", ic.Name, stepId, i)
				}
			}
		}
	}
	return nil
}

// transformationSite is where a transformation is in a compute pipes document.
// section is pipes_config, reducing_pipes_config or conditional_pipes_config, and
// step its index there (0 for pipes_config); override is the index of the
// conditional_config entry whose then it is, or -1 for the transformation itself.
type transformationSite struct {
	section  string
	step     int
	override int
	// where is the site as the document names it, for a message.
	where string
}

// forEachTransformation calls visit with every transformation of the document, in
// every step and every conditional_config override, and its site. It stops at
// visit's first error.
//
// Nothing here evaluates a when, of a step or of a conditional_config entry: the
// run evaluates them against an env the start does not have yet (the sharding
// results, total_file_size_gb and nbr_partitions among them, and each selected
// step's addl_env), and an expression reading a variable that is not there does not
// fail, it reads nil or its own text. So a check on this walk sees every
// transformation that may run, each override included, and decides for itself
// what an undecided when means.
func forEachTransformation(cpConfig *ComputePipesConfig, visit func(site transformationSite, spec *TransformationSpec) error) error {
	type namedStep struct {
		section, name string
		step          int
		pipes         []PipeSpec
	}
	steps := []namedStep{{"pipes_config", "pipes_config", 0, cpConfig.PipesConfig}}
	for i := range cpConfig.ReducingPipesConfig {
		steps = append(steps, namedStep{"reducing_pipes_config", fmt.Sprintf("reducing_pipes_config[%d]", i),
			i, cpConfig.ReducingPipesConfig[i]})
	}
	for i := range cpConfig.ConditionalPipesConfig {
		c := &cpConfig.ConditionalPipesConfig[i]
		steps = append(steps, namedStep{"conditional_pipes_config",
			fmt.Sprintf("conditional_pipes_config[%d] (step_name %q)", i, c.StepName), i, c.PipesConfig})
	}
	for _, step := range steps {
		for i := range step.pipes {
			for j := range step.pipes[i].Apply {
				where := fmt.Sprintf("%s, pipe %d, apply %d", step.name, i, j)
				site := transformationSite{section: step.section, step: step.step, override: -1, where: where}
				if err := visit(site, &step.pipes[i].Apply[j]); err != nil {
					return err
				}
				for k, conditional := range step.pipes[i].Apply[j].ConditionalConfig {
					if conditional == nil {
						continue
					}
					site.override, site.where = k, fmt.Sprintf("%s, conditional_config[%d]", where, k)
					if err := visit(site, &conditional.Then); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// processNamed is ` (process "name")` for a message, or nothing when name is empty.
func processNamed(name string) string {
	if name == "" {
		return ""
	}
	return fmt.Sprintf(" (process %q)", name)
}

// validateNoGoEngine refuses a jetrules_config setting use_jet_rules_go: true, in any
// step of the document and in any conditional_config override, so that the pipeline
// fails when its first step starts. The Go engine is retired (GoEngineRetired); running
// C++ where Go was asked for would be a silent substitution. use_jet_rules_go: false
// asks for nothing and is accepted. A conditional_config override is refused whatever
// its when, which cannot be decided at start (forEachTransformation).
func validateNoGoEngine(cpConfig *ComputePipesConfig) error {
	return forEachTransformation(cpConfig, func(site transformationSite, spec *TransformationSpec) error {
		if spec.JetrulesConfig != nil && spec.JetrulesConfig.UseJetRulesGo {
			return fmt.Errorf(
				"configuration error: %s%s sets jetrules_config.use_jet_rules_go: %s; remove it or set it to false",
				site.where, processNamed(spec.JetrulesConfig.ProcessName), GoEngineRetired)
		}
		return nil
	})
}

// validateNoRulesOnCpipesSM refuses a jetrules step that would run on cp_node, the
// node of the cpipesSM state machine, which has no rule engine since the Go engine's
// retirement: such a step passes every other check and fails on every node part way
// through the run. stateMachine is process_config.state_machine_name; the node
// refuses the step too (NoRuleEngineOnNode), for anything this does not catch.
//
// Only a step certain to run on cp_node is refused (runsOnNodeLambda): a step the
// ECS task or the Python node may run is accepted, the ECS task's container running
// the C++ engine. A conditional_config override that makes a transformation jetrules
// counts, whatever its when, which cannot be decided at start.
func validateNoRulesOnCpipesSM(cpConfig *ComputePipesConfig, processName, stateMachine string) error {
	if stateMachine != "cpipesSM" {
		return nil
	}
	return forEachTransformation(cpConfig, func(site transformationSite, spec *TransformationSpec) error {
		if spec.Type != "jetrules" || !runsOnNodeLambda(cpConfig, site) {
			return nil
		}
		return fmt.Errorf(
			"configuration error: process %q runs on state machine cpipesSM, and %s is a jetrules step that runs on its "+
				"node, cp_node, which has no rule engine; rules run on the C++ engine in cpipesNativeSM: set the process's "+
				"state_machine_name to cpipesNativeSM, or run the step in the ECS task (use_ecs_tasks)",
			processName, site.where)
	})
}

// runsOnNodeLambda reports whether the step of site certainly runs on the state
// machine's node Lambda, as the dispatcher decides it. The sharding step runs on the
// node Lambda whatever it sets; a reducing step runs in the ECS task when
// EvalUseEcsTask says so, on the Python node when EvalUsePythonNode does, and on the
// node Lambda otherwise. Both read conditional_pipes_config at the step's index.
//
// A step is uncertain, and so not reported, when:
//   - it is the authored pipes_config, which GetComputePipes never selects;
//   - it is a conditional step with a when, which may skip it;
//   - its ECS or Python choice is an expression (use_ecs_tasks_when,
//     use_python_node_when), which reads the run's env;
//   - it chooses the ECS task or the Python node: it runs there as a reducing step,
//     and on the node Lambda only if earlier steps' whens make it the sharding step.
func runsOnNodeLambda(cpConfig *ComputePipesConfig, site transformationSite) bool {
	conditional := cpConfig.ConditionalPipesConfig
	// offNode is whether the step at index i chooses the ECS task or the Python node,
	// and decided whether that choice is known at start.
	offNode := func(i int) (off, decided bool) {
		if i >= len(conditional) {
			return false, true
		}
		c := &conditional[i]
		if c.UseEcsTasksWhen != nil || c.UsePythonNodeWhen != nil {
			return false, false
		}
		return c.UseEcsTasks || c.UsePythonNode, true
	}
	switch site.section {
	case "reducing_pipes_config":
		// GetComputePipes selects reducing_pipes_config[i] for step i, unconditionally;
		// step 0 is the sharding step.
		if site.step == 0 {
			return true
		}
		off, decided := offNode(site.step)
		return decided && !off
	case "conditional_pipes_config":
		if len(cpConfig.ReducingPipesConfig) > site.step || conditional[site.step].When != nil {
			// Shadowed by a reducing step of the same index, or may be skipped.
			return false
		}
		if site.step == 0 {
			return true // the sharding step
		}
		off, decided := offNode(site.step)
		switch {
		case !decided:
			return false
		case !off:
			return true // the node Lambda, as the sharding step or as a reducing step
		default:
			return false // the ECS task or the Python node, unless it is the sharding step
		}
	}
	return false
}

// validateErrorChannels checks that an error channel has a single writer:
//   - no two operators of the step may declare the same error channel;
//   - an error channel may not also be the output channel of an operator.
//
// The operator owning an error channel closes it when it is done, so a second writer
// would either panic writing to a closed channel or lose its rows to a channel that was
// closed early. Note that sharing a *regular* output channel between operators is fine
// and is used in practice (see the qc_* pipelines writing to a common writer channel):
// those channels are closed by the pipe executor once every operator is done.
func validateErrorChannels(pipeConfig []PipeSpec) error {
	// First collect the output channels of the step, then check the error channels
	// against them, so the error reported does not depend on the visit order.
	outputChannels := make(map[string]string)
	for i := range pipeConfig {
		for j := range pipeConfig[i].Apply {
			transformationConfig := &pipeConfig[i].Apply[j]
			for _, name := range outputChannelNames(transformationConfig) {
				outputChannels[name] = transformationConfig.Type
			}
		}
	}
	errorChannels := make(map[string]string)
	for i := range pipeConfig {
		for j := range pipeConfig[i].Apply {
			transformationConfig := &pipeConfig[i].Apply[j]
			errorChannel := errorChannelConfig(transformationConfig)
			if errorChannel == nil || len(errorChannel.Name) == 0 {
				continue
			}
			if owner, ok := errorChannels[errorChannel.Name]; ok {
				return fmt.Errorf(
					"configuration error: operators '%s' and '%s' both use '%s' as error channel, "+
						"each operator must have its own error channel since it closes it when it is done",
					owner, transformationConfig.Type, errorChannel.Name)
			}
			if owner, ok := outputChannels[errorChannel.Name]; ok {
				return fmt.Errorf(
					"configuration error: channel '%s' is the error channel of operator '%s' and the output "+
						"channel of operator '%s', an error channel cannot be shared since it is closed by the "+
						"operator that reports to it",
					errorChannel.Name, transformationConfig.Type, owner)
			}
			errorChannels[errorChannel.Name] = transformationConfig.Type
		}
	}
	return nil
}

// Sync the following properties from FileConfig betwwen args inputChannel and schemaProvider:
//   - BlankFieldMarkers
//   - Compression
//   - Delimiter
//   - DetectEncoding
//   - DiscardFileHeaders
//   - DomainClass
//   - DomainKeys
//   - DropExcedentHeaders
//   - DetectCrAsEol
//   - Encoding
//   - EnforceRowMaxLength
//   - EnforceRowMinLength
//   - Format
//   - IsPartFiles
//   - NoQuotes
//   - ParquetSchema
//   - ReadBatchSize
//   - ReadDateLayout
//   - ReorderColumnsOnRead
//   - TrimColumns
//   - UseLazyQuotes
//   - UseLazyQuotesSpecial
//   - VariableFieldsPerRecord
//
// Priority: inputChannelConfig, mainInputSchemaProvider, and then source_config table (which served
// as defaults to mainInputSchemaProvider)
//
// The writer settings of FileConfig -- NbrRowsInRecord, PutHeadersOnFirstPartition,
// QuoteAllRecords and WriteDateLayout -- are deliberately NOT synced here. They govern how a
// file is written, no reader consults them on an input channel, and syncOutputChannelWithSchemaProvider
// carries them to the output channels that use them. Copying them onto an input channel put them in
// the runtime document a starter hands a worker, where the Python cp_node's contract refuses them on
// a stage input channel: the first Python merge_files step failed on exactly that. An input channel
// that authors one is refused by validateInputChannelsCarryNoWriterFields.
func syncInputChannelWithSchemaProvider(ic *InputChannelConfig, sp *SchemaProviderSpec) {
	if ic.BlankFieldMarkers == nil {
		ic.BlankFieldMarkers = sp.BlankFieldMarkers
	} else {
		sp.BlankFieldMarkers = ic.BlankFieldMarkers
	}

	if ic.Compression == "" {
		ic.Compression = sp.Compression
	} else {
		sp.Compression = ic.Compression
	}

	if ic.Delimiter == 0 {
		ic.Delimiter = sp.Delimiter
	} else {
		sp.Delimiter = ic.Delimiter
	}

	if !ic.DetectEncoding {
		ic.DetectEncoding = sp.DetectEncoding
	} else {
		sp.DetectEncoding = ic.DetectEncoding
	}

	if !ic.DiscardFileHeaders {
		ic.DiscardFileHeaders = sp.DiscardFileHeaders
	} else {
		sp.DiscardFileHeaders = ic.DiscardFileHeaders
	}

	if !ic.DropExcedentHeaders {
		ic.DropExcedentHeaders = sp.DropExcedentHeaders
	} else {
		sp.DropExcedentHeaders = ic.DropExcedentHeaders
	}

	if !ic.DetectCrAsEol {
		ic.DetectCrAsEol = sp.DetectCrAsEol
	} else {
		sp.DetectCrAsEol = ic.DetectCrAsEol
	}

	if ic.DomainClass == "" {
		ic.DomainClass = sp.DomainClass
	} else {
		sp.DomainClass = ic.DomainClass
	}

	if ic.DomainKeys == nil {
		ic.DomainKeys = sp.DomainKeys
	} else {
		sp.DomainKeys = ic.DomainKeys
	}

	if ic.Encoding == "" {
		ic.Encoding = sp.Encoding
	} else {
		sp.Encoding = ic.Encoding
	}

	if !ic.EnforceRowMaxLength {
		ic.EnforceRowMaxLength = sp.EnforceRowMaxLength
	} else {
		sp.EnforceRowMaxLength = ic.EnforceRowMaxLength
	}

	if !ic.EnforceRowMinLength {
		ic.EnforceRowMinLength = sp.EnforceRowMinLength
	} else {
		sp.EnforceRowMinLength = ic.EnforceRowMinLength
	}

	if ic.Format == "" {
		ic.Format = sp.Format
	} else {
		sp.Format = ic.Format
	}

	if !ic.IsPartFiles {
		ic.IsPartFiles = sp.IsPartFiles
	} else {
		sp.IsPartFiles = ic.IsPartFiles
	}

	if ic.MultiColumnsInput {
		sp.MultiColumnsInput = true
	} else {
		ic.MultiColumnsInput = sp.MultiColumnsInput
	}

	if !ic.NoQuotes {
		ic.NoQuotes = sp.NoQuotes
	} else {
		sp.NoQuotes = ic.NoQuotes
	}

	if ic.ParquetSchema == nil {
		ic.ParquetSchema = sp.ParquetSchema
	} else {
		sp.ParquetSchema = ic.ParquetSchema
	}

	if ic.ReadBatchSize == 0 {
		ic.ReadBatchSize = sp.ReadBatchSize
	} else {
		sp.ReadBatchSize = ic.ReadBatchSize
	}

	if ic.ReadDateLayout == "" {
		ic.ReadDateLayout = sp.ReadDateLayout
	} else {
		sp.ReadDateLayout = ic.ReadDateLayout
	}

	if len(ic.ReorderColumnsOnRead) == 0 {
		ic.ReorderColumnsOnRead = sp.ReorderColumnsOnRead
	} else {
		sp.ReorderColumnsOnRead = ic.ReorderColumnsOnRead
	}

	if !ic.TrimColumns {
		ic.TrimColumns = sp.TrimColumns
	} else {
		sp.TrimColumns = ic.TrimColumns
	}

	if !ic.UseLazyQuotes {
		ic.UseLazyQuotes = sp.UseLazyQuotes
	} else {
		sp.UseLazyQuotes = ic.UseLazyQuotes
	}

	if !ic.UseLazyQuotesSpecial {
		ic.UseLazyQuotesSpecial = sp.UseLazyQuotesSpecial
	} else {
		sp.UseLazyQuotesSpecial = ic.UseLazyQuotesSpecial
	}

	if !ic.VariableFieldsPerRecord {
		ic.VariableFieldsPerRecord = sp.VariableFieldsPerRecord
	} else {
		sp.VariableFieldsPerRecord = ic.VariableFieldsPerRecord
	}
}

// Sync the following properties from FileConfig betwwen args outputChannel and schemaProvider:
//   - Compression
//   - Delimiter
//   - DomainClass
//   - DomainKeys
//   - Encoding
//   - Format
//   - NbrRowsInRecord
//   - NoQuotes
//   - OutputEncoding
//   - ParquetSchema
//   - QuoteAllRecords
//   - ReadBatchSize
//   - ReadDateLayout
//   - WriteDateLayout
//
// Priority: outputChannelConfig then schemaProvider
func syncOutputChannelWithSchemaProvider(ic *OutputChannelConfig, sp *SchemaProviderSpec) {
	if ic.Compression == "" {
		ic.Compression = sp.Compression
	} else {
		sp.Compression = ic.Compression
	}

	if ic.Delimiter == 0 {
		ic.Delimiter = sp.Delimiter
	} else {
		sp.Delimiter = ic.Delimiter
	}

	if ic.DomainClass == "" {
		ic.DomainClass = sp.DomainClass
	} else {
		sp.DomainClass = ic.DomainClass
	}

	if ic.DomainKeys == nil {
		ic.DomainKeys = sp.DomainKeys
	} else {
		sp.DomainKeys = ic.DomainKeys
	}

	if ic.Encoding == "" {
		ic.Encoding = sp.Encoding
	} else {
		sp.Encoding = ic.Encoding
	}

	if ic.OutputEncoding == "" {
		ic.OutputEncoding = sp.OutputEncoding
	} else {
		sp.OutputEncoding = ic.OutputEncoding
	}
	if sp.OutputEncoding == "" {
		sp.OutputEncoding = sp.Encoding
	}
	if ic.OutputEncoding == "" {
		ic.OutputEncoding = ic.Encoding
	}

	if ic.Format == "" {
		ic.Format = sp.Format
	} else {
		sp.Format = ic.Format
	}

	if ic.NbrRowsInRecord == 0 {
		ic.NbrRowsInRecord = sp.NbrRowsInRecord
	} else {
		sp.NbrRowsInRecord = ic.NbrRowsInRecord
	}

	if !ic.NoQuotes {
		ic.NoQuotes = sp.NoQuotes
	} else {
		sp.NoQuotes = ic.NoQuotes
	}

	if ic.ParquetSchema == nil {
		ic.ParquetSchema = sp.ParquetSchema
	} else {
		sp.ParquetSchema = ic.ParquetSchema
	}

	if !ic.PutHeadersOnFirstPartition {
		ic.PutHeadersOnFirstPartition = sp.PutHeadersOnFirstPartition
	} else {
		sp.PutHeadersOnFirstPartition = ic.PutHeadersOnFirstPartition
	}

	if !ic.QuoteAllRecords {
		ic.QuoteAllRecords = sp.QuoteAllRecords
	} else {
		sp.QuoteAllRecords = ic.QuoteAllRecords
	}

	if ic.ReadBatchSize == 0 {
		ic.ReadBatchSize = sp.ReadBatchSize
	} else {
		sp.ReadBatchSize = ic.ReadBatchSize
	}

	if ic.ReadDateLayout == "" {
		ic.ReadDateLayout = sp.ReadDateLayout
	} else {
		sp.ReadDateLayout = ic.ReadDateLayout
	}

	if ic.WriteDateLayout == "" {
		ic.WriteDateLayout = sp.WriteDateLayout
	} else {
		sp.WriteDateLayout = ic.WriteDateLayout
	}
}

func (cpss *CpipesStartup) validateOutputChConfig(outputChConfig *OutputChannelConfig, sp *SchemaProviderSpec) error {
	if outputChConfig == nil {
		return nil
	}
	if outputChConfig.Type == "" {
		outputChConfig.Type = "memory"
	}
	switch outputChConfig.Type {
	case "sql":
		if len(outputChConfig.OutputTableKey) == 0 {
			return fmt.Errorf("configuration error: must provide output_table_key when output_channel type is 'sql'")
		}
		outputChConfig.Name = outputChConfig.OutputTableKey
		// Get the spec name from the output table key
		for _, tbl := range cpss.CpConfig.OutputTables {
			if tbl.Key == outputChConfig.OutputTableKey {
				outputChConfig.SpecName = tbl.ChannelSpecName
				break
			}
		}
		if len(outputChConfig.SpecName) == 0 {
			return fmt.Errorf("configuration error: output_channel has reference to output_table_key '%s' which does not exist",
				outputChConfig.OutputTableKey)
		}
	default:
		if len(outputChConfig.Name) == 0 || outputChConfig.Name == outputChConfig.SpecName {
			return fmt.Errorf(
				"configuration error: output_channel.name '%s' must not be empty or same as output_channel.channel_spec_name '%s'",
				outputChConfig.Name, outputChConfig.SpecName)
		}
		switch outputChConfig.Type {

		case "stage":
			if sp != nil {
				syncOutputChannelWithSchemaProvider(outputChConfig, sp)
			}
			if strings.HasPrefix(outputChConfig.Format, "parquet") {
				outputChConfig.Format = "parquet"
				outputChConfig.Compression = ""
				outputChConfig.Delimiter = 0
				if sp != nil {
					sp.Format = "parquet"
					sp.Compression = ""
					sp.Delimiter = 0
				}
			} else {
				// Apply defaults
				if outputChConfig.Delimiter == 0 {
					outputChConfig.Delimiter = ','
				}
				if outputChConfig.Compression == "" {
					outputChConfig.Compression = "snappy"
				}
				if outputChConfig.Format == "" {
					outputChConfig.Format = "headerless_csv"
				}
			}
			if len(outputChConfig.WriteStepId) == 0 && len(outputChConfig.FileKey) == 0 {
				return fmt.Errorf("configuration error: write_step_id (and file_key) is not specified in output_channel '%s' of type 'stage'",
					outputChConfig.Name)
			}

		case "output":
			if sp != nil {
				syncOutputChannelWithSchemaProvider(outputChConfig, sp)
			}
			if outputChConfig.UseOriginalHeaders && outputChConfig.SpecName != "input_row" {
				return fmt.Errorf(
					"configuration error: output_channel.use_original_headers can only be true when output_channel.spec_name is 'input_row'")
			}
			if strings.HasPrefix(outputChConfig.Format, "parquet") {
				outputChConfig.Format = "parquet"
				outputChConfig.Compression = ""
				outputChConfig.Delimiter = 0
			} else {
				if outputChConfig.Format == "" {
					return fmt.Errorf("configuration error: format is not specified in output_channel '%s' of type 'output'",
						outputChConfig.Name)
				}
				if outputChConfig.Delimiter == 0 {
					outputChConfig.Delimiter = ','
				}
				if outputChConfig.Compression == "" {
					outputChConfig.Compression = "none"
				}
			}
			switch outputChConfig.OutputLocation() {
			case "jetstore_s3_schema_events":
				if len(outputChConfig.WriteStepId) == 0 {
					return fmt.Errorf("configuration error: write_step_id is not specified in output_channel '%s' writing to schema events location",
						outputChConfig.Name)
				}
				if len(outputChConfig.FileName) > 0 {
					return fmt.Errorf("configuration error: file_name is not allowed in output_channel '%s' writing to schema events location",
						outputChConfig.Name)
				}
			case "":
				outputChConfig.SetOutputLocation("jetstore_s3_output")
			}

		case "memory":
			outputChConfig.Format = ""
			outputChConfig.Compression = ""
			outputChConfig.Delimiter = 0
		default:
			return fmt.Errorf(
				"configuration error: unknown output_channel config type: %s (expecting: memory (default), stage, output, sql)",
				outputChConfig.Type)
		}
	}
	return nil
}

// schemaProviderSourceConfig is the sub-set of a main input schema provider
// that a source_config row's schema_provider_json may set.
type schemaProviderSourceConfig struct {
	BlankFieldMarkers         *BlankFieldMarkersSpec `json:"blank_field_markers,omitempty"`
	Delimiter                 rune                   `json:"delimiter,omitzero"`
	DetectCrAsEol             bool                   `json:"detect_cr_as_eol,omitzero"`
	DiscardFileHeaders        bool                   `json:"discard_file_headers,omitzero"`
	DropExcedentHeaders       bool                   `json:"drop_excedent_headers,omitzero"`
	Encoding                  string                 `json:"encoding,omitempty"`
	EnforceRowMaxLength       bool                   `json:"enforce_row_max_length,omitzero"`
	EnforceRowMinLength       bool                   `json:"enforce_row_min_length,omitzero"`
	Env                       map[string]any         `json:"env,omitempty"`
	EolByte                   byte                   `json:"eol_byte,omitzero"`
	MultiColumnsInput         bool                   `json:"multi_columns_input,omitzero"`
	NoQuotes                  bool                   `json:"no_quotes,omitzero"`
	OutputEncoding            string                 `json:"output_encoding,omitempty"`
	OutputEncodingSameAsInput bool                   `json:"output_encoding_same_as_input,omitempty"`
	QuoteAllRecords           bool                   `json:"quote_all_records,omitzero"`
	ReadDateLayout            string                 `json:"read_date_layout,omitempty"`
	ReorderColumnsOnRead      []int                  `json:"reorder_columns_on_read,omitempty"`
	TrimColumns               bool                   `json:"trim_columns,omitzero"`
	UseLazyQuotes             bool                   `json:"use_lazy_quotes,omitzero"`
	UseLazyQuotesSpecial      bool                   `json:"use_lazy_quotes_special,omitzero"`
	VariableFieldsPerRecord   bool                   `json:"variable_fields_per_record,omitzero"`
	WriteDateLayout           string                 `json:"write_date_layout,omitempty"`
}

// mergeSourceConfigSchemaProvider merges the fields of a source_config row's
// schema_provider_json that schemaProviderSourceConfig names into the main
// input schema provider sp. Its env entries are added to sp.Env, replacing a
// key sp.Env already has, and so reach the run's env, where a context entry
// of type default_value fills only the keys still unset: this is how one feed
// overrides a value the pipeline configuration defaults.
func mergeSourceConfigSchemaProvider(scJson string, sp *SchemaProviderSpec) error {
	fromSC := &schemaProviderSourceConfig{}
	if err := json.Unmarshal([]byte(scJson), fromSC); err != nil {
		return fmt.Errorf("while unmarshaling schema_provider_json from source_config: %s", err)
	}
	// Merge the fields, via json marshal/unmarshal
	b, err := json.Marshal(fromSC)
	if err != nil {
		return fmt.Errorf("while marshaling schema_provider_json from source_config: %s", err)
	}
	if err = json.Unmarshal(b, sp); err != nil {
		return fmt.Errorf("while unmarshaling merged schema_provider_json: %s", err)
	}
	return nil
}

// Function to collect env settings from:
//   - cpipes config context and main schema provider env;
//   - file_key components, session_id, etc from args;
//
// Important for site specific configuration, in particular used in API gateway notification
func prepareCpipesEnv(args *StartComputePipesArgs, cpipesStartup *CpipesStartup) (map[string]any, error) {

	var fileKeyPath, fileKeyName string // Components extracted from File_Key based on is_part_file
	var fileKeyDate time.Time
	var envSettings map[string]any
	mainSchemaProviderConfig := cpipesStartup.MainInputSchemaProviderConfig
	cpConfig := cpipesStartup.CpConfig

	//* IMPORTANT: Make sure a key is not the prefix of another key
	//  e.g. $FILE_KEY and $FILE_KEY_PATH is BAD since $FILE_KEY_PATH may get
	//  the value of $FILE_KEY with a dandling _PATH
	// The main schema provider env is used as the overall env context.
	if mainSchemaProviderConfig.Env == nil {
		envSettings = make(map[string]any)
		mainSchemaProviderConfig.Env = envSettings
	} else {
		envSettings = mainSchemaProviderConfig.Env
	}

	// Extract processing date from file key inFile
	fileKeyComponents := make(map[string]any)
	utils.SplitFileKeyIntoComponents(fileKeyComponents, &args.FileKey)
	if len(fileKeyComponents) > 0 {
		year := fileKeyComponents["year"].(int)
		month := fileKeyComponents["month"].(int)
		day := fileKeyComponents["day"].(int)
		fileKeyDate = time.Date(year, time.Month(month), day, 14, 0, 0, 0, time.UTC)
		// log.Println("fileKeyDate:", fileKeyDate)
	}

	if mainSchemaProviderConfig.IsPartFiles {
		fileKeyPath = args.FileKey
	} else {
		fileKey := args.FileKey
		idx := strings.LastIndex(fileKey, "/")
		if idx >= 0 && idx < len(fileKey)-1 {
			fileKeyName = fileKey[idx+1:]
			fileKeyPath = fileKey[0:idx]
		} else {
			fileKeyPath = fileKey
		}
	}

	envSettings["$FILE_KEY"] = mainSchemaProviderConfig.FileKey
	envSettings["$SESSIONID"] = args.SessionId
	if len(mainSchemaProviderConfig.RequestID) > 0 {
		envSettings["${REQUEST_ID}"] = mainSchemaProviderConfig.RequestID
	}
	envSettings["$PROCESS_NAME"] = cpipesStartup.ProcessName
	envSettings["$PATH_FILE_KEY"] = fileKeyPath
	envSettings["$NAME_FILE_KEY"] = fileKeyName
	// Don't override with file key date if already set via schema provider
	if envSettings["$DATE_FILE_KEY"] == nil {
		envSettings["$DATE_FILE_KEY"] = fileKeyDate
	}
	envSettings["$FULL_INPUT_FILE_KEY"] = fmt.Sprintf("%s/%s",
		mainSchemaProviderConfig.Bucket, mainSchemaProviderConfig.FileKey)

	envSettings["$INPUT_BUCKET"] = mainSchemaProviderConfig.Bucket
	envSettings["$MAIN_SCHEMA_NAME"] = mainSchemaProviderConfig.SchemaName

	// Add to envSettings based on compute pipe config.
	//
	// These run after the main schema provider's Env has become envSettings, so
	// file_key_component and value both *overwrite* what the schema event set.
	// That is their behaviour and it is unchanged; default_value is the arm that
	// fills in behind instead, on the same rule as $DATE_FILE_KEY above.
	for _, contextSpec := range cpConfig.Context {
		switch contextSpec.Type {
		case "file_key_component":
			envSettings[contextSpec.Key] = fileKeyComponents[contextSpec.Expr]
		case "value":
			envSettings[contextSpec.Key] = contextSpec.Expr
		case "default_value":
			// Don't override with the document's literal if already set via
			// schema provider: the deployment's own value wins, and this
			// supplies one only when the deployment named none. Same guard as
			// $DATE_FILE_KEY above, and the same meaning for a key present
			// with a nil value -- absent.
			if envSettings[contextSpec.Key] == nil {
				envSettings[contextSpec.Key] = contextSpec.Expr
			}
		case "partfile_key_component":
		default:
			return nil, fmt.Errorf("error: unknown ContextSpec Type: %v", contextSpec.Type)
		}
	}

	if cpConfig.ClusterConfig.IsDebugMode {
		b, err := json.Marshal(envSettings)
		log.Printf("PrepareCpipesEnv: Cpipes Env: %s, err? %v\n", string(b), err)
	}
	return envSettings, nil
}

func (cpipesStartup *CpipesStartup) EvalUseEcsTask(stepId int) (bool, error) {
	pipeSpec := cpipesStartup.CpConfig.ConditionalPipesConfig
	result := false
	if len(pipeSpec) > stepId {
		result = pipeSpec[stepId].UseEcsTasks
		if pipeSpec[stepId].UseEcsTasksWhen != nil {
			builderContext := ExprBuilderContext(cpipesStartup.EnvSettings)
			evaluator, err := builderContext.BuildExprNodeEvaluator("use_ecs_tasks", nil, pipeSpec[stepId].UseEcsTasksWhen)
			if err != nil {
				return false, err
			}
			v, err := evaluator.Eval(cpipesStartup.EnvSettings)
			if err != nil {
				return false, err
			}
			return ToBool(v), nil
		}
	}
	return result, nil
}

// EvalUsePythonNode reports whether the reducing step stepId is to run on the Python cp_node
// rather than the Go worker. It is EvalUseEcsTask's shape applied to the other axis: the
// use_python_node bool is the default and a non-nil use_python_node_when expression overrides it,
// in both directions. A step spec shorter than stepId yields false, and an expression that fails
// to build or to evaluate returns the error rather than a silent false -- a misconfigured
// expression must not look like "run this on Go".
func (cpipesStartup *CpipesStartup) EvalUsePythonNode(stepId int) (bool, error) {
	pipeSpec := cpipesStartup.CpConfig.ConditionalPipesConfig
	result := false
	if len(pipeSpec) > stepId {
		result = pipeSpec[stepId].UsePythonNode
		if pipeSpec[stepId].UsePythonNodeWhen != nil {
			builderContext := ExprBuilderContext(cpipesStartup.EnvSettings)
			evaluator, err := builderContext.BuildExprNodeEvaluator("use_python_node", nil, pipeSpec[stepId].UsePythonNodeWhen)
			if err != nil {
				return false, err
			}
			v, err := evaluator.Eval(cpipesStartup.EnvSettings)
			if err != nil {
				return false, err
			}
			return ToBool(v), nil
		}
	}
	return result, nil
}

// Function to get the column to add to the input file(s),
// these columns are added to the input_row channel.
// They are taken from the channel config with name input_row.
func GetAdditionalInputColumns(cpConfig *ComputePipesConfig) []string {
	if cpConfig == nil {
		return nil
	}
	for i := range cpConfig.Channels {
		if cpConfig.Channels[i].Name == "input_row" {
			return cpConfig.Channels[i].Columns
		}
	}
	return nil
}

// loadStartConfig reads the cpipes config the sharding start step is given and
// refuses one without a cluster_config block. The start step is the one entry that
// unmarshals an authored .pc.json without going through UnmarshalComputePipesConfig,
// which refuses the same document on the coordinator's path (compute_pipes.go), and
// ClusterConfig is a pointer dereferenced unguarded from prepareCpipesEnv onward:
// without this check a missing block is a nil-pointer panic rather than an error
// naming the file. name is the workspace-relative file name, for the message.
func loadStartConfig(configFile, name string, cpConfig *ComputePipesConfig) error {
	cpJson, err := os.ReadFile(configFile)
	if err != nil {
		return fmt.Errorf("while reading cpipes config from workspace: %v", err)
	}
	err = json.Unmarshal(cpJson, cpConfig)
	if err != nil {
		return fmt.Errorf("while unmarshaling compute pipes json (initializeCpipes): %s", err)
	}
	if cpConfig.ClusterConfig == nil {
		return fmt.Errorf("error: cluster_config is required in %s", name)
	}
	return nil
}
