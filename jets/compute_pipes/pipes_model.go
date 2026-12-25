package compute_pipes

import (
	"encoding/json"
	"fmt"
	"github.com/artisoft-io/jetstore/jets/compute_pipes/pipesmodel"
	"regexp"

	"github.com/artisoft-io/jetstore/jets/agentic/template"
)

// This file contains the Compute Pipes configuration model
type ComputePipesConfig struct {
	Comment                string                  `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	CommonRuntimeArgs      *ComputePipesCommonArgs `json:"common_runtime_args,omitzero"`
	MetricsConfig          *MetricsSpec            `json:"metrics_config,omitzero"`
	ClusterConfig          *ClusterSpec            `json:"cluster_config,omitzero"`
	OutputTables           []*TableSpec            `json:"output_tables,omitempty"`
	OutputFiles            []OutputFileSpec        `json:"output_files,omitempty"`
	LookupTables           []*LookupSpec           `json:"lookup_tables,omitempty"`
	Channels               []ChannelSpec           `json:"channels,omitempty"`
	PromptTemplates        []PromptTemplateSpec    `json:"prompt_templates,omitempty"`
	TextTemplates          []TextTemplateSpec      `json:"text_templates,omitempty"`
	Context                []ContextSpec           `json:"context,omitempty"`
	SchemaProviders        []*SchemaProviderSpec   `json:"schema_providers,omitempty"`
	PipesConfig            []PipeSpec              `json:"pipes_config,omitempty"`
	ReducingPipesConfig    [][]PipeSpec            `json:"reducing_pipes_config,omitempty"`
	ConditionalPipesConfig []ConditionalPipeSpec   `json:"conditional_pipes_config,omitempty"`
}

func (cp *ComputePipesConfig) GetSchemaProviderSpec(key string) *SchemaProviderSpec {
	for i := range cp.SchemaProviders {
		if cp.SchemaProviders[i].Key == key {
			return cp.SchemaProviders[i]
		}
	}
	return nil
}
func (cp *ComputePipesConfig) GetChannelSpec(name string) *ChannelSpec {
	for i := range cp.Channels {
		if cp.Channels[i].Name == name {
			return &cp.Channels[i]
		}
	}
	return nil
}
func (cp *ComputePipesConfig) MainInputChannel() *InputChannelConfig {
	switch {
	case len(cp.ReducingPipesConfig) > 0 && len(cp.ReducingPipesConfig[0]) > 0:
		return &cp.ReducingPipesConfig[0][0].InputChannel
	case len(cp.ConditionalPipesConfig) > 0 && len(cp.ConditionalPipesConfig[0].PipesConfig) > 0:
		return &cp.ConditionalPipesConfig[0].PipesConfig[0].InputChannel
	}
	return nil
}

func (cp *ComputePipesConfig) NbrComputePipes() int {
	l := len(cp.ReducingPipesConfig)
	if l > 0 {
		return l
	}
	return len(cp.ConditionalPipesConfig)
}

// This function is called once per compute pipes step (sharding or reducing)
// so we construct the ExprNodeEvaluator as needed.
// Returns the PipeSpec (pipeline config) for the step, the stepId to execute, and error if any.
func (cp *ComputePipesConfig) GetComputePipes(stepId int, env map[string]any) ([]PipeSpec, int, error) {
	switch {
	case len(cp.ReducingPipesConfig) > stepId:
		return cp.ReducingPipesConfig[stepId], stepId, nil
	case len(cp.ConditionalPipesConfig) > stepId:
		// A selected step with an empty pipes_config is a configuration error,
		// not a no-op; ValidatePipeSpecConfig rejects it statically and this
		// guards the paths that select a step before validation runs.
		selected := func(id int) ([]PipeSpec, int, error) {
			if len(cp.ConditionalPipesConfig[id].PipesConfig) == 0 {
				return nil, id, fmt.Errorf("configuration error: conditional_pipes_config step %d has an empty pipes_config", id)
			}
			return cp.ConditionalPipesConfig[id].PipesConfig, id, nil
		}
		if cp.ConditionalPipesConfig[stepId].When != nil {
			// Check if condition is met
			// Available expr variables:
			// multi_step_sharding as int, when > 0, nbr of shards is nbr_partition**2
			// total_file_size_bytes in bytes
			// total_file_size_gb in GiB
			// nbr_partitions as int (assuming each sharding step has the same nbr of partitions?)
			builderContext := ExprBuilderContext(env)
			for {
				if cp.ConditionalPipesConfig[stepId].When != nil {
					evaluator, err := builderContext.BuildExprNodeEvaluator("conditional_steps", nil,
						cp.ConditionalPipesConfig[stepId].When)
					if err != nil {
						return nil, 0, err
					}
					v, err := evaluator.Eval(env)
					if err != nil {
						return nil, 0, err
					}
					if ToBool(v) {
						ApplyConditionalEnvVars(cp.ConditionalPipesConfig[stepId].AddlEnv, env)
						return selected(stepId)
					}
					stepId += 1
					if len(cp.ConditionalPipesConfig) == stepId {
						// Got no more steps
						return nil, stepId, nil
					}
				} else {
					ApplyConditionalEnvVars(cp.ConditionalPipesConfig[stepId].AddlEnv, env)
					return selected(stepId)
				}
			}
		}
		ApplyConditionalEnvVars(cp.ConditionalPipesConfig[stepId].AddlEnv, env)
		return selected(stepId)
	}
	return nil, stepId, nil
}

func (cp *ComputePipesConfig) GetStepName(stepId int) string {
	if len(cp.ConditionalPipesConfig) > stepId {
		return cp.ConditionalPipesConfig[stepId].StepName
	}
	return ""
}

// Cluster configuration
// [DefaultMaxConcurrency] is to override the env var TASK_MAX_CONCURRENCY
// [nbrPartitions] is specified at ClusterShardingSpec level otherwise at the
// ClusterSpec level. [nbrPartitions] is determined by the nbr of sharding nodes,
// capped by MaxNbrPartitions.
// [DefaultShardSizeMb] is the default value (in MB) when not specified at ClusterShardingSpec level.
// [DefaultShardMaxSizeMb] is the default value (in MB) when not specified at ClusterShardingSpec level.
// [DefaultShardSizeBy] / [DefaultShardMaxSizeBy] are the default values (in bytes) when not specified at ClusterShardingSpec level.
// NOTE: [ShardSizeMb] / [ShardMaxSizeMb] must be spefified for the sharding to take place.
// [MultiStepShardingThresholds] is the number of partitions to trigger the use of multi step sharding.
// When [MultiStepShardingThresholds] > 0 then [nbrPartitions] is sqrt(nbr of sharding nodes).
// [ShardingInfo] is calculated based on input files.
// [ShardingInfo] is used by the hash operator.
// Do not set [ShardingInfo] at configuration time, it will be ignored and replaced with the calculated values.
// Note: Make sure that ClusterShardingSpec is in decreasing order of WhenTotalSizeGe.
type ClusterSpec struct {
	SizeWithStageInputs         bool                  `json:"size_with_stage_inputs,omitzero"` // the stage inputs count in the sizing: stage_inputs_size.go
	Comment                     string                `json:"comment,omitempty"`               // free text for the reader; ignored by JetStore
	MaxNbrPartitions            int                   `json:"max_nbr_partitions,omitzero"`
	MultiStepShardingThresholds int                   `json:"multi_step_sharding_thresholds,omitzero"`
	DefaultShardSizeMb          float64               `json:"default_shard_size_mb,omitzero"`
	DefaultShardMaxSizeMb       float64               `json:"default_shard_max_size_mb,omitzero"`
	DefaultShardSizeBy          float64               `json:"default_shard_size_by,omitzero"`     // for testing only
	DefaultShardMaxSizeBy       float64               `json:"default_shard_max_size_by,omitzero"` // for testing only
	ShardOffset                 int                   `json:"shard_offset,omitzero"`
	DefaultMaxConcurrency       int                   `json:"default_max_concurrency,omitzero"`
	S3WorkerPoolSize            int                   `json:"s3_worker_pool_size,omitzero"`
	ClusterShardingTiers        []ClusterShardingSpec `json:"cluster_sharding_tiers,omitempty"`
	IsDebugMode                 bool                  `json:"is_debug_mode,omitzero"`
	KillSwitchMin               int                   `json:"kill_switch_min,omitzero"`
	ShardingInfo                *ClusterShardingInfo  `json:"sharding_info,omitzero"`
}

func (cs *ClusterSpec) NbrPartitions(mode string) int {
	switch mode {
	case "limited_range":
		return cs.ShardingInfo.NbrPartitions
	case "full_range":
		if cs.ShardingInfo.MultiStepSharding > 0 {
			return cs.ShardingInfo.NbrPartitions * cs.ShardingInfo.NbrPartitions
		}
		return cs.ShardingInfo.NbrPartitions
	default:
		if cs.ShardingInfo.MultiStepSharding > 0 {
			n := cs.ShardingInfo.NbrPartitions * cs.ShardingInfo.NbrPartitions
			if n > cs.ShardingInfo.MaxNbrPartitions {
				return cs.ShardingInfo.MaxNbrPartitions
			}
			return n
		}
		return cs.ShardingInfo.NbrPartitions
	}
}

// Cluster sizing configuration
// Allows to dynamically determine the NbrNodes based on total size of input files.
// AppliesToFormat allows to specify the file format to which this spec applies,
// e.g., parquet, csv, etc. When empty, applies to all formats.
// WhenTotalSizeGe: Specify the condition for this to be applied in MB
// (read as "when total size greater than or equal to").
// When using ecs tasks, MaxConcurrency applies to ECS cluster,
// otherwise MaxConcurrency is the number of concurrent lambda functions executing.
// Note that S3WorkerPoolSize is used for reducing01, all other reducing steps use the
// S3WorkerPoolSize set at the ClusterSpec level.
// ShardSizeMb/ShardMaxSizeMb must be spcified to determine the nbr of nodes and to allocate files
// to shards.
// When [MaxNbrPartitions] is not specified, the value at the ClusterSpec level is taken.
type ClusterShardingSpec struct {
	Comment                     string  `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	AppliesToFormat             string  `json:"applies_to_format,omitempty"`
	WhenTotalSizeGe             int     `json:"when_total_size_ge_mb,omitzero"`
	MaxNbrPartitions            int     `json:"max_nbr_partitions,omitzero"`
	MultiStepShardingThresholds int     `json:"multi_step_sharding_thresholds,omitzero"`
	ShardSizeMb                 float64 `json:"shard_size_mb,omitzero"`
	ShardMaxSizeMb              float64 `json:"shard_max_size_mb,omitzero"`
	ShardSizeBy                 float64 `json:"shard_size_by,omitzero"`     // for testing only
	ShardMaxSizeBy              float64 `json:"shard_max_size_by,omitzero"` // for testing only
	S3WorkerPoolSize            int     `json:"s3_worker_pool_size,omitzero"`
	MaxConcurrency              int     `json:"max_concurrency,omitzero"`
}

