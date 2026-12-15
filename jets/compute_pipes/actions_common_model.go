package compute_pipes

import (
	"log"
	"regexp"
)

// Common functions and types for cp lambda version
// NOTE: SchemaProviders for externally specified schema, are specified
//       in the input_registry table via register_file_key action.
//       The schema providers are put into the ComputePipesConfig.
// Note: SchemaProviderSpec.Key must match the value specified in
//       OutputChannelConfig.SchemaProvider

// Argument to start_cp (start_sharding_cp, start_reducing_cp)
// for starting the cp cluster.
// MainInputRowCount is available in start_reducing_cp as the total
// number of records processed at step id 'reducing00'.
type StartComputePipesArgs struct {
	PipelineExecKey   int                  `json:"pipeline_execution_key"`
	FileKey           string               `json:"file_key,omitempty"`
	SessionId         string               `json:"session_id,omitempty"`
	StepId            *int                 `json:"step_id,omitzero"`
	ClusterInfo       *ClusterShardingInfo `json:"cluster_sharding_info,omitzero"`
	MainInputRowCount int64                `json:"main_input_row_count,omitzero"`
}

// Contains info about the clustersharding. This info
// is determined during the sharding phase in [ShardFileKeys]
// and passed to the StartReducing actions via [StartComputePipesArgs]
type ClusterShardingInfo struct {
	TotalFileSize     int64 `json:"total_file_size"`
	MaxNbrPartitions  int   `json:"max_nbr_partitions"`
	NbrPartitions     int   `json:"nbr_partitions"`
	MultiStepSharding int   `json:"multi_step_sharding"`
}

// Arguments to start cp_node for sharding and reducing
// minimal set of arguments to reduce the size of the json
// to call the lambda functions
type ComputePipesNodeArgs struct {
	NodeId             int    `json:"id"`
	JetsPartitionLabel string `json:"jp,omitempty"`
	PipelineExecKey    int    `json:"pe"`
}

// Common arguments factored out and put into the
// the ComputePipesConfig component
// MergeFile property is to indicate that the pipe
// is at the stage of merging the part files into a single output file.
// This will use a single node since merge_files has a single partition
// to read from (the step_id prior to merge_files writes a single partition).
// Note: Client and Org are the pipeline execution client and org and may
// be different than the client/vendor of the actual data (case using
// stand-in client/org name). In that situation the actual
// client/vendor of the data is specified at run time via the SchemaProviders
// on table input_registry.
type ComputePipesCommonArgs struct {
	CpipesMode            string                     `json:"cpipes_mode,omitempty"`
	Client                string                     `json:"client,omitempty"`
	Org                   string                     `json:"org,omitempty"`
	ObjectType            string                     `json:"object_type,omitempty"`
	FileKey               string                     `json:"file_key,omitempty"`
	SessionId             string                     `json:"session_id,omitempty"`
	MainInputStepId       string                     `json:"read_step_id,omitempty"`
	MergeFiles            bool                       `json:"merge_files"`
	InputSessionId        string                     `json:"input_session_id,omitempty"`
	SourcePeriodKey       int                        `json:"source_period_key"`
	ProcessName           string                     `json:"process_name,omitempty"`
	SourcesConfig         SourcesConfigSpec          `json:"sources_config"`
	DomainKeysSpecByClass map[string]*DomainKeysSpec `json:"domain_keys_by_class,omitempty"`
	PipelineConfigKey     int                        `json:"pipeline_config_key"`
	UserEmail             string                     `json:"user_email,omitempty"`
	// StageFileKeys is the files the nodes of a reducing step read when its main
	// input reads the stage area through file_key, each with its node and channel.
	// Set by the starter (AssignStageFileKeys).
	StageFileKeys []StageFileKey `json:"stage_file_keys,omitempty"`
	// StepIndex is the step's position in the pipeline's list of steps, the
	// sharding step 0, recorded in pipeline_execution_details.cpipes_step_index
	// (step_record.go). Set by both starters; nil in a config an earlier starter
	// wrote, and the node then records none.
	StepIndex *int `json:"step_index,omitempty"`
}

// SourcesConfigSpec contains carry over configuration from
// table source_config. It has provision for multiple input
// sources to be merged via domian keys
type SourcesConfigSpec struct {
	MainInput     *InputSourceSpec   `json:"main_input"`
	MergedInput   []*InputSourceSpec `json:"merged_inputs"`
	InjectedInput []*InputSourceSpec `json:"injected_inputs"`
}