type MetricsSpec struct {
	Comment        string   `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	ReportInterval int      `json:"report_interval_sec"`
	RuntimeMetrics []Metric `json:"runtime_metrics"`
}

type Metric struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// Type range: runtime
	// Name values: alloc_mb, total_alloc_mb, sys_mb, nbr_gc
	// note: suffix _mb for units in MiB
	Type string `json:"type"`
	Name string `json:"name"`
}

type LookupSpec struct {
	Comment      string            `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Table        string            `json:"table,omitempty"`   // for sqlite_lookup: the reference table it reads
	Key          string            `json:"key"`
	Type         string            `json:"type"`                // range: sql_lookup, s3_csv_lookup, sqlite_lookup
	Query        string            `json:"query,omitempty"`     // for sql_lookup
	CsvSource    *CsvSourceSpec    `json:"csv_source,omitzero"` //for s3_csv_lookup
	Columns      []TableColumnSpec `json:"columns,omitempty"`
	LookupKey    []string          `json:"lookup_key,omitempty"`
	LookupValues []string          `json:"lookup_values,omitempty"`
}

type CsvSourceSpec struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// This is used for lookup tables and loading metadata in jetrules.
	// This is a single file source, the first file found is taken.
	// Type range: cpipes (located from a stage step), csv_file (named by csv_source_file_key)
	// Default values are taken from current pipeline
	// Format: csv, headerless_csv
	// Compression: none, snappy
	// MakeEmptyWhenNoFile: Do not make an error when no files
	// are found, make empty source. Default: generate an error when no files
	// are found in s3.
	Type                string `json:"type"`
	Format              string `json:"format,omitempty"`
	Compression         string `json:"compression,omitempty"`
	Delimiter           rune   `json:"delimiter,omitzero"`            // default ','
	CsvSourceFileKey    string `json:"csv_source_file_key,omitempty"` // for csv_file
	ProcessName         string `json:"process_name,omitempty"`        // for cpipes
	ReadStepId          string `json:"read_step_id,omitempty"`        // for cpipes
	JetsPartitionLabel  string `json:"jets_partition,omitempty"`      // for cpipes
	SessionId           string `json:"session_id,omitempty"`          // for cpipes
	ClassName           string `json:"class_name,omitempty"`          // used by jetrules_config
	MakeEmptyWhenNoFile bool   `json:"make_empty_source_when_no_files_found,omitzero"`
}

type ChannelSpec = pipesmodel.ChannelSpec

type ColumnEncodingSpec = pipesmodel.ColumnEncodingSpec

type ContextSpec struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// Type range: default_value, file_key_component, partfile_key_component, value
	Type string `json:"type,omitempty"`
	Key  string `json:"key,omitempty"`
	Expr string `json:"expr,omitempty"`
}

// Configuration type for factoring out all file settings.
// This is used by more specific types such as:
// SchemaProviderSpec, InputChannelConfig, OutputChannelConfig, OutputFileSpec
// See those types for a description of the fields
type FileConfig struct {
	BadRowsConfig              *BadRowsSpec           `json:"bad_rows_config,omitzero"`
	BlankFieldMarkers          *BlankFieldMarkersSpec `json:"blank_field_markers,omitzero"`
	Bucket                     string                 `json:"bucket,omitempty"`
	Compression                string                 `json:"compression,omitempty"`
	Delimiter                  rune                   `json:"delimiter,omitzero"`
	DetectCrAsEol              bool                   `json:"detect_cr_as_eol,omitzero"`
	DetectEncoding             bool                   `json:"detect_encoding,omitzero"`
	DiscardFileHeaders         bool                   `json:"discard_file_headers,omitzero"`
	DomainClass                string                 `json:"domain_class,omitempty"`
	DomainKeys                 map[string]any         `json:"domain_keys,omitempty"`
	DropExcedentHeaders        bool                   `json:"drop_excedent_headers,omitzero"`
	Encoding                   string                 `json:"encoding,omitempty"`
	EnforceRowMaxLength        bool                   `json:"enforce_row_max_length,omitzero"`
	EnforceRowMinLength        bool                   `json:"enforce_row_min_length,omitzero"`
	EolByte                    byte                   `json:"eol_byte,omitzero"`
	FailOnEmptyColumnName      bool                   `json:"fail_on_empty_column_name,omitzero"`
	FileKey                    string                 `json:"file_key,omitempty"`
	LookbackPeriods            string                 `json:"lookback_periods,omitzero"`
	FileName                   string                 `json:"file_name,omitempty"` // Type output
	FixedWidthColumnsCsv       string                 `json:"fixed_width_columns_csv,omitempty"`
	Format                     string                 `json:"format,omitempty"`
	InputFormatDataJson        string                 `json:"input_format_data_json,omitempty"`
	IsPartFiles                bool                   `json:"is_part_files,omitzero"`
	KeyPrefix                  string                 `json:"key_prefix,omitempty"`
	MainInputRowCount          int64                  `json:"main_input_row_count,omitzero"`
	MultiColumnsInput          bool                   `json:"multi_columns_input,omitzero"`
	NbrRowsInRecord            int64                  `json:"nbr_rows_in_record,omitzero"` // Format: parquet
	NoQuotes                   bool                   `json:"no_quotes,omitzero"`
	ParquetSchema              *ParquetSchemaInfo     `json:"parquet_schema,omitzero"`
	PutHeadersOnFirstPartition bool                   `json:"put_headers_on_first_partition,omitzero"`
	QuoteAllRecords            bool                   `json:"quote_all_records,omitzero"`
	ReadBatchSize              int64                  `json:"read_batch_size,omitzero"` // Format: parquet
	ReadDateLayout             string                 `json:"read_date_layout,omitempty"`
	ReorderColumnsOnRead       []int                  `json:"reorder_columns_on_read,omitempty"`
	TrimColumns                bool                   `json:"trim_columns,omitzero"`
	UseLazyQuotes              bool                   `json:"use_lazy_quotes,omitzero"`
	UseLazyQuotesSpecial       bool                   `json:"use_lazy_quotes_special,omitzero"`
	VariableFieldsPerRecord    bool                   `json:"variable_fields_per_record,omitzero"`
	WriteDateLayout            string                 `json:"write_date_layout,omitempty"`
	OutputEncoding             string                 `json:"output_encoding,omitempty"`
	OutputEncodingSameAsInput  bool                   `json:"output_encoding_same_as_input,omitempty"`
}

type BlankFieldMarkersSpec struct {
	Comment       string   `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	CaseSensitive bool     `json:"case_sensitive,omitzero"`
	Markers       []string `json:"markers,omitempty"`
}

type SchemaProviderSpec struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// Type range: default, pipeline_coordinator_map
	// Most properties applies to type default:
	// Key is schema provider key for reference by compute pipes steps
	// Format: csv, headerless_csv, fixed_width, parquet, parquet_select,
	//              xlsx, headerless_xlsx
	// Compression: none, snappy, gzip, zip for a file read; none, snappy for one written (parquet is always snappy).
	// DetectEncoding: Detect file encoding (limited) for text file format.
	// DetectCrAsEol: Detect if \r is used as eol (format: csv,headerless_csv).
	// DiscardFileHeaders: no reader reads it; whenever the main input's columns are declared, the declared names
	// stand and the file's header is skipped, with or without it. Kept so that documents that set it decode.
	// EolByte: Byte to use as eol (format: csv,headerless_csv).
	// FailOnEmptyColumnName: when true, fail if a column name is empty (format: csv,headerless_csv) - this is to prevent using a data row as headers.
	// MultiColumnsInput: Indicate that input file must have multiple columns,
	// this is used to detect if the wrong delimiter is used (csv,headerless_csv).
	// ReadBatchSize: nbr of rows to read per record (format: parquet).
	// NbrRowsInRecord: nbr of rows in record (format: parquet).
	// InputFormatDataJson: json config based on Format (typically used for xlsx).
	// example: {"currentSheet": "Daily entry for Approvals"} (for xlsx).
	// EnforceRowMinLength: when true, all columns must be in input record, otherwise missing columns are null.
	// EnforceRowMaxLength: when true, no extra characters must exist past last field (applies to text format).
	// Note EnforceRowMinLength and EnforceRowMaxLength apply to text format only (csv, headerless_csv, fixed_width).
	// UseOriginSourceConfig: when true, use the source config from file_key components (client, org, object_type).
	// Note origin session_id is from cpipes env $ORIGIN_SESSIONID
	// BadRowsConfig: Specify how to handle bad rows when not specified on InputChannelConfig.
	// SourceType range: main_input, merged_input, historical_input (from input_source table)
	// Columns: may be ommitted if fixed_width_columns_csv is provided or is a csv format
	// Headers: alt to Columns, typically for csv format
	// BlankFieldMarkers: specify markers for blank fields (any format, typically for csv format)
	// GetPartitionsSize: when true, get the size of the partitions from s3
	// CapDobYears: number of years to cap dob (date of birth) to today - for Anonymization.
	// SetDodToJan1: set dod (date of death) to January 1st of the date year - for Anonymization.
	// SetDobToJan1: set dob (date of birth) to January 1st of the date year - for Anonymization.
	// SetAllDatesToJan1: set all dates to January 1st of the date year - for Anonymization.
	// UseLazyQuotes, UseLazyQuotesSpecial, VariableFieldsPerRecord: see csv.NewReader.
	// QuoteAllRecords will quote all records for csv writer.
	// NoQuotes will no quote any records for csv writer (even if the record contains '"').
	// Bucket and FileKey are location and source object (fileKey may be directory if IsPartFiles is true)
	// KmsKey is kms key to use when writing output data. May be empty.
	// RequestID is used for logging and tracking purpose.
	// Env: env variables of this schema provider, substituted into file keys and other
	// configuration values (see utils.ReplaceEnvVars). ${MONTH_PERIOD}, ${WEEK_PERIOD},
	// ${DAY_PERIOD}, ${TABLE_NAME} and ${SOURCE_TYPE} are put there by the cpipes start up
	// (actions_start_common.go) and a schema event may carry any others. One key is read by
	// JetStore rather than substituted:
	// ${JETS_IGNORE_FILE}: a '|'-delimited list of path suffixes, extension included
	// (e.g. "run_properties.txt|notes/readme.txt"), excluded from the input folder
	// listing by ShardFileKeys so that a control or property file dropped beside the data is
	// neither loaded nor counted towards the sharding tier. It applies to the "input"
	// channel type only, the stage folder being JetStore's own, and absent or empty
	// excludes nothing. The match is strings.HasSuffix against the whole object key with no
	// '/' boundary, so a value of ".csv" would exclude every data file in the folder; that
	// is accepted rather than defended against because the value is site-configured - set by
	// the schema event the producing lambda builds, not by anything found in the input
	// folder - so a bad value is a configuration defect rather than untrusted input. See
	// pruneIgnoredFileKeys in actions_shard_file_keys.go.
	// Contains properties to register FileKey with input_registry table:
	// Client, Vendor, ObjectType, FileDate (does not apply to Jets_Loader).
	// NotifyApiGatewayOverride: values: no_notifications, failure_only, start_only, completion_and_failure_only, default (same as empty).
	// NotificationTemplatesOverrides have the following keys to override the templates defined
	// in the deployment environment var: CPIPES_START_NOTIFICATION_JSON,
	// CPIPES_COMPLETED_NOTIFICATION_JSON, and CPIPES_FAILED_NOTIFICATION_JSON.
	// Properties for type pipeline_coordinator_map:
	// Type: pipeline_coordinator_map.
	// RequestId: request_id for the pipeline coordinator map.
	// CoordinatedPipesMap: list of schema_event_json.
	// PostMapEvent: schema event for post map pipeline.
	//*TODO domain_keys_json
	//*TODO code_values_mapping_json
	FileConfig
	Key                              string                `json:"key"`
	Type                             string                `json:"type"`
	FileSize                         int64                 `json:"file_size,omitzero"`
	KmsKey                           string                `json:"kms_key_arn,omitempty"`
	Client                           string                `json:"client,omitempty"`
	Vendor                           string                `json:"vendor,omitempty"`
	ObjectType                       string                `json:"object_type,omitempty"`
	RequestID                        string                `json:"request_id,omitempty"`
	UseOriginSourceConfig            bool                  `json:"use_origin_source_config,omitempty"`
	FileDate                         string                `json:"file_date,omitempty"`
	SourceType                       string                `json:"source_type,omitempty"`
	SchemaName                       string                `json:"schema_name,omitempty"`
	Columns                          []SchemaColumnSpec    `json:"columns,omitempty"`
	Headers                          []string              `json:"headers,omitempty"`
	CapDobYears                      int                   `json:"cap_dob_years,omitzero"`
	SetDobToJan1                     bool                  `json:"set_dob_to_jan1,omitzero"`
	SetDodToJan1                     bool                  `json:"set_dod_to_jan1,omitzero"`
	SetAllDatesToJan1                bool                  `json:"set_all_dates_to_jan1,omitzero"`
	Env                              map[string]any        `json:"env,omitempty"`
	ReportCmds                       []ReportCmdSpec       `json:"report_cmds,omitempty"`
	NotificationTemplatesOverrides   map[string]string     `json:"notification_templates_overrides,omitempty"`
	NotificationRoutingOverridesJson string                `json:"notification_routing_overrides_json,omitempty"`
	NotifyApiGatewayOverride         string                `json:"notify_api_gateway_override,omitempty"`
	CoordinatedPipesMap              []*SchemaProviderSpec `json:"coordinated_pipes_map,omitempty"`
	PostMapEvent                     *SchemaProviderSpec   `json:"post_map_event,omitzero"`
}

// Utility function to convert to a map[string]any for use in input_registry table
func (sp *SchemaProviderSpec) ToMap() (map[string]any, error) {
	b, err := json.Marshal(sp)
	if err != nil {
		return nil, err
	}
	m := make(map[string]any)
	err = json.Unmarshal(b, &m)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// Commands for the run_report step
// Type range: s3_copy_file
// When is an optional expression to determine if the command
// is to be executed.
// S3CopyFileConfig provides the configuration for s3_copy_file command.
type ReportCmdSpec struct {
	Comment          string          `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Type             string          `json:"type"`
	S3CopyFileConfig *S3CopyFileSpec `json:"s3_copy_file_config,omitzero"`
	When             *ExpressionNode `json:"when,omitzero"`
}

// ReportCommand to copy file from s3 to s3
// Default WorkerPoolSize is calculated based on number of tasks
type S3CopyFileSpec struct {
	Comment           string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	SourceBucket      string `json:"src_bucket,omitempty"`
	SourceKey         string `json:"src_key,omitempty"`
	DestinationBucket string `json:"dest_bucket,omitempty"`
	DestinationKey    string `json:"dest_key,omitempty"`
	WorkerPoolSize    int    `json:"worker_pool_size,omitzero"`
}

type SchemaColumnSpec struct {
	Comment   string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Name      string `json:"name,omitempty"`
	Length    int    `json:"length,omitzero"`    // for fixed_width
	Precision *int   `json:"precision,omitzero"` // for fixed_width
}

// TableSpec specifies the output table configuration
// Key is the table key for reference by compute pipes steps
// Name is the table name for reference by compute pipes steps, env var replacement used for table name (e.g., ${CLIENT}_${OBJECT_TYPE})
// ChannelSpecName specify the channel spec.
// Column provides metadata info
type TableSpec struct {
	Comment            string            `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Key                string            `json:"key"`
	Name               string            `json:"name"`
	CheckSchemaChanged bool              `json:"check_schema_changed,omitzero"`
	Columns            []TableColumnSpec `json:"columns,omitempty"`
	ChannelSpecName    string            `json:"channel_spec_name,omitempty"`
}

type OutputFileSpec struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// OutputLocation: jetstore_s3_input, jetstore_s3_stage, jetstore_s3_schema_events,
	// jetstore_s3_output (default), or custom file key (the lasy option is depricated, use FileKey).
	// When OutputLocation has a custom file key, it replace Name and KeyPrefix.
	// Note: refactoring using FileConfig.FileKey is synonym to OutputLocation
	// Note: refactoring using FileConfig.FileName is synonym to Name
	// KeyPrefix is optional, default to input file key path in OutputLocation.
	// Name is file name (required or via OutputLocation).
	// Headers overrides the headers from the input_channel's spec or
	// from the schema_provider.
	// Schema provider indicates if put the header line or not.
	// The input channel's schema provider indicates what delimiter
	// to use on the header line.
	FileConfig
	Key                string   `json:"key"`
	FileName2          string   `json:"name,omitempty"`
	FileKey2           string   `json:"output_location,omitempty"`
	SchemaProvider     string   `json:"schema_provider,omitempty"`
	UseOriginalHeaders bool     `json:"use_original_headers,omitzero"`
	Headers            []string `json:"headers,omitempty"`
}

// Note: refactoring using FileConfig.FileKey is synonym to OutputLocation
func (r OutputFileSpec) OutputLocation() string {
	if len(r.FileKey2) > 0 {
		return r.FileKey2
	}
	return r.FileKey
}
func (r *OutputFileSpec) SetOutputLocation(s string) {
	r.FileKey2 = s
}

// Note: refactoring using FileConfig.FileName is synonym to Name
func (r OutputFileSpec) Name() string {
	if len(r.FileName2) > 0 {
		return r.FileName2
	}
	return r.FileName
}
func (r *OutputFileSpec) SetName(s string) {
	r.FileName2 = s
}

type TableColumnSpec struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Name    string `json:"name"`
	RdfType string `json:"rdf_type,omitempty"`
	IsArray bool   `json:"as_array,omitzero"`
}

type PipeSpec struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// Type range: fan_out, splitter, merge_files
	Type            string               `json:"type"`
	InputChannel    InputChannelConfig   `json:"input_channel"`
	SplitterConfig  *SplitterSpec        `json:"splitter_config,omitzero"`
	MergeFileConfig *MergeFileSpec       `json:"merge_file_config,omitzero"`
	Apply           []TransformationSpec `json:"apply,omitzero"`
	OutputFile      *string              `json:"output_file,omitzero"` // for merge_files
}

// MergeFileSpec configuration
// FirstPartitionHasHeaders: when true, the first partitions has the headers
// (considered for csv to determine if use s3 multipart copy).
type MergeFileSpec struct {
	Comment                  string `json:"comment,omitempty"`                     // free text for the reader; ignored by JetStore
	FirstPartitionHasHeaders bool   `json:"first_partition_has_headers,omitempty"` // splitter column
}

// ConditionalPipe: The pipes_config are executed conditionally, all or nothing.
// When the key "when" is nil, the pipes_config are always executed.
// Available expr variables as main schema provider env var (see above):
// multi_step_sharding as int, when > 0, nbr of shards is nbr_partition**2
// total_file_size_bytes in bytes
// nbr_partitions as int (used for hashing purpose)
// use_ecs_tasks is true to use ecs fargate task
// use_ecs_tasks_when is an expression as the when property.
// use_python_node is true to use the python cp_node rather than the go one
// use_python_node_when is an expression as the when property.
type ConditionalPipeSpec struct {
	Comment           string                   `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	StepName          string                   `json:"step_name,omitempty"`
	UseEcsTasks       bool                     `json:"use_ecs_tasks,omitzero"`
	UseEcsTasksWhen   *ExpressionNode          `json:"use_ecs_tasks_when,omitzero"`
	UsePythonNode     bool                     `json:"use_python_node,omitzero"`
	UsePythonNodeWhen *ExpressionNode          `json:"use_python_node_when,omitzero"`
	PipesConfig       []PipeSpec               `json:"pipes_config"`
	When              *ExpressionNode          `json:"when,omitzero"`
	AddlEnv           []ConditionalEnvVariable `json:"addl_env,omitempty"`
}