// InputRowColumns: used to save the input_row channel column name in
// table cpipes_execution_status, column input_row_columns_json
// OriginalHeaders are the original headers read from the main input file
type InputRowColumns struct {
	OriginalHeaders []string `json:"original_headers"`
	MainInput       []string `json:"main_input"`
}

// InputColumns correspond to columns in the input files, this
// applies to reducing as well as sharding steps.
// InputColumns is the uniquefied version of OriginalInputColumns
// OriginalInputColumns is the orignal input file columns
// For the case of sharding step, it includes columns from part files key.
// DomainKeys is taken from:
//   - source_config table or main schema provider for source_type = 'file'
//   - domain_keys_registry table or schema_provider / input_source_spec for source_type = 'domain_table'
//
// DomainClass is taken from:
//   - domain_keys_registry table or schema_provider / input_source_spec for source_type = 'domain_table'
//
// Note: for source_type = 'file', DomainClass does not apply, the file needs to be mapped first.
type InputSourceSpec struct {
	OriginalInputColumns []string        `json:"original_input_columns,omitempty"`
	InputColumns         []string        `json:"input_columns,omitempty"`
	DomainClass          string          `json:"domain_class,omitempty"`
	DomainKeys           *DomainKeysSpec `json:"domain_keys_spec,omitempty"`
	// FileHeader is the header of the run's first file, FileHeaderKey, when the
	// sharding start took the main input's columns, or what input_columns selects
	// from, from it (csv, xlsx), or the columns of a parquet main input declaring
	// none: each node compares every other file with it (main_input_file_columns.go).
	FileHeader    []string `json:"file_header,omitempty"`
	FileHeaderKey string   `json:"file_header_key,omitempty"`
}

// FileKeyInfo contains the file key and the info about the file key such as size and the range to read for sharding step.
// The range to read is specified as bytes for text files and nbr of rows with offset for parquet files.
// So for parquet files, if a file is split in 3 shards and reading the second shard would
// be specified as start = 1 (second shard), end = 3 (3 shards).
// 'start' is 0-based since it's an indice while 'end' is 1-based since it's a count.
type FileKeyInfo struct {
	key          string
	size         int
	start        int
	end          int
	fullDownload bool
}

// endsBeforeFileEnd reports whether the byte range of a text file ends before
// the file's last byte, so that its last record is partial and read whole by
// the next range: the csv and fixed-width readers drop it. A range's end is
// inclusive (bytes start to end, as the S3 range request reads them), so the
// file's last range ends at size-1 (assignShardInfo). Until 2026-12-03 a range
// ending before size was taken to end before the file's end, so the last range
// of every split file dropped the file's last record; until 2026-07-07 the last
// range ended at size, and did not.
func (k *FileKeyInfo) endsBeforeFileEnd() bool {
	return k.end > 0 && k.end < k.size-1
}

// Full arguments to cp_node for sharding and reducing
type ComputePipesArgs struct {
	ComputePipesNodeArgs
	ComputePipesCommonArgs
}

// runReportsCommand := []string{
// 	"-processName", processName.(string),
// 	"-sessionId", sessionId.(string),
// 	"-filePath", strings.Replace(fileKey.(string), os.Getenv("JETS_s3_INPUT_PREFIX"), os.Getenv("JETS_s3_OUTPUT_PREFIX"), 1),
// }
// status_update arguments:
// map[string]any
// {
//  "-peKey": peKey,
//  "-status": "completed",
//  "failureDetails": {...}
// }

// Returned by the cp_starter for a cpipes run.
// CpipesMaxConcurrency is passed to step function.
// IsLastReducing is true when StartReducing is the last step.
// NoMoreTask is true when StartReducing turned out to have nothing to do and we're past the last step,
// the step function will go directly to ReportsCommand.
// UseECSReducingTask is true when to use fargate task rather than lambda functions.
// UsePythonReducingTask is true when to use the Python cp_node lambda rather than the Go one.
// It is the input the state machine's Python arm reads: build_cpipes_sm.go guards that arm with
// Condition_IsPresent($.usePythonReducingTask) followed by BooleanEquals, so the json tag carries
// no omitempty -- the key must be on the payload for the arm to be reachable at all, exactly as
// useECSReducingTask is. The two flags are independent and the Python arm is first-match-wins.
// ReportsCommand contains the argument for RunReport
// SuccessUpdate / ErrorUpdate are the arguments for status update.
type ComputePipesRun struct {
	CpipesCommands        any                   `json:"cpipesCommands"`
	CpipesMaxConcurrency  int                   `json:"cpipesMaxConcurrency"`
	StartReducing         StartComputePipesArgs `json:"startReducing"`
	IsLastReducing        bool                  `json:"isLastReducing"`
	NoMoreTask            bool                  `json:"noMoreTask"`
	UseECSReducingTask    bool                  `json:"useECSReducingTask"`
	UsePythonReducingTask bool                  `json:"usePythonReducingTask"`
	ReportsCommand        []string              `json:"reportsCommand"`
	SuccessUpdate         map[string]any        `json:"successUpdate"`
	ErrorUpdate           map[string]any        `json:"errorUpdate"`
}