type ConditionalEnvVariable struct {
	Comment  string              `json:"comment,omitempty"`   // free text for the reader; ignored by JetStore
	CaseExpr []CaseEnvExpression `json:"case_expr,omitempty"` // alternate implementation to case op
	ElseExpr []*ExpressionNode   `json:"else_expr,omitempty"`
}
type CaseEnvExpression struct {
	Comment string            `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	When    ExpressionNode    `json:"when"`
	Then    []*ExpressionNode `json:"then"`
}

type SplitterSpec struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// Type range: standard (default), ext_count
	// standard: split on Column / DefaultSplitterValue / ShardOn, create partition for each value
	// ext_count: split on Column / DefaultSplitterValue / ShardOn + N, N = 0..ExtPartitionsCount-1
	//            where each partition has up to PartitionRowCount rows
	Type                 string          `json:"type,omitempty"`
	Column               string          `json:"column,omitempty"`                 // splitter column
	DefaultSplitterValue string          `json:"default_splitter_value,omitempty"` // splitter default value
	ShardOn              *HashExpression `json:"shard_on,omitzero"`                // splitter hash on the fly
	PartitionRowCount    int             `json:"partition_row_count,omitzero"`     // nbr of row for each ext partition
}

type TransformationSpec struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// Type range: map_record, aggregate, analyze, high_freq, partition_writer, anonymize,
	// distinct, shuffling, group_by, filter, sort, merge, jetrules, clustering, ollama,
	// embed, vllm, infer, render, claim_set_summary
	// Any other value names a site operator (site_operators.go).
	Type                  string                           `json:"type,omitempty"`
	NewRecord             bool                             `json:"new_record,omitzero"`
	Columns               []TransformationColumnSpec       `json:"columns,omitempty"`
	MapRecordConfig       *MapRecordSpec                   `json:"map_record_config,omitzero"`
	AnalyzeConfig         *AnalyzeSpec                     `json:"analyze_config,omitzero"`
	HighFreqColumns       []*HighFreqSpec                  `json:"high_freq_columns,omitempty"` // Type high_freq
	PartitionWriterConfig *PartitionWriterSpec             `json:"partition_writer_config,omitzero"`
	AnonymizeConfig       *AnonymizeSpec                   `json:"anonymize_config,omitzero"`
	DistinctConfig        *DistinctSpec                    `json:"distinct_config,omitzero"`
	ShufflingConfig       *ShufflingSpec                   `json:"shuffling_config,omitzero"`
	GroupByConfig         *GroupBySpec                     `json:"group_by_config,omitzero"`
	FilterConfig          *FilterSpec                      `json:"filter_config,omitzero"`
	SortConfig            *SortSpec                        `json:"sort_config,omitzero"`
	JetrulesConfig        *JetrulesSpec                    `json:"jetrules_config,omitzero"`
	OllamaConfig          *OllamaSpec                      `json:"ollama_config,omitzero"`
	EmbedConfig           *EmbedSpec                       `json:"embed_config,omitzero"`
	VllmConfig            *VllmSpec                        `json:"vllm_config,omitzero"`
	InferConfig           *InferSpec                       `json:"infer_config,omitzero"`
	RenderConfig          *RenderSpec                      `json:"render_config,omitzero"`
	ClusteringConfig      *ClusteringSpec                  `json:"clustering_config,omitzero"`
	MergeConfig           *MergeSpec                       `json:"merge_config,omitzero"`
	SiteConfig            *SiteOperatorSpec                `json:"site_config,omitzero"`
	OutputChannel         OutputChannelConfig              `json:"output_channel,omitzero"`
	ConditionalConfig     []*ConditionalTransformationSpec `json:"conditional_config,omitzero"`
	When                  *ExpressionNode                  `json:"when,omitzero"`
	ClaimSetSummaryConfig *ClaimSetSummarySpec             `json:"claim_set_summary_config,omitzero"`
}

// SiteOperatorSpec is the configuration of an operator this deployment supplies.
//
// **One field on the union for all of them rather than one per operator**, which is the
// whole difference between this and the operators' own `*_config` pointers: which operators
// a site has is not JetStore's business, and a union branch per site token would make it so.
//
// It exists because a site operator is not merely inconvenient to configure
// without it -- it is unconfigurable, and silently so. The cpipes document
// crosses a process boundary as JSON twice, the starter marshalling it into
// `jetsapi.cpipes_execution_status` and the node reading it back through
// UnmarshalComputePipesConfig, which is a plain json.Unmarshal with no
// DisallowUnknownFields anywhere in this package. A configuration block that is
// not a JSON-tagged field of TransformationSpec is dropped with no error and no
// log line.
//
// The error channel is a *named field* rather than something the site buries
// inside Config, and that is not a style preference: errorChannelConfig is the
// single point that makes an error channel exist -- the channel registry
// construction registers it, SynthesizeDefaultErrorChannels reserves its name
// against collision, and warnMissingErrorChannelDiscriminators warns about it.
// All three run in processes where no operator registry is present, so all three
// have to be able to read the channel off the document.
type SiteOperatorSpec struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// ErrorChannel is where the operator reports a row-level failure, typically
	// the process_errors table. Unlike the six built-ins that report row-level
	// failures, a site operator is never given a synthesised one: JetStore
	// cannot know whether an operator it knows nothing about will ever write a
	// bad record, and its author is the only party who does.
	ErrorChannel  *OutputChannelConfig `json:"error_channel,omitzero"`
	MaxErrorCount int                  `json:"max_error_count,omitzero"`
	// OutputChannels are the channels this operator writes beyond the step's own
	// `output_channel`. The builder resolves each one and hands the resolved
	// channels over on OperatorArgs.Outputs, which is the move ErrorChannel
	// makes one field up and is made for the same reason: the channel registry
	// is withheld from OperatorEnv because an operator that can name any channel
	// can read from or write into one it does not own, and an operator that is
	// *handed* what its own step declared can name nothing else.
	//
	// **A named field rather than something the site buries in `config`**, on
	// the same argument this struct's own doc block makes: a channel exists
	// because some pass reads it off the document. The channel registry
	// construction registers it (compute_pipes.go) and the pipe executors close
	// it, and both run in processes where no operator registry is present -- so
	// a channel named only inside `config` would be a channel nothing creates.
	// `outputChannelConfigs` is the one function that reads them, which is why
	// the validator sees them too.
	//
	// **It neither replaces `output_channel` nor contains it.** The two are
	// different containers on different parts of the step, and the built-ins'
	// own shape is the precedent: `clustering` and `anonymize` each write their
	// step's `output_channel` *and* a second channel named in their own config
	// block. See OperatorArgs.Outputs for which is which, and for what
	// declaring both means.
	OutputChannels []OutputChannelConfig `json:"output_channels,omitempty"`
	// Lookups names the document's own `lookup_tables` entries this operator
	// reads, by their `key`. The builder resolves each one to the loaded table
	// and hands them over on OperatorArgs.Lookups, which is OutputChannels' move
	// on the other field operators are denied: `lookupTableManager` stays out of
	// OperatorEnv and the operator names no table its own step did not.
	//
	// **Declaring one is what makes it load, and that is this field's first
	// job.** SelectActiveLookupTable prunes `lookup_tables` to the entries some
	// step references and runs in the *starter*, where no operator registry
	// exists, so a table nothing references is never loaded. Without this list a
	// site operator's reference would be invisible to that pass, and the table
	// it needs would be pruned away -- a failure whose cause is two processes
	// from its symptom.
	//
	// **Bare keys rather than objects**, because a lookup reference *is* its
	// key: that is how `map_record`'s lookup columns, `anonymize`, `shuffling`
	// and `clustering` each name one. An output channel reference carries a name
	// and a channel spec name and is an object for that reason; this carries one
	// fact and is a string.
	Lookups []string `json:"lookups,omitempty"`
	// Config is the site's own configuration, verbatim. JetStore does not decode
	// it, validate it or know its schema; it reaches the site's factory as
	// json.RawMessage for the factory to unmarshal into whatever type it likes.
	Config json.RawMessage `json:"config,omitempty"`
}

// This type is to provide conditional TransformationSpec
// such that the host TransformationSpec has fields overriden
// based on the condition.
// When is the condition to evaluate, if true then apply the Then spec.
// Note: when Then.Type is not empty, replace the host TransformationSpec altogether.
type ConditionalTransformationSpec struct {
	Comment string             `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	When    ExpressionNode     `json:"when"`
	Then    TransformationSpec `json:"then"`
}

// MapRecordSpec configuration for map_record transformation
// FileMappingTableName is the name of the file_mapping table to use for the mapping.
// The file_mapping table specification is optional. When present, columns transformations
// are created from the file_mapping table entries.
// Note: When output_channel.class_name is provided, the first 3 columns of the output record
// are `jets:key,rdf:type,jets:source_period_sequence` and if rdf:type is null after the mapping,
// the default value specified by output_channel.class_name is used.
// OnError policy values shared by the operators that report record-level
// failures (map_record, jetrules, ollama).
const (
	OnErrorPassThrough = "pass_through"
	OnErrorDrop        = "drop"
	OnErrorFail        = "fail"
)

// OnError specifies what to do with a record whose column transformation
// failed: pass_through (default, the record is sent to the output), drop,
// or fail. fail_on_error is the legacy spelling of on_error: fail and is
// honoured when on_error is not set.
// MaxErrorCount caps the number of errors reported to the log and the
// error channel, default 20. Errors are logged even when no error_channel
// is configured.
type MapRecordSpec struct {
	Comment              string               `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	FileMappingTableName string               `json:"file_mapping_table_name,omitempty"`
	ErrorChannel         *OutputChannelConfig `json:"error_channel,omitzero"`
	OnError              string               `json:"on_error,omitempty"`
	MaxErrorCount        int                  `json:"max_error_count,omitzero"`
	FailOnError          bool                 `json:"fail_on_error,omitzero"`
	IsDebug              bool                 `json:"is_debug,omitzero"`
	// CalculateSpanOf names an output column, by its canonical name, whose
	// dates the step tracks: the days from the earliest to the latest value
	// over the records it maps are the run's input span, shown on Pipeline
	// Status (input_span.go).
	CalculateSpanOf string `json:"calculate_span_of,omitempty"`
	// RetainWindow keeps only the records whose date column falls within a
	// window around the file's date, $DATE_FILE_KEY, and drops the rest,
	// counting them by reason (retain_window.go).
	RetainWindow *RetainWindowSpec `json:"retain_window,omitzero"`
}

// RetainWindowSpec is a map_record step's retain window. Column is an output
// column, by its canonical name. A record is kept when its column carries a
// date from the file date less DaysBeforeFileDate to the file date plus
// DaysAfterFileDate, both inclusive; DaysAfterFileDate defaults to 0. Each day
// count is an int or a string with env var substitution, e.g.
// "${RETAIN_WINDOW_DAYS}", and must be a non-negative integer once
// substituted.
type RetainWindowSpec struct {
	Column             string `json:"column"`
	DaysBeforeFileDate any    `json:"days_before_file_date"`
	DaysAfterFileDate  any    `json:"days_after_file_date,omitzero"`
}

// AnalyzeSpec configuration
// SchemaProvider is used for external configuration, such as date format
// ScrubChars is the list of characters to scrub from the input values.
// DistinctValuesWhenLessThanCount is the threshold to list distinct values.
// PadShortRowsWithNulls indicates to pad short rows with nulls to match row length.
// ColumnNameToken is used to classify columns based on their name.
// Note: ColumnNameToken can be specified in env var ${COLUMN_NAME_TOKEN_JSON} as an
// alternative to the configuration document, to provide more flexibility and avoid
// hardcoding in the configuration document.
// When both present, the configuration document is merged with the env var unless
// the env var ${OVERRIDE_COLUMN_NAME_TOKEN} is set to 1.
// EntityHints provide hints for entity recognition.
// RegexTokens specify regex patterns to identify classification tokens.
// LookupTokens specify lookup tables to identify classification tokens.
// KeywordTokens specify keywords to identify classification tokens.
// FunctionTokens specify functions to identify classification tokens.
type AnalyzeSpec struct {
	Comment                         string               `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	SchemaProvider                  string               `json:"schema_provider,omitempty"`
	ScrubChars                      string               `json:"scrub_chars,omitempty"`
	DistinctValuesWhenLessThanCount int                  `json:"distinct_values_when_less_than_count,omitzero"`
	PadShortRowsWithNulls           bool                 `json:"pad_short_rows_with_nulls,omitzero"`
	ColumnNameToken                 *ColumnNameTokenNode `json:"column_name_token,omitempty"`
	EntityHints                     []*EntityHint        `json:"entity_hints,omitempty"`
	RegexTokens                     []RegexNode          `json:"regex_tokens,omitempty"`
	LookupTokens                    []LookupTokenNode    `json:"lookup_tokens,omitempty"`
	KeywordTokens                   []KeywordTokenNode   `json:"keyword_tokens,omitempty"`
	FunctionTokens                  []FunctionTokenNode  `json:"function_tokens,omitempty"`
}

// ColumnNameTokenNode specifies the classification by column name match
// Name: correspond to the name of the output column where the classification
// token is stored
// Lookup: list of ColumnNameLookupNode to match the column names to the
// classification token.
type ColumnNameTokenNode struct {
	Comment string                  `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Name    string                  `json:"name"`
	Lookup  []*ColumnNameLookupNode `json:"lookup,omitempty"`
}

// ColumnNameLookupNode specifies the column name to classification token
// Name: classification token name
// ColumnNames: list of column names that map to the classification token
// ColumnPos: list of column positions (0 based) that map to the classification token
// ColumnNameFragments: list of column name fragments, if a column name contains
// any of the fragments, it maps to the classification token.
// ColumnNames takes precedence over ColumnPos. Both can be empty if ColumnNameFragments is used.
type ColumnNameLookupNode struct {
	Comment             string   `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Name                string   `json:"name"`
	ColumnNames         []string `json:"column_names,omitempty"`
	ColumnPos           []int    `json:"column_pos,omitempty"`
	ColumnNameFragments []string `json:"column_name_fragments,omitempty"`
}

// Defines the identification and handling of bad rows
// Currently only used for input_row channel
// BadRowsStepId: step id in stage location to output bad rows
// The input row is considered a bad row when any of WhenCriteria applies
// then the row is sent to bad row channel and remove from the input rows.
type BadRowsSpec struct {
	Comment       string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	BadRowsStepId string `json:"bad_rows_step_id,omitempty"`
	// WhenCriteria  []BadRowsCriteria `json:"when_criteria,omitempty"`
}

type InputChannelConfig struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// Type range: memory (default), input, stage, generator
	// Format: csv, headerless_csv, etc.
	// ReadBatchSize: nbr of rows to read per record (format: parquet)
	// Compression: none, snappy, gzip, zip (parquet: always snappy)
	// DetectEncoding: Detect file encoding (limited) for text file format
	// DetectCrAsEol: Detect if \r is used as eol (format: csv,headerless_csv)
	// DiscardFileHeaders: no reader reads it; declared columns stand with or without it (see SchemaProviderSpec).
	// EolByte: Byte to use as eol (format: csv,headerless_csv)
	// MultiColumnsInput: Indicate that input file must have multiple columns,
	// this is used to detect if the wrong delimiter is used (csv,headerless_csv)
	// Note: SchemaProvider, Compression, Format for Type input are provided via
	// ComputePipesCommonArgs.SourcesConfig (ie input_registry table).
	// BadRowsConfig: Specify how to handle bad rows.
	// HasGroupedRows indicates that the channel contains grouped rows,
	// most likely from the group_by or merge operator.
	// Note: The input_row channel (main input) will be cast to the
	// rdf type specified by the domain class of the main input source.
	// NbrNodesAny and NbrRowsAny are used for Type = "generator" to specify the number
	// of nodes and rows to generate, they can be int or string (with env var substitution).
	// SourceObjectType names the source_config object type whose staged deliveries a
	// stage channel reads with lookback_periods. When the run's client declares that
	// object type cumulative (source_config.is_cumulative), the read keeps only the
	// latest delivery across the lookback rather than every delivery. Empty: every
	// delivery is read. Env vars are substituted. See cumulative_source.go.
	// LatestSessionOnly, for a stage channel read through file_key: keep, in each
	// period folder of the read, only the latest session whose run completed, and
	// skip the other session folders (duplicates and sessions mapped before a model
	// change). For a feed with one delivery per period only. See latest_session.go.
	FileConfig
	Type                 string               `json:"type,omitempty"`
	Name                 string               `json:"name"`
	SchemaProvider       string               `json:"schema_provider,omitempty"`
	ReadSessionId        string               `json:"read_session_id,omitempty"`
	ReadStepId           string               `json:"read_step_id,omitempty"`
	ReadPartitionId      string               `json:"read_partition_id,omitempty"`
	SamplingRate         int                  `json:"sampling_rate,omitzero"`
	SamplingMaxCount     int                  `json:"sampling_max_count,omitzero"`
	HasGroupedRows       bool                 `json:"has_grouped_rows,omitzero"`
	SourceObjectType     string               `json:"source_object_type,omitempty"`
	LatestSessionOnly    bool                 `json:"latest_session_only,omitzero"`
	MergeChannels        []InputChannelConfig `json:"merge_channels,omitempty"`
	NbrNodesAny          any                  `json:"nbr_nodes,omitzero"`
	NbrRowsAny           any                  `json:"nbr_rows,omitzero"`
	InputColumns         []string             `json:"input_columns,omitempty"` // Type input: see input_columns.go
	schemaProviderConfig *SchemaProviderSpec
}
type OutputChannelConfig struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// Type range: memory (default), stage, output, sql
	// Name: output channel name, required (must exist in the channels section of the config document)
	// Format: file format, range values: csv, headerless_csv, fixed_width.
	// NbrRowsInRecord: nbr of rows in record (applicable to format: parquet)
	// Compression: none, snappy (default). Does not apply to parquet format (always snappy).
	// UseInputParquetSchema to use the same schema as the input file.
	// Must have save_parquet_schema = true in the cpipes first input_channel.
	// UseOriginalHeaders to use the original headers that came with the input
	// file (csv only) rather than the headers JetStore processes with. JetStore
	// needs unique header names during processing, so when an input file carries
	// duplicate headers they are uniquefied and the originals are kept aside for
	// the final pipeline output. Applies to Type output and to the Type stage
	// channels leading to an output channel: for delimited files the header line
	// is written on the first partition only (see PutHeadersOnFirstPartition in
	// FileConfig), so the merge operator can concatenate the part files with the
	// s3 multipart copy without rewriting them — the first stage part file then
	// carries the header line of the final output file. When an output channel
	// sets both UseOriginalHeaders and PutHeadersOnFirstPartition, the preceding
	// stage channels leading to it must also set both to get the expected
	// outcome (enforced by ValidatePipeSpecConfig).
	// OutputLocation: jetstore_s3_schema_events, jetstore_s3_input, jetstore_s3_output (default), or custom location.
	// When OutputLocation is jetstore_s3_input it will also write to the input bucket.
	// When using jetstore_s3_input and jetstore_s3_schema_events you must specify
	// WriteStepId to specify the step id in stage location to output the file.
	// When OutputLocation uses a custom location, it replaces KeyPrefix and FileName.
	// OutputLocation must ends with "/" if we want to use default file name
	// (i.e. OutputLocation does not include the file name).
	// Note: refactoring using FileConfig.FileKey is synonym to OutputLocation
	// KeyPrefix is optional, default to $PATH_FILE_KEY.
	// Use $CURRENT_PARTITION_LABEL in KeyPrefix and FileName to substitute with
	// current partition label.
	// Other available env substitution (this is not comprehensive list, any defined env var can be used):
	// $FILE_KEY main input file key.
	// $SESSIONID current session id.
	// ${REQUEST_ID} current request id.
	// $PROCESS_NAME current process name.
	// $PATH_FILE_KEY file key path portion.
	// $NAME_FILE_KEY file key file name portion (empty when in part files mode).
	// $SHARD_ID current node id.
	// $JETS_PARTITION_LABEL current node partition label.
	FileConfig
	Type                  string `json:"type,omitempty"`
	Name                  string `json:"name,omitempty"`
	UseOriginalHeaders    bool   `json:"use_original_headers,omitzero"`     // Type stage,output — see doc block above
	UseInputParquetSchema bool   `json:"use_input_parquet_schema,omitzero"` // Type stage,output
	SchemaProvider        string `json:"schema_provider,omitempty"`         // Type stage,output, alt to Format
	WriteStepId           string `json:"write_step_id,omitempty"`           // Type stage
	OutputTableKey        string `json:"output_table_key,omitempty"`        // Type sql
	FileKey2              string `json:"output_location,omitempty"`         // Type output
	SpecName              string `json:"channel_spec_name,omitempty"`
}

// Note: refactoring using FileConfig.FileKey is synonym to OutputLocation
func (r OutputChannelConfig) OutputLocation() string {
	if len(r.FileKey2) > 0 {
		return r.FileKey2
	}
	return r.FileKey
}
func (r *OutputChannelConfig) SetOutputLocation(s string) {
	r.FileKey2 = s
}

type PathSubstitution struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Replace string `json:"replace"`
	With    string `json:"with"`
}

type DataSchemaSpec struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Columns string `json:"column"`
	RdfType string `json:"rdf_type,omitempty"`
}

type EntityHint struct {
	Comment            string   `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Entity             string   `json:"entity"`
	NameFragments      []string `json:"column_name_fragments,omitempty"`
	ExclusionFragments []string `json:"exclusion_fragments,omitempty"`
}

type RegexNode struct {
	Comment          string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Name             string `json:"name"`
	Rexpr            string `json:"re,omitempty"`
	UseScrubbedValue bool   `json:"use_scrubbed_value,omitzero"`
}

// To identify value made of multiple tokens
// for example, full name. The value is split on
// spaces and punctuation characters and single
// character words are removed.
// Name: the name of the feature (ie output column name)
// Tokens: each splitted value must match at least one token
type MultiTokensNode struct {
	Comment   string   `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Name      string   `json:"name"`
	NbrTokens int      `json:"nbr_tokens"`
	Tokens    []string `json:"tokens"`
	tokenMap  map[string]bool
}

// Matching values using a lookup table.
// Typically values in lookup table does not have spaces.
// MultiTokensMatch: Matching composite values, separated by space(s)
type LookupTokenNode struct {
	Comment          string            `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Name             string            `json:"lookup_name"`
	KeyRe            string            `json:"key_re,omitempty"`
	Tokens           []string          `json:"tokens,omitempty"`
	MultiTokensMatch []MultiTokensNode `json:"multi_tokens_match,omitempty"`
}

type KeywordTokenNode struct {
	Comment  string   `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Name     string   `json:"name"`
	Keywords []string `json:"keywords,omitempty"`
}

// Type: parse_date, parse_double, parse_text
// MinMaxDateFormat: Date parser, Type: parse_date
// ParseDateArguments: for Type: parse_date
// Large_Double: for Type: parse_double
type FunctionTokenNode struct {
	Comment         string         `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Type            string         `json:"type"`
	ParseDateConfig *ParseDateSpec `json:"parse_date_config,omitzero"`
	LargeDouble     *float64       `json:"large_double,omitzero"`
}

// ParseDateSpec configuration for parse_date function token
// DateFormatToken: output column name for listing up to 3 formats used in file.
// OtherDateFormatToken: output column name to put the count of other format used in file.
// DateSamplingMaxCount: nbr of samples to use for determining the date format.
// DateFormats: list of date formats to use for parsing the date.
// OtherDateFormats: list of other date formats to use for parsing the date
// when DateFormatToken does not match (which are undesirable formats).
// DateFormatLookup: lookup table to use for date format parsing, with the following columns:
//   - lookup_key: the key to match in the lookup table as int (column position in the channel)
//   - lookup_values: the column name in the lookup table that contains the columns's date format.
//
// DateFormatLookup is alternative to DateFormats and OtherDateFormats, when provided it is used instead of DateFormats and OtherDateFormats.
// NullDates: list of date values to consider as null.
// MinMaxDateFormat: format used in output report for min/max dates.
// ParseDateArguments: list of parse date function token spec.
// UseJetstoreParser: when true it will use only the jetstore date parser.
// Identify top date format matches, up to 3. The first match must account
// for 75% of total date matches.
// Identify other date matches, each must match 98% of total date matches.
type ParseDateSpec struct {
	Comment              string                `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	DateFormatToken      string                `json:"date_format_token,omitempty"`
	OtherDateFormatToken string                `json:"other_date_format_token,omitempty"`
	DateSamplingMaxCount int                   `json:"sampling_max_count,omitzero"`
	DateFormatLookup     *DateFormatLookupSpec `json:"date_format_lookup,omitempty"`
	NullDates            []string              `json:"null_dates,omitempty"`
	DateFormats          [][]string            `json:"date_formats,omitempty"`
	OtherDateFormats     [][]string            `json:"other_date_formats,omitempty"`
	MinMaxDateFormat     string                `json:"minmax_date_format,omitempty"`
	ParseDateArguments   []ParseDateFTSpec     `json:"parse_date_args,omitempty"`
	UseJetstoreParser    bool                  `json:"use_jetstore_date_parser,omitzero"`
}
type DateFormatLookupSpec struct {
	Comment                  string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	LookupName               string `json:"lookup_name,omitempty"`
	DataClassificationColumn string `json:"data_classification_column,omitempty"`
	LookupKeyColumn          string `json:"lookup_key_column,omitempty"`
	DateFormatColumn         string `json:"date_format_column,omitempty"`
}

// The date format is using a reference date of
// Mon Jan 2 15:04:05 MST 2006 (see https://pkg.go.dev/time#Layout)
// Will use DateFormat when provided, otherwise take the format from
// the Schema Provider when avail. Will default to DefaultDateFormat
// or will use the jetstore date parser if no default provided or
// if UseJetstoreParser is true.
// year_less_than and year_greater_than is an additional condition
// to the match result.
type ParseDateFTSpec struct {
	Comment         string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Token           string `json:"token"`
	YearLessThan    int    `json:"year_less_than,omitzero"`
	YearGreaterThan int    `json:"year_greater_than,omitzero"`
}