type FileName struct {
	LocalFileName string
	InFileKeyInfo FileKeyInfo
	// StageColumns, when set, are the columns the file's header line must carry,
	// and StageChannel the channel reading it (stage_columns_check.go).
	StageColumns []string
	StageChannel string
	// ReadChannel, when set, is the channel whose file settings (format,
	// delimiter, compression, encoding, quoting, sampling) read the file: a
	// merge channel's, which only the csv reader reads (the parquet and
	// fixed-width readers refuse one). Unset, the file is the main input's and
	// is read with pipes_config[0].input_channel's settings, and only then are
	// the main input's own columns (part file key components, added input
	// columns) appended to its rows.
	ReadChannel *InputChannelConfig
	// RowsLeft, when positive, is what is left of the node's sampling_max_count
	// when the file is read, and so the most rows the read may keep: a node keeps
	// at most sampling_max_count rows across all its files, the first in file
	// order. Zero, the reading channel's sampling_max_count caps the read. Until
	// 2026-11-29 the count capped each file, and a node reading several files
	// kept up to almost twice it.
	RowsLeft int64
}

// samplingMaxCountOf is the most rows a read of the file may keep, 0 for no
// limit: what is left of the node's count (RowsLeft), else channelCount, the
// reading channel's sampling_max_count.
func (f *FileName) samplingMaxCountOf(channelCount int) int64 {
	if f.RowsLeft > 0 {
		return f.RowsLeft
	}
	return int64(channelCount)
}

type CompiledPartFileComponent struct {
	ColumnName string
	Regex      *regexp.Regexp
}

type ComputePipesContext struct {
	ComputePipesArgs
	CpConfig              *ComputePipesConfig
	FileKeyComponents     map[string]any
	PartFileKeyComponents []CompiledPartFileComponent
	AddionalInputHeaders  []string
	EnvSettings           map[string]any
	JetStoreTempFolder    string
	InputFileKeys         [][]*FileKeyInfo
	JetRules              JetRulesProxy
	// SiteOperators is this deployment's own operators, from WithOperators. Nil
	// in every stock build, and it travels exactly the route JetRules does.
	SiteOperators      map[string]SiteOperatorFactory
	ChResults          *ChannelResults
	MainMergeDone      *chan struct{}
	Done               chan struct{}
	ErrCh              chan error
	FileNamesCh        []chan FileName
	DownloadS3ResultCh chan DownloadS3Result // avoid to modify ChannelResult for now...
	S3DeviceMgr        *S3DeviceManager
	SchemaManager      *SchemaManager
	killSwitch         killSwitch // when the readers stop (actions_kill_switch.go)
	// parquetInputRowColumns are the main input's row columns of a parquet
	// sharding step, written by the read before it hands the first file's schema
	// to StartComputePipes, read by StartComputePipes after (parquet_main_input.go).
	parquetInputRowColumns InputRowColumns
	// parquetFirstFile is the node's first parquet file of the main input and
	// its columns, when the main input declares none; the read checks every
	// other file against it (main_input_file_columns.go).
	parquetFirstFile *parquetFirstFile
}

func (cpCtx *ComputePipesContext) DoneAll(err error) {
	if err != nil {
		log.Printf("ComputePipesContext.DoneAll: terminating with err %v, closing done channel\n", err)
		cpCtx.ErrCh <- err
	}
	// Avoid closing a closed channel
	log.Println("ComputePipesContext.DoneAll: all done")
	select {
	case <-cpCtx.Done:
		log.Println("ComputePipesContext.DoneAll: done channel already closed")
	default:
		close(cpCtx.Done)
	}
	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println("*** ComputePipesContext.DoneAll: exiting")
	}
}