// top_pct correspond the top percentile of the data,
// ie, retain the distinct values that correspond to
//
//	totalCount * top_pct / 100
//
// where totalCount is all the count of value for the column.
// If top_pct then all distinct alues are retained.
// top_rank correspond to the percentage of the distinct
// values to retain. That is:
//
//	nbrDistinctValues * top_rank / 100
//
// where nbrDistinctValues is the number of distinct values
// for the column. Note that the distinct values are by descending
// frequence of occurence.
type HighFreqSpec struct {
	Comment       string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Name          string `json:"name"`
	KeyRe         string `json:"key_re,omitempty"`
	TopPercentile int    `json:"top_pct,omitzero"`
	TopRank       int    `json:"top_rank,omitzero"`
	re            *regexp.Regexp
}

// DeviceWriterType range: csv_writer, parquet_writer, fixed_width_writer
// JetsPartitionKey used by partition_writer as the default value for jet_partition
// use $JETS_PARTITION_LABEL for current node input partition
// When StreamDataOut is true, data is stream to s3 rather than written locally
// and then copied to s3. Useful for large files that would exceed local storage capacity.
type PartitionWriterSpec struct {
	Comment          string  `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	DeviceWriterType string  `json:"device_writer_type,omitempty"`
	JetsPartitionKey *string `json:"jets_partition_key,omitzero"`
	PartitionSize    int     `json:"partition_size,omitzero"`
	SamplingRate     int     `json:"sampling_rate,omitzero"`
	SamplingMaxCount int     `json:"sampling_max_count,omitzero"`
	StreamDataOut    bool    `json:"stream_data_out,omitzero"`
}

type ColumnFileSpec struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// OutputLocation: custom file key.
	// Bucket is bucket or empty for jetstore one.
	// Delimiter: rune delimiter to use for output file.
	Bucket         string `json:"bucket,omitempty"`
	OutputLocation string `json:"output_location,omitempty"`
	SchemaProvider string `json:"schema_provider,omitempty"`
	Delimiter      rune   `json:"delimiter,omitzero"`
}

// Mode: Specify mode of action: de-identification, anonymization (default)
// - de-identification: mask the data (not reversible);
// - anonymization: replace the data with hashed value (reversible using crosswalk file).
// LookupName is name of lookup table containing the file metadata from analyze operator.
// AnonymizeType is column name in lookup table that specifiy how to anonymize (value: date, text).
// KeyPrefix is column name of lookup table to use as prefix of the anonymized value or
// key mapping  for de-identification lookup table.
// DeidFunctions is map of KeyPrefix value to function name for de-identification.
// DeidLookups is map of KeyPrefix value to lookup table name for substitution values
// for de-identification.
// InputDateLayout is the format for parsing the input date (incoming data) when specified.
// DateFormatsColumn is column name of the lookup table having the list of date format (optional).
// OutputDateLayout is the format to use for anonymized date, will be set at 1st of the month of
// the original date (anonymization) or to XXX when de-identification.
// KeyDateLayout is the format to use in the key mapping file (crosswalk file) for anonymization.
// DefaultInvalidDate is a placeholder to use as the anonymized date when the input date
// (the date to anonymize) is not valid. If unspecified, the input value is used unchanged
// as the output value.
// DefaultInvalidDate must be a valid date in the format YYYY/MM/DD or MM/DD/YYYY
// so it can be parsed using JetStore default date parser. The date will be formatted
// according to KeyDateLayout.
// OutputDateLayout defaults to InputDateLayout.
// KeyDateLayout defaults to OutputDateLayout.
// SchemaProvider is used to:
// - get the DateLayout / KeyDateLayout if not specified here.
// - get CapDobYears / SetDodToJan1 for date anonymization.
// If date format is not specified, the default format for both OutputDateFormat and KeyDateFormat
// is "2006/01/02", ie. yyyy/MM/dd and the rdf.ParseDate() is used to parse the input date.
type AnonymizeSpec struct {
	Comment                     string               `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Mode                        string               `json:"mode,omitempty"`
	LookupName                  string               `json:"lookup_name,omitempty"`
	AnonymizeType               string               `json:"anonymize_type,omitempty"`
	DataClassification          string               `json:"data_classification,omitempty"`
	KeyPrefix                   string               `json:"key_prefix,omitempty"`
	DeidFunctions               map[string]string    `json:"deid_functions,omitempty"`
	DeidLookups                 map[string]string    `json:"deid_lookups,omitempty"`
	InputDateLayout             string               `json:"input_date_layout,omitempty"`
	DateFormatsColumn           string               `json:"date_formats_column,omitempty"`
	OutputDateLayout            string               `json:"output_date_layout,omitempty"`
	KeyDateLayout               string               `json:"key_date_layout,omitempty"`
	DefaultInvalidDate          string               `json:"default_invalid_date,omitempty"`
	SchemaProvider              string               `json:"schema_provider,omitempty"`
	AdjustFieldWidthOnFW        bool                 `json:"adjust_field_width_on_fixed_width_file,omitzero"`
	OmitPrefixOnFW              bool                 `json:"omit_prefix_on_fixed_width_file,omitzero"`
	AnonymizedColumnsOutputFile *ColumnFileSpec      `json:"anonymized_columns_output_file,omitzero"`
	KeysOutputChannel           *OutputChannelConfig `json:"keys_output_channel,omitzero"`
}

type DistinctSpec struct {
	Comment    string   `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	DistinctOn []string `json:"distinct_on,omitempty"`
}

type ShufflingSpec struct {
	Comment               string            `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	MaxInputSampleSize    int               `json:"max_input_sample_size,omitzero"`
	OutputSampleSize      int               `json:"output_sample_size,omitzero"`
	PadShortRowsWithNulls bool              `json:"pad_short_rows_with_nulls,omitzero"`
	FilterColumns         *FilterColumnSpec `json:"filter_columns,omitzero"`
}

// FilterColumnSpec specify how to filter columns in the input rows before shuffling
// LookupName is the name of the lookup table containing the column metadata, produced by the analyze operator.
// ColumnName is the name of the column of the lookup table containing the column name to use on the output rows.
// LookupColumn is the name of the column in the lookup table containing column name of the metadata table to filter on.
// RetainOnValues is the list of values in the lookup table for LookupColumn to retain, only rows with those values are retained.
type FilterColumnSpec struct {
	Comment        string   `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	LookupName     string   `json:"lookup_name,omitempty"`
	ColumnName     string   `json:"column_name,omitempty"`
	LookupColumn   string   `json:"lookup_column,omitempty"`
	RetainOnValues []string `json:"retain_on_values,omitempty"`
}

// Specify either domain_key, group_by_name, group_by_pos or group_by_count.
// group_by_count has priority over other mode of grouping.
// group_by_name wins when both group_by_name and group_by_pos are specified.
// domain_key use the domain key info to compute the composite key
// At least one must be specified.
type GroupBySpec struct {
	Comment      string   `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	GroupByName  []string `json:"group_by_name,omitempty"`
	GroupByPos   []int    `json:"group_by_pos,omitempty"`
	GroupByCount int      `json:"group_by_count,omitzero"`
	DomainKey    string   `json:"domain_key,omitempty"`
	IsDebug      bool     `json:"is_debug,omitzero"`
}

type MergeSpec struct {
	Comment      string         `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	IsDebug      bool           `json:"is_debug,omitzero"`
	MainGroupBy  GroupBySpec    `json:"main_group_by"`
	MergeGroupBy []*GroupBySpec `json:"merge_group_by,omitempty"`
}

// Filter row base on:
//   - when criteria, if provided,
//   - max output count, if provided.
//
// RowLengthStrict: when true, will enforce that input row length
// matches the schema length, otherwise they are filtered.
type FilterSpec struct {
	Comment         string          `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	RowLengthStrict bool            `json:"row_length_strict,omitzero"`
	When            *ExpressionNode `json:"when,omitzero"`
	MaxOutputCount  int             `json:"max_output_records,omitzero"`
}

// Sort using composite key
// sort_by column names making the composite key
// domain_key use the domain key info to compute the composite key
type SortSpec struct {
	Comment      string   `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	DomainKey    string   `json:"domain_key,omitempty"`
	SortByColumn []string `json:"sort_by,omitempty"`
	IsDebug      bool     `json:"is_debug,omitzero"`
}

// JetrulesSpec configuration
// ProcessName (required) names, after env substitution, a rule sequence or else a rule set (main rule file); the start refuses none or neither.
// UseJetRulesNative names the C++ engine, the only one; set or not, it is used.
// UseJetRulesGo asked for the Go engine, retired in October 2026: true is refused
// when the pipeline starts (validateNoGoEngine), false is accepted.
// InputRdfType is the rdf type (class name) of the input records.
// MaxInputCount is the max nbr of input records to process.
// PoolSize is the nbr of worker pool size.
// MaxReteSessionsSaved is the max nbr of rete sessions to save in err table.
// CurrentSourcePeriod is the source period key to use for this process.
// CurrentSourcePeriodDate is the source period date  (aka file period date)
// to use this process.
// CurrentSourcePeriodType is the source period type (day, week or, month)
// to use for this process.
// RuleConfig provide additional configuration for jetrules processing.
// MetadataInputSources provide the list of csv sources to load as metadata
// input sources for jetrules processing.
// IsDebug when true enable debug mode for jetrules processing.
// MaxLooping overrides the value in the jetrules metastore.
// OutputChannels specify the output channels to write the extracted entities from JetRules
// ErrorChannel specify the channel to write the errors and exported triples from JetRules processing.
type JetrulesSpec struct {
	Comment                 string                `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	ProcessName             string                `json:"process_name,omitempty"`
	UseJetRulesNative       bool                  `json:"use_jet_rules_native,omitzero"`
	UseJetRulesGo           bool                  `json:"use_jet_rules_go,omitzero"`
	InputRdfType            string                `json:"input_rdf_type,omitempty"`
	MaxInputCount           int                   `json:"max_input_count,omitzero"`
	PoolSize                int                   `json:"pool_size,omitzero"`
	MaxReteSessionsSaved    int                   `json:"max_rete_sessions_saved,omitzero"`
	MaxLooping              int                   `json:"max_looping,omitzero"`
	CurrentSourcePeriod     int                   `json:"current_source_period,omitzero"`
	CurrentSourcePeriodDate string                `json:"current_source_period_date,omitempty"`
	CurrentSourcePeriodType string                `json:"current_source_period_type,omitempty"`
	RuleConfig              []map[string]any      `json:"rule_config,omitempty"`
	MetadataInputSources    []CsvSourceSpec       `json:"metadata_input_sources,omitempty"`
	IsDebug                 bool                  `json:"is_debug,omitzero"`
	OutputChannels          []OutputChannelConfig `json:"output_channels,omitempty"`
	// OnError specifies what to do when a record bundle fails rule execution
	// (ExecuteRules error, max-loop reached, or jets:exception): pass_through
	// (default, the session data is still extracted), drop (the bundle's
	// output is discarded), or fail (the pipeline is aborted).
	// MaxErrorCount caps the number of errors reported to the log and the
	// error channel, default 20. Errors are logged even when no error_channel
	// is configured.
	OnError       string               `json:"on_error,omitempty"`
	MaxErrorCount int                  `json:"max_error_count,omitzero"`
	ErrorChannel  *OutputChannelConfig `json:"error_channel,omitzero"`
	// OptimizerStatistics counts the rule optimizer's statistics (jets/optstats)
	// over the step's sessions: after each rule set of each session, the graph the
	// rule set ended with, for the predicates and constants of its antecedents.
	// Each node writes one partial file under its session's stage folder,
	// <stage>/process_name=<process>/session_id=<session>/optimizer_statistics/,
	// when its sessions are done; the run_reports function
	// merge_optimizer_statistics merges them into the workspace. Off by default,
	// and free when off: nothing is loaded, allocated or counted. It is for a
	// statistics process run on demand, not for every production run.
	OptimizerStatistics bool `json:"optimizer_statistics,omitzero"`
}

// PromptTemplateSpec is a named prompt template, defined at the ComputePipesConfig level
// so a template can be shared by several steps and pipes.
// Key is the name used by OllamaSpec.PromptTemplateName.
// Template is the prompt text, see OllamaSpec for the placeholder syntax.
// SystemPrompt and ResponseFormat are defaults for the operator using this template,
// the operator's own settings take precedence when both are provided.
type PromptTemplateSpec struct {
	Comment        string          `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Key            string          `json:"key"`
	Template       string          `json:"template"`
	SystemPrompt   string          `json:"system_prompt,omitempty"`
	ResponseFormat json.RawMessage `json:"response_format,omitempty"`
}

// TextTemplateSpec is a named text template document, declared at the
// ComputePipesConfig level so that a document can be shared by several steps and
// pipes -- which is PromptTemplateSpec's argument for the same indirection, and
// the reason this element copies that shape rather than paralleling it.
//
// Key is the name used by RenderSpec.TemplateName. The rest is the document:
// Width is the column each paragraph is wrapped to, Elements are emitted in
// array order, and Empty is what the document says when no element said
// anything. The notation is implemented in jets/agentic/template; RenderSpec is its only consumer here.
//
// **The array is `text_templates` rather than `templates`, and the word is doing
// work.** `prompt_templates` is the only other template array in this
// configuration and it is qualified; a bare `templates` would be the sole
// unqualified one, and it is the one that collides with the *configuration*
// templates (`tools/cpipes_contract/templates/`). The operator renders; what it
// applies is a text template.
//
// **The document fields are copied from template.Spec rather than embedded, and
// TestTextTemplateSpecCarriesTheDocument is what keeps the two in step.** The
// engine's Spec decodes strictly (its C1: `wen` written for `when` is a template
// that silently never fires), so it admits no `comment` -- and every element of
// this configuration carries one. Copying buys the comment; the test buys back
// what embedding would have given for free.
type TextTemplateSpec struct {
	Comment  string              `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Key      string              `json:"key"`
	Width    int                 `json:"width"`
	Elements []*template.Element `json:"elements"`
	Empty    string              `json:"empty,omitempty"`
}

// Document is the spec as the template engine's compiler takes it.
func (s *TextTemplateSpec) Document() *template.Spec {
	if s == nil {
		return nil
	}
	return &template.Spec{
		Key:      s.Key,
		Width:    s.Width,
		Elements: s.Elements,
		Empty:    s.Empty,
	}
}

// RenderSpec configuration for the render transformation operator.
// The operator renders one text template per input record and augments that
// record *in place*, so the input and output channels must share the same
// ChannelSpec; this is validated when the operator is built.
//
// TemplateName names an entry of ComputePipesConfig.TextTemplates (required).
// There is no inline alternative to it -- see resolveRenderTemplate for why.
// InputColumn is the column carrying the serialised entity the template renders
// from, and OutputColumn is where the rendered text is written (both required,
// and they may not be the same column).
// InputEncoding says how InputColumn is serialised: json (the default) or toon.
// It is an override rather than the answer: the encoding is read off the input
// channel's column_encodings entry when there is one, and a disagreement between
// the two is a configuration error.
// RowKeyColumn names a column whose value identifies the record on an error row,
// optional; it is InferCommonSpec.RowKeyColumn's field for the same purpose.
// OnError specifies what to do with a record whose render failed -- because the
// input column is not a document, or because a `require` the template declares
// was not satisfied: pass_through (default, the record is sent on with the
// output column left unwritten), drop, or fail.
// MaxErrorCount caps the number of errors reported to the log and the error
// channel, default 20. Errors are logged even when no error_channel is
// configured.
type RenderSpec struct {
	Comment       string               `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	TemplateName  string               `json:"template_name"`
	InputColumn   string               `json:"input_column"`
	OutputColumn  string               `json:"output_column"`
	InputEncoding string               `json:"input_encoding,omitempty"`
	RowKeyColumn  string               `json:"row_key_column,omitempty"`
	OnError       string               `json:"on_error,omitempty"`
	MaxErrorCount int                  `json:"max_error_count,omitzero"`
	ErrorChannel  *OutputChannelConfig `json:"error_channel,omitzero"`
}

// OllamaSpec configuration for the ollama transformation operator.
// The operator calls the infer server (Ollama) once per input record and augments that
// record *in place* with values extracted from the model response. The input and output
// channels must therefore share the same ChannelSpec, ie be configured with the same
// channel_spec_name; this is validated when the operator is built.
//
// Model is the model tag to use, eg llama3.1:8b (required).
// Api is the ollama api to call: generate (default) or chat.
// PromptTemplate is the prompt template, alternatively PromptTemplateName refers to a
// template of ComputePipesConfig.PromptTemplates. Exactly one of them must be provided.
// The template supports two kinds of placeholders:
//   - $ENV_VAR and ${ENV_VAR} are substituted from the cpipes env when the operator is
//     built (same syntax as the other operators, see the `context` config section);
//   - {{column_name}} is substituted with the record's value for that column. The
//     reserved placeholder {{@record}} expands to the whole record as a json object.
//
// A {{column_name}} that does not match a column of the input channel is a configuration
// error reported when the operator is built.
// SystemPrompt is the system message, optional.
// ResponseFormat is passed to ollama as `format`: the string "json" or a json schema.
// ProvenanceSchemaName names a provenance schema of the workspace,
// provenance/<name>.pv.json, and turns on the per-field provenance check of
// jets/agentic/briefing: the model's answer is checked against the serialised
// entity the prompt was built from, and a field the entity does not support is
// reported on the error channel. It resolves the way prompt_template_name does -
// at build time, so a name nothing matches is a configuration error rather than a
// per-record one, and the named document supplies the response_format the
// operator does not otherwise set. When both are set they must be identical: the
// shape the model is constrained by and the shape the guardrail checks are then
// the same bytes rather than two copies nothing compares.
// Options is passed to ollama as `options`, eg temperature, num_ctx, seed, num_predict.
// KeepAlive is passed to ollama as `keep_alive`, it is how long the model stays resident
// between calls; defaults to 30m since a pipeline calls the model for every record.
// Think is passed to ollama as `think` for reasoning models.
// Server specifies how to reach the infer server, see OllamaServerSpec.
// OutputMapping specifies how to map the response onto the record's columns (required).
// DisableStripCodeFences turns off the removal of markdown code fences around the model
// response before it is parsed as json (they are removed by default).
// PoolSize is the number of concurrent requests to the infer server, default 1.
// NOTE: with PoolSize == 1 the record order is preserved, with PoolSize > 1 it is not.
// RequestTimeoutSec is the timeout of a single request attempt, default 120.
// ConnectTimeoutSec is the connection (and tls handshake) timeout, default 10.
// MaxRetry is the number of retries on timeout, connection error, 429 and 5xx responses,
// default 2 when not specified; set it to 0 to disable the retries.
// RetryWaitSec is the wait before the first retry, doubled on each attempt, default 2.
// MaxInputCount caps the number of records sent to the model (0 means unlimited), it is
// a cost guard: records past the cap are passed through to the output channel unchanged
// rather than filtered out.
// OnError specifies what to do with a record that failed: pass_through (default, the
// record is sent to the output channel unchanged), drop, or fail (interrupt the pipeline).
// MaxErrorCount caps the number of records reported to the error channel, default 50.
// RowKeyColumn is the column identifying the record in the error reports (row_jets_key).
// IsDebug logs the prompt and the response of every record.
// ErrorChannel is the channel where row-level errors are reported, using the
// process_errors channel spec (see the jetrules operator).
type OllamaSpec struct {
	Comment   string            `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Model     string            `json:"model"`
	Api       string            `json:"api,omitempty"`
	Options   map[string]any    `json:"options,omitempty"`
	KeepAlive string            `json:"keep_alive,omitempty"`
	Think     *bool             `json:"think,omitzero"`
	Server    *OllamaServerSpec `json:"server,omitzero"`
	// The backend-agnostic configuration, embedded anonymously so encoding/json
	// field promotion keeps every existing .pc.json parsing unchanged (15a).
	InferCommonSpec
}

// InferCommonSpec is the backend-agnostic configuration of an inference
// operator, shared by the infer plumbing (pipe_transformation_infer.go). It is
// embedded anonymously in each backend's spec (OllamaSpec today), so the wire
// format is unchanged: encoding/json promotes the fields onto the host.
// See the doc block above OllamaSpec for the field-by-field description.
type InferCommonSpec struct {
	// onErrorDefaulted records that OnError was not set by the author and was
	// filled in by applyInferCommonDefaults. Unexported, so it never round-trips
	// through json: it is a fact about the document rather than part of it.
	//
	// It exists because an invisible default should not get to decide whether a
	// stopped infer server takes the pipeline down — see the infer operator's
	// failedRecord.
	onErrorDefaulted       bool
	PromptTemplate         string               `json:"prompt_template,omitempty"`
	PromptTemplateName     string               `json:"prompt_template_name,omitempty"`
	SystemPrompt           string               `json:"system_prompt,omitempty"`
	ResponseFormat         json.RawMessage      `json:"response_format,omitempty"`
	ProvenanceSchemaName   string               `json:"provenance_schema_name,omitempty"`
	OutputMapping          []InferMappingSpec   `json:"output_mapping,omitempty"`
	DisableStripCodeFences bool                 `json:"disable_strip_code_fences,omitzero"`
	PoolSize               int                  `json:"pool_size,omitzero"`
	RequestTimeoutSec      int                  `json:"request_timeout_sec,omitzero"`
	ConnectTimeoutSec      int                  `json:"connect_timeout_sec,omitzero"`
	MaxRetry               *int                 `json:"max_retry,omitzero"`
	RetryWaitSec           int                  `json:"retry_wait_sec,omitzero"`
	MaxInputCount          int                  `json:"max_input_count,omitzero"`
	OnError                string               `json:"on_error,omitempty"`
	MaxErrorCount          int                  `json:"max_error_count,omitzero"`
	RowKeyColumn           string               `json:"row_key_column,omitempty"`
	IsDebug                bool                 `json:"is_debug,omitzero"`
	ErrorChannel           *OutputChannelConfig `json:"error_channel,omitzero"`
}

// OllamaServerSpec specifies how to reach the infer server.
// Url is the base url of the infer server, eg http://my-elb:11434. It is resolved in
// this order: this property (with cpipes env var substitution), then $JETS_INFER_URL from
// the cpipes env, then the JETS_INFER_URL environment variable - which is set on the
// deployed containers when the stack is built with BUILD_INFER_SERVICE.
// Headers are additional request headers, optional.
type OllamaServerSpec struct {
	Comment string            `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Url     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// InferMappingSpec maps one element of the model response to a column of the record.
// Column is the name of the column to set, it must be a column of the channel shared by
// the input and output channels.
// Source specifies what the mapping reads from:
//   - response (default): the model's text, parsed as json when Path is specified;
//   - raw_response: the model's text, verbatim, without parsing;
//   - envelope: a property of the infer server response envelope itself, eg eval_count,
//     prompt_eval_count, total_duration, model;
//   - thinking: the reasoning text, when Think is in use.
//   - model_name: the model name.
//
// Path is a dot notation path into the parsed json, eg summary, codes.0.icd10,
// detail.score - a numeric element indicates the position in an array.
// An empty Path takes the whole value.
// AsRdfType casts the value, see CastToRdfType.
// Default is the value to use when the path is absent or null.
// Required indicates that an absent or null value is a row-level error.
type InferMappingSpec struct {
	Comment   string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Column    string `json:"column"`
	Source    string `json:"source,omitempty"`
	Path      string `json:"path,omitempty"`
	AsRdfType string `json:"as_rdf_type,omitempty"`
	Default   string `json:"default,omitempty"`
	Required  bool   `json:"required,omitzero"`
}

// If is_debug is true, correlation results are forwarded to s3 otherwise
// the correlation_output_channel is only used to specify the intermediate
// channels between the pool manager and the workers.
// MinColumn1NonNilCount is min nbr of column1 distinct values observed
// MinColumn2NonNilCount is min nbr of non nil values of column2 for a worker to report the correlation.
// ClusterDataSubclassification contains data_classification values, when found in a
// cluster all columns member of the cluster get that value as data_subclassification.
type ClusteringSpec struct {
	Comment                      string                  `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	MaxInputCount                int                     `json:"max_input_count,omitzero"`
	MinColumn1NonNilCount        int                     `json:"min_column1_non_null_count,omitzero"`
	MinColumn2NonNilCount        int                     `json:"min_column2_non_null_count,omitzero"`
	TargetColumnsLookup          TargetColumnsLookupSpec `json:"target_columns_lookup"`
	ClusterDataSubclassification []string                `json:"cluster_data_subclassification,omitempty"`
	SoloDataSubclassification    []string                `json:"solo_data_subclassification,omitempty"`
	TransitiveDataClassification []string                `json:"transitive_data_classification,omitempty"`
	IsDebug                      bool                    `json:"is_debug,omitzero"`
	CorrelationOutputChannel     *OutputChannelConfig    `json:"correlation_output_channel,omitzero"`
}

type TargetColumnsLookupSpec struct {
	Comment                     string   `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	LookupName                  string   `json:"lookup_name"`
	DataClassificationColumn    string   `json:"data_classification_column,omitempty"`
	Column1ClassificationValues []string `json:"column1_classification_values,omitempty"`
	Column2ClassificationValues []string `json:"column2_classification_values,omitempty"`
}

type TransformationColumnSpec = pipesmodel.TransformationColumnSpec

type LookupColumnSpec = pipesmodel.LookupColumnSpec

type HashExpression = pipesmodel.HashExpression

type MapExpression = pipesmodel.MapExpression

type ExpressionNode = pipesmodel.ExpressionNode

type CaseExpression = pipesmodel.CaseExpression

// EmbedSpec is the configuration of the embed transformation operator: it renders
// one text per record from the record's columns and calls the infer server's
// embeddings endpoint, putting the resulting vector on the record.
//
// It embeds InferCommonSpec, so the prompt template, the request policy (pool,
// timeouts, retries), the cost guard and the on_error handling are the ollama
// operator's and are described on the doc block above OllamaSpec. Three of the
// promoted fields have no meaning for an embeddings call and are rejected at build
// time rather than silently ignored: system_prompt, response_format and
// disable_strip_code_fences.
//
// Note that PromptTemplate renders the text to embed rather than an instruction to a
// model; the name is the shared plumbing's and is kept so the two operators are
// configured the same way.
//
// Model is the embedding model, required. It must be a model whose /api/show
// capabilities include `embedding` - a generative model refuses the endpoint with a
// message naming a server flag, which is not the actual cause.
// VectorColumn is the column receiving the embedding vector, required. It saves the
// configuration from naming the response path, which is not free to choose: see the
// endpoint note below.
// VectorAsRdfType casts the vector's elements, see CastToRdfType; without it the vector
// is written as json text, which is what a csv or text output channel can carry. Set it
// to double when the consumer wants the numbers.
// Truncate is passed to ollama as `truncate`; the default (true) truncates an input
// longer than the model's context, false makes it a row level error instead.
// Options is passed to ollama as `options`, eg num_ctx.
// KeepAlive is passed to ollama as `keep_alive`, defaults to 30m as ollama's does.
// Server specifies how to reach the infer server, shared with the ollama operator.
// OutputMapping is optional here, unlike on the ollama operator: the vector mapping
// is synthesized from VectorColumn, and any mapping given is applied on top of it -
// the envelope carries `model` and `prompt_eval_count` worth mapping.
//
// The endpoint is /api/embed and is not configurable. The legacy /api/embeddings
// returns the vector alone, with no model name and no token count, so it cannot
// satisfy the operator's model_name and envelope mappings. The two also differ in a
// way that does not announce itself: /api/embed returns an L2 normalised vector and
// the legacy endpoint the raw one, same direction, so a corpus embedded through both
// compares correctly under cosine and wrongly under dot product.
type EmbedSpec struct {
	Comment         string            `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Model           string            `json:"model"`
	VectorColumn    string            `json:"vector_column"`
	VectorAsRdfType string            `json:"vector_as_rdf_type,omitempty"`
	Truncate        *bool             `json:"truncate,omitzero"`
	Options         map[string]any    `json:"options,omitempty"`
	KeepAlive       string            `json:"keep_alive,omitempty"`
	Server          *OllamaServerSpec `json:"server,omitzero"`
	// The backend-agnostic configuration, embedded anonymously so encoding/json
	// field promotion gives the wire shape the ollama operator has (15a).
	InferCommonSpec
}

// VllmSpec is the configuration of the vllm transformation operator: it calls a vLLM
// server's OpenAI-compatible api once per input record and augments that record *in
// place* with values extracted from the model response, exactly as the ollama operator
// does. The input and output channels must therefore share the same ChannelSpec.
//
// It embeds InferCommonSpec, so the prompt template, the response mapping, the request
// policy (pool, timeouts, retries), the cost guard and the on_error handling are the
// ollama operator's and are described on the doc block above OllamaSpec. A .pc.json moves
// between the two operators by changing the type token and the config element; what
// differs is below.
//
// Model is the model the server was started with, required. Unlike ollama there is no
// model lifecycle to configure: a vLLM server serves one model, loaded at startup, so
// there is no keep_alive and a wrong name is a request error rather than a pull.
// Api is the route to call: chat (default, /v1/chat/completions) or completions
// (/v1/completions). SystemPrompt requires chat, the completions api having no message
// roles; asking for both is a build time error rather than a silent fold into the prompt.
// StructuredOutput chooses how the promoted ResponseFormat reaches the server:
//   - json_schema (default) sends it in the OpenAI-compatible `response_format`, named and strict;
//   - guided_json sends the schema in vLLM's own `guided_json` parameter.
//
// The default is json_schema because the pinned vLLM image accepts `guided_json` and
// discards it (applyVllmDefaults says what was measured).
//
// Which one a server accepts is a property of its vLLM version, not of the pipeline,
// which is why this is configurable at all. The promoted ResponseFormat keeps ollama's
// shape either way: the string "json" becomes OpenAI json mode, a schema document is
// constrained decoding. It is *not* passed through as ollama's `format` - guided_json is
// not format, and the translation is done once when the operator is built.
// Options is merged into the request body at the top level rather than nested, because
// that is where the OpenAI api puts sampling parameters: temperature, max_tokens, top_p,
// seed, and vLLM's own extensions such as top_k and repetition_penalty. The keys the
// operator sets itself (model, stream, messages, prompt, guided_json, response_format)
// are refused rather than merged.
// Server specifies how to reach the vLLM server, shared with the ollama operator - note
// that its JETS_INFER_URL fallback names the deployed *Ollama* infer service, which does
// not serve /v1/*, so url is in practice required here.
//
// There is no `think` property: vLLM exposes reasoning through a server-side parser and
// the reasoning text arrives as message.reasoning_content, which the `thinking` mapping
// source reads when the server supplies it.
// InferSpec is the backend-agnostic inference operator. It carries the whole of
// what both backends read, so a document that switches between them states its
// configuration once rather than twice.
//
// It is resolved away before anything else sees it: ResolveInferBackend rewrites a
// `type: infer` step into a `type: ollama` or `type: vllm` one, between
// ApplyAllConditionalTransformationSpec and SynthesizeDefaultErrorChannels. So the
// executors, the error-channel synthesis, the validator and the matrix all keep
// seeing the two operators they already know, and this type adds no dispatch site.
//
// The specialized keys are flat and inert on the backend that does not read them:
// KeepAlive and Think are ollama's, StructuredOutput is vllm's. That is what lets
// one document serve both. An inert key is logged at resolution rather than
// refused, because refusing it would defeat the point of the type.
type InferSpec struct {
	Comment string `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	// Backend names the server this step runs against: "ollama" or "vllm". It may be
	// an env var reference -- "$INFER_BACKEND" is copied from the process environment
	// by shardingInitializeCpipes -- which is the point of the field: the deployment
	// states which server is running and the document does not have to. Empty, or an
	// env var that is unset, means ollama.
	Backend          string            `json:"backend,omitempty"`
	Model            string            `json:"model"`
	Api              string            `json:"api,omitempty"`
	Options          map[string]any    `json:"options,omitempty"`
	Server           *OllamaServerSpec `json:"server,omitzero"`
	KeepAlive        string            `json:"keep_alive,omitempty"`        // ollama only
	Think            *bool             `json:"think,omitzero"`              // ollama only
	StructuredOutput string            `json:"structured_output,omitempty"` // vllm only
	// The backend-agnostic configuration, embedded anonymously exactly as the two
	// concrete operators embed it, so every shared key is the same field rather than
	// a third copy of the same list.
	InferCommonSpec
}

type VllmSpec struct {
	Comment          string            `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Model            string            `json:"model"`
	Api              string            `json:"api,omitempty"`
	StructuredOutput string            `json:"structured_output,omitempty"`
	Options          map[string]any    `json:"options,omitempty"`
	Server           *OllamaServerSpec `json:"server,omitzero"`
	// The backend-agnostic configuration, embedded anonymously so encoding/json
	// field promotion gives the wire shape the ollama operator has (15a).
	InferCommonSpec
}

// ClaimSetSummarySpec configures the claim_set_summary operator
// (pipe_transformation_claim_set_summary.go).
//
// Mode is partial or merge. In a partial mode the operator runs on every node
// of a step whose input is sharded by member, summarises the records it reads
// and emits, once it has read the last, one partial record (the columns of
// claimset.PartialColumns) on its output channel; it forwards no record. In a
// merge mode it runs in a later step on one node, reads every partial of the
// run from its input channel, and writes the delivery's row of
// jetsapi.claim_set_summary; it has no output channel.
//
// Resolved is set by the start of the step, never authored: the feed and the
// delivery the run's summary is for, or why there is none, as a
// claimset.Resolution in JSON. The start resolves them once, from the
// database, so the nodes read neither the profile nor the registrations.
type ClaimSetSummarySpec struct {
	Comment  string          `json:"comment,omitempty"` // free text for the reader; ignored by JetStore
	Mode     string          `json:"mode,omitempty"`
	Resolved json.RawMessage `json:"resolved,omitempty"`
}
