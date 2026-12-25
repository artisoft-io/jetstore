package compute_pipes

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"os"
	"strconv"
	"strings"

	"github.com/artisoft-io/jetstore/jets/schema"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/jackc/pgx/v5/pgxpool"
)

func (args *StartComputePipesArgs) StartShardingComputePipes(ctx context.Context,
	dbpool *pgxpool.Pool) (ComputePipesRun, *SchemaProviderSpec, error) {

	var result ComputePipesRun
	var mainInputSchemaProvider *SchemaProviderSpec

	// validate the args
	if args.FileKey == "" || args.SessionId == "" {
		err := fmt.Errorf("error: missing file_key or session_id as input args of StartComputePipes (sharding mode)")
		log.Println(err)
		return result, nil, err
	}

	// check the session is not already used
	// ---------------------------------------
	isInUse, err := schema.IsSessionExists(dbpool, args.SessionId)
	if err != nil {
		err = fmt.Errorf("while verifying is the session is in use: %v", err)
		log.Println(err)
		return result, nil, err
	}
	if isInUse {
		return result, nil, fmt.Errorf("error: the session id is already used")
	}

	cpipesStartup, err := args.shardingInitializeCpipes(ctx, dbpool)
	if err != nil {
		if cpipesStartup != nil {
			mainInputSchemaProvider = cpipesStartup.MainInputSchemaProviderConfig
		}
		// Need to return mainInputSchemaProvider here to send failure notification
		return result, mainInputSchemaProvider, err
	}
	mainInputSchemaProvider = cpipesStartup.MainInputSchemaProviderConfig

	result.ReportsCommand = []string{
		"-client", mainInputSchemaProvider.Client,
		"-processName", cpipesStartup.ProcessName,
		"-sessionId", args.SessionId,
		"-filePath", strings.Replace(args.FileKey, os.Getenv("JETS_s3_INPUT_PREFIX"), os.Getenv("JETS_s3_OUTPUT_PREFIX"), 1),
	}
	result.SuccessUpdate = map[string]any{
		"-peKey":         strconv.Itoa(args.PipelineExecKey),
		"-status":        "completed",
		"cpipesMode":     true,
		"cpipesEnv":      cpipesStartup.EnvSettings,
		"file_key":       args.FileKey,
		"failureDetails": "",
	}
	result.ErrorUpdate = map[string]any{
		"-peKey":         strconv.Itoa(args.PipelineExecKey),
		"-status":        "failed",
		"cpipesMode":     true,
		"cpipesEnv":      cpipesStartup.EnvSettings,
		"file_key":       args.FileKey,
		"failureDetails": "",
	}

	var note string
	if cpipesStartup.IsMergeFileOnly {
		note = " (merge file only pipeline)"
	}
	log.Printf("%s Start StepId %d - %s - file key: %s%s",
		args.SessionId, 0, cpipesStartup.CpConfig.GetStepName(0), args.FileKey, note)
	b, _ := json.Marshal(*mainInputSchemaProvider)
	log.Printf("*** Main Input Schema Provider:%s\n", string(b))

	// Shard the input file keys, determine the number of shards and associated configuration,
	// and select the step that runs
	pipeConfig, stepId, shardResult, err := selectShardingStep(&cpipesStartup.CpConfig, cpipesStartup.EnvSettings,
		mainInputSchemaProvider, func(ic InputChannelConfig) (ShardFileKeyResult, error) {
			return ShardFileKeys(ctx, dbpool, args.FileKey, args.SessionId, ic,
				&cpipesStartup.CpConfig, cpipesStartup.IsMergeFileOnly, mainInputSchemaProvider)
		})
	if err != nil {
		return result, mainInputSchemaProvider, err
	}
	if shardResult.clusterSpec.S3WorkerPoolSize == 0 {
		shardResult.clusterSpec.S3WorkerPoolSize = min(shardResult.clusterShardingInfo.NbrPartitions, 20)
	}
	log.Printf("%s SHARDING using %d nodes for total size %.4f gb (%d bytes)", args.SessionId, shardResult.nbrShardingNodes,
		float64(cpipesStartup.EnvSettings["total_file_size_gb"].(float64)), shardResult.clusterShardingInfo.TotalFileSize)
	if err = shardResult.writeShardRegistry(ctx, dbpool); err != nil {
		return result, mainInputSchemaProvider, err
	}
	// The steps before the one selected were passed over for a when that is
	// not realised: record them on the run (step_record.go).
	recordSkippedSteps(ctx, dbpool, args.PipelineExecKey, args.SessionId,
		cpipesStartup.CpConfig.whenFalseEntries(0, stepId))
	if len(pipeConfig) == 0 {
		return result, mainInputSchemaProvider, fmt.Errorf("error: compute pipes config contains no steps")
	}

	// Apply all conditional transformation specs
	err = ApplyAllConditionalTransformationSpec(pipeConfig, cpipesStartup.EnvSettings)
	if err != nil {
		return result, mainInputSchemaProvider, fmt.Errorf("while applying conditional transformation spec: %v", err)
	}

	// Resolve the abstract infer operator into the concrete backend the deployment
	// names. After the conditional pass, which may introduce one, and before the
	// error-channel synthesis, which dispatches on the operator type.
	err = ResolveInferBackend(pipeConfig, cpipesStartup.EnvSettings)
	if err != nil {
		return result, mainInputSchemaProvider, fmt.Errorf("while resolving the infer backend: %v", err)
	}

	// Built-in error reporting: give the operators that report row-level failures and
	// name no error channel one of their own, with the shared channel spec and table
	// binding they need. Ahead of both SelectActiveOutputTable and
	// ValidatePipeSpecConfig, which the two startup paths call in opposite orders.
	SynthesizeDefaultErrorChannels(&cpipesStartup.CpConfig, pipeConfig)

	// Select the active output tables for this step
	outputTables, err := SelectActiveOutputTable(cpipesStartup.CpConfig.OutputTables, pipeConfig)
	if err != nil {
		return result, mainInputSchemaProvider, fmt.Errorf("while calling SelectActiveOutputTable for stepId %d: %v", stepId, err)
	}
	inputChannelConfig := &pipeConfig[0].InputChannel
	inputChannelConfig.schemaProviderConfig = GetSchemaProviderConfigByKey(cpipesStartup.CpConfig.SchemaProviders, inputChannelConfig.SchemaProvider)
	format := inputChannelConfig.Format

	if !cpipesStartup.IsMergeFileOnly {
		// Check if need to get headers from file or if need to determine the csv delimiter
		// Note: inputChannelConfig is in sync with the mainSchemaProvider
		fetchHeaders := false
		fetchDelimitor := false
		detectEncoding := false
		detectCrAsEol := false
		if len(inputChannelConfig.Encoding) == 0 && inputChannelConfig.DetectEncoding {
			detectEncoding = true
		}
		if (format == "csv" || format == "xlsx") && cpipesStartup.needsFileHeader() {
			fetchHeaders = true
		}
		if strings.HasSuffix(format, "csv") {
			if inputChannelConfig.Delimiter == 0 {
				fetchDelimitor = true
			}
			detectCrAsEol = inputChannelConfig.DetectCrAsEol
		}
		if fetchHeaders || fetchDelimitor || detectEncoding || detectCrAsEol {
			// Get the input columns / column separator from the first file
			sp := mainInputSchemaProvider
			fileInfo, err := FetchHeadersAndDelimiterFromFile(sp.Bucket, shardResult.firstKey, shardResult.firstKeyFileSize, sp.Format,
				sp.Compression, sp.Encoding, sp.Delimiter, sp.MultiColumnsInput, sp.NoQuotes, fetchHeaders, fetchDelimitor,
				detectEncoding, detectCrAsEol, sp.FailOnEmptyColumnName, sp.InputFormatDataJson)
			if err != nil {
				log.Printf("while calling FetchHeadersAndDelimiterFromFile('%s', '%s', '%s', '%s'): %v\n",
					sp.Bucket, shardResult.firstKey, sp.Format, sp.Compression, err)
				return result, mainInputSchemaProvider, err
			}
			if len(fileInfo.Headers) > 0 {
				cpipesStartup.takeFileHeader(fileInfo.Headers, shardResult.firstKey)
			}
			if fileInfo.SepFlag != 0 {
				sp.Delimiter = rune(fileInfo.SepFlag)
				inputChannelConfig.Delimiter = sp.Delimiter
			}
			if len(fileInfo.Encoding) > 0 {
				sp.Encoding = fileInfo.Encoding
				inputChannelConfig.Encoding = fileInfo.Encoding
			}
			if fileInfo.EolByte > 0 {
				sp.EolByte = fileInfo.EolByte
				inputChannelConfig.EolByte = fileInfo.EolByte
			}
		}
		// The format and the encoding are resolved: a pipeline asking for each
		// record's source position is refused here on an input that cannot give it
		spFormat, spEncoding := format, inputChannelConfig.Encoding
		if spFormat == "" {
			spFormat = mainInputSchemaProvider.Format
		}
		if spEncoding == "" {
			spEncoding = mainInputSchemaProvider.Encoding
		}
		if err = checkSourcePositionInput(&cpipesStartup.CpConfig, spFormat, spEncoding); err != nil {
			return result, mainInputSchemaProvider, err
		}
		if mainInputSchemaProvider.OutputEncodingSameAsInput {
			mainInputSchemaProvider.OutputEncoding = mainInputSchemaProvider.Encoding
		}
		// input_columns on csv or xlsx: each column's position in the file (input_columns.go)
		if err = cpipesStartup.selectInputColumnsByName(mainInputSchemaProvider, inputChannelConfig); err != nil {
			return result, mainInputSchemaProvider, err
		}

		// NOTE: At this point we should have the headers of the input file (except potentially for parquet file)
		if len(cpipesStartup.InputColumns) == 0 && len(mainInputSchemaProvider.Headers) > 0 {
			cpipesStartup.InputColumns = mainInputSchemaProvider.Headers
		}
		if len(cpipesStartup.InputColumns) == 0 {
			if !strings.HasPrefix(format, "parquet") {
				return result, mainInputSchemaProvider, fmt.Errorf("configuration error: no header information available for the input file(s)")
			}
		} else {
			// Ensure the input columns are unique, if not make them unique and keep the original in InputColumnsOriginal;
			// a parquet main input's declared columns must be unique (main_input_file_columns.go)
			headersUniquefied := schema.NewHeadersUniquefied(cpipesStartup.InputColumns)
			if err = cpipesStartup.takeUniquefiedColumns(format, headersUniquefied); err != nil {
				return result, mainInputSchemaProvider, err
			}
			cpipesStartup.InputColumns = headersUniquefied.UniqueHeaders

			// Add the headers from the partfile_key_component
			for i := range cpipesStartup.CpConfig.Context {
				if cpipesStartup.CpConfig.Context[i].Type == "partfile_key_component" {
					cpipesStartup.InputColumns = append(cpipesStartup.InputColumns,
						cpipesStartup.CpConfig.Context[i].Key)
				}
			}

			// Add extra headers to input_row if specified in the channels spec
			extraInputColumns := GetAdditionalInputColumns(&cpipesStartup.CpConfig)
			if len(extraInputColumns) > 0 {
				cpipesStartup.InputColumns = append(cpipesStartup.InputColumns, extraInputColumns...)
			}
		}
	}
	// Update output table schema
	for _, outTbl := range cpipesStartup.CpConfig.OutputTables {
		tableName := outTbl.Name
		tableName = utils.ReplaceEnvVars(tableName, cpipesStartup.EnvSettings)
		tableIdentifier, err := SplitTableName(tableName)
		if err != nil {
			return result, mainInputSchemaProvider, fmt.Errorf("while splitting table name: %s", err)
		}
		// log.Println("*** Preparing / Updating Output Table", tableIdentifier)
		// Check if the table is a staging table with the column taken from the input files
		if len(outTbl.Columns) == 0 {
			cspec := outTbl.ChannelSpecName
			for _, channel := range cpipesStartup.CpConfig.Channels {
				if channel.Name == cspec {
					columns := channel.Columns
					if channel.SameColumnsAsInput {
						columns = cpipesStartup.InputColumns
					}
					outTbl.Columns = make([]TableColumnSpec, len(columns))
					for i, colName := range columns {
						outTbl.Columns[i] = TableColumnSpec{
							Name:    colName,
							RdfType: "text",
						}
					}
				}
			}
		}
		err = PrepareOutoutTable(dbpool, tableIdentifier, outTbl)
		if err != nil {
			return result, mainInputSchemaProvider, fmt.Errorf("while preparing output table: %s", err)
		}
	}

	inputRowColumnsJson, err := json.Marshal(InputRowColumns{
		OriginalHeaders: cpipesStartup.InputColumnsOriginal,
		MainInput:       cpipesStartup.InputColumns,
	})
	if err != nil {
		return result, mainInputSchemaProvider, err
	}

	// Set the nbr of concurrent map tasks
	result.CpipesMaxConcurrency = GetMaxConcurrency(shardResult.nbrShardingNodes, shardResult.clusterSpec.MaxConcurrency)

	// //*TODO Determine if using esc tasks for this stepId (sharding step)
	// result.UseECSReducingTask, err = cpipesStartup.EvalUseEcsTask(stepId)
	// if err != nil {
	// 	return result, mainInputSchemaProvider, fmt.Errorf("while calling UseECSReducingTask: %v", err)
	// }
	// //* NOTE see action_start_reducing for task arguments vs lambda arguments

	// Build CpipesShardingCommands, arguments to each nodes
	cpipesCommands := make([]ComputePipesNodeArgs, shardResult.nbrShardingNodes)
	for i := range cpipesCommands {
		cpipesCommands[i] = ComputePipesNodeArgs{
			NodeId:          i,
			PipelineExecKey: args.PipelineExecKey,
		}
	}
	// Using Inline Map:
	result.CpipesCommands = cpipesCommands
	// // WHEN Using Distributed Map:
	// // write to location: stage_prefix/cpipesCommands/session_id/shardingCommands.json
	// stagePrefix := os.Getenv("JETS_s3_STAGE_PREFIX")
	// if stagePrefix == "" {
	// 	return result, mainInputSchemaProvider, fmt.Errorf("error: missing env var JETS_s3_STAGE_PREFIX in deployment")
	// }
	// // the result would carry that key, a field ComputePipesRun no longer has (CpipesCommandsS3Key, removed 2026-11-28)
	// // Copy the cpipesCommands to S3 as a json file
	// // (as json, with awsi.UploadToS3: WriteCpipesArgsToS3, which did, was removed unused)

	// Args for start_reducing_cp lambda
	result.IsLastReducing = cpipesStartup.CpConfig.NbrComputePipes() == stepId+1
	if !result.IsLastReducing {
		nextStepId := stepId + 1
		result.StartReducing = StartComputePipesArgs{
			PipelineExecKey: args.PipelineExecKey,
			FileKey:         args.FileKey,
			SessionId:       args.SessionId,
			StepId:          &nextStepId,
			ClusterInfo:     shardResult.clusterShardingInfo,
		}
	}

	lookupTables, err := SelectActiveLookupTable(cpipesStartup.CpConfig.LookupTables, pipeConfig)
	if err != nil {
		return result, mainInputSchemaProvider, err
	}

	// Validate the pipeConfig, including PipeSpec.TransformationSpec.OutputChannel configuration
	err = firstError(cpipesStartup.ValidatePipeSpecConfig(&cpipesStartup.CpConfig, pipeConfig), validateClaimSetSummaryNodes(pipeConfig, shardResult.nbrShardingNodes, cpipesStartup.CpConfig.GetStepName(stepId)), resolveClaimSetSummaries(ctx, dbpool, args.PipelineExecKey, pipeConfig))
	if err != nil {
		return result, mainInputSchemaProvider, err
	}

	// Refuse a map_record step whose mapping table names a target column its output
	// channel does not have, naming them all, rather than failing on the nodes one
	// column per run. After ValidatePipeSpecConfig, which resolves the output
	// channels' spec names (map_record_targets_check.go).
	err = validateMapRecordTargets(ctx, dbpool, &cpipesStartup.CpConfig, pipeConfig, cpipesStartup.EnvSettings, stepId)
	if err != nil {
		return result, mainInputSchemaProvider, err
	}

	// Refuse a step whose document names a bucket that substitution did not reach,
	// here rather than at the write: the write succeeds into a bucket literally
	// named ${SOMETHING} and nothing reports it. After ValidatePipeSpecConfig,
	// which normalises the stage channels onto jetstore_bucket.
	err = ValidateResolvedBuckets(&cpipesStartup.CpConfig, pipeConfig, cpipesStartup.EnvSettings)
	if err != nil {
		return result, mainInputSchemaProvider, err
	}
	warnKillSwitchMin(args.SessionId, stepId, cpipesStartup.CpConfig.ClusterConfig.KillSwitchMin) // the sharding step's nodes run on a Lambda
	warnLazyQuotesCut(args.SessionId, stepId, inputChannelConfig, shardResult.shardRegistryRows)
	cpShardingConfig := &ComputePipesConfig{
		CommonRuntimeArgs: &ComputePipesCommonArgs{
			CpipesMode:      "sharding",
			Client:          mainInputSchemaProvider.Client,
			Org:             mainInputSchemaProvider.Vendor,
			ObjectType:      mainInputSchemaProvider.ObjectType,
			FileKey:         args.FileKey,
			SessionId:       args.SessionId,
			MainInputStepId: "reducing00", // this is used by name in the code to get the main_input_row_count, beware if changing
			MergeFiles:      cpipesStartup.IsMergeFileOnly,
			InputSessionId:  cpipesStartup.InputSessionId,
			SourcePeriodKey: cpipesStartup.SourcePeriodKey,
			ProcessName:     cpipesStartup.ProcessName,
			SourcesConfig: SourcesConfigSpec{
				MainInput: &InputSourceSpec{
					OriginalInputColumns: cpipesStartup.InputColumnsOriginal,
					InputColumns:         cpipesStartup.InputColumns,
					DomainKeys:           cpipesStartup.MainInputDomainKeysSpec,
					DomainClass:          cpipesStartup.MainInputDomainClass,
				},
			},
			DomainKeysSpecByClass: cpipesStartup.DomainKeysSpecByClass,
			PipelineConfigKey:     cpipesStartup.PipelineConfigKey,
			UserEmail:             cpipesStartup.OperatorEmail,
			StepIndex:             &stepId,
		},
		ClusterConfig: &ClusterSpec{
			ShardingInfo:          shardResult.clusterShardingInfo,
			ShardOffset:           cpipesStartup.CpConfig.ClusterConfig.ShardOffset,
			S3WorkerPoolSize:      shardResult.clusterSpec.S3WorkerPoolSize,
			DefaultMaxConcurrency: shardResult.clusterSpec.MaxConcurrency,
			IsDebugMode:           cpipesStartup.CpConfig.ClusterConfig.IsDebugMode,
			// The node's time limit on a Lambda (actions_kill_switch.go).
			KillSwitchMin: cpipesStartup.CpConfig.ClusterConfig.KillSwitchMin,
		},
		MetricsConfig: cpipesStartup.CpConfig.MetricsConfig,
		OutputTables:  outputTables,
		OutputFiles:   cpipesStartup.CpConfig.OutputFiles,
		LookupTables:  lookupTables,
		Channels:      cpipesStartup.CpConfig.Channels,
		// **Carried because the node resolves a named prompt template, not the
		// startup.** `resolveInferTemplate` looks `prompt_template_name` up in
		// `cpConfig.PromptTemplates` at build time on the node
		// (`pipe_transformation_infer.go`), and this literal is the whole of what a
		// node sees — so omitting it made every named template resolve to nothing.
		// An operator with an inline `prompt_template` was unaffected, which is why
		// this survived until a config used the named form on a live run.
		PromptTemplates: cpipesStartup.CpConfig.PromptTemplates,
		// **Carried for the same reason, one element later.** The render
		// operator resolves `template_name` in `cpConfig.TextTemplates` and
		// compiles the document at build time *on the node*
		// (`resolveRenderTemplate`, `jets/compute_pipes/pipe_transformation_render.go`),
		// so a `text_templates` array that does not reach this literal reaches
		// no operator. The failure would be a build error on a worker in a
		// deployed run, which is the most expensive place in this system to find
		// a configuration bug, and it was named before the operator was written
		// rather than after -- see TestTextTemplatesReachAWorkerNode.
		TextTemplates:   cpipesStartup.CpConfig.TextTemplates,
		Context:         cpipesStartup.CpConfig.Context,
		SchemaProviders: cpipesStartup.CpConfig.SchemaProviders,
		PipesConfig:     pipeConfig,
	}
	// Each node checks the main input's other files against the first file's
	// header (main_input_file_columns.go). A parquet main input with no columns
	// declared: every node takes the columns of the run's first file, read here
	// from its footer, and refuses a file without them (parquet_first_file_columns.go).
	if !cpipesStartup.IsMergeFileOnly && strings.HasPrefix(format, "parquet") && len(cpipesStartup.InputColumns) == 0 {
		columns, err := fetchParquetFirstFileColumns(mainInputSchemaProvider.Bucket, shardResult.firstKey,
			shardResult.firstKeyFileSize)
		if err != nil {
			return result, mainInputSchemaProvider, err
		}
		cpipesStartup.firstFile = &mainInputFirstFile{header: columns, key: shardResult.firstKey}
	}
	if ff := cpipesStartup.firstFile; ff != nil {
		cpShardingConfig.CommonRuntimeArgs.SourcesConfig.MainInput.FileHeader = ff.header
		cpShardingConfig.CommonRuntimeArgs.SourcesConfig.MainInput.FileHeaderKey = ff.key
	}
	shardingConfigJson, err := json.Marshal(cpShardingConfig)
	if err != nil {
		return result, mainInputSchemaProvider, err
	}

	// avoid to serialize twice some constructs
	inputParquetSchemaJson := "{}"
	if mainInputSchemaProvider.ParquetSchema != nil {
		data, err := json.Marshal(mainInputSchemaProvider.ParquetSchema)
		if err != nil {
			return result, mainInputSchemaProvider, err
		}
		inputParquetSchemaJson = string(data)
	}
	mainInputSchemaProvider.ParquetSchema = nil
	cpipesStartup.EnvSettings = nil
	cpipesStartup.InputColumns = nil
	cpipesStartup.InputColumnsOriginal = nil
	cpipesStartupJson, err := json.Marshal(cpipesStartup)
	if err != nil {
		return result, mainInputSchemaProvider, err
	}
	// log.Println("*** shardingConfigJson")
	// log.Println(string(shardingConfigJson))
	// Create entry in cpipes_execution_status
	stmt := `INSERT INTO jetsapi.cpipes_execution_status 
						(pipeline_execution_status_key, session_id, cpipes_config_json, input_parquet_schema_json, 
						 cpipes_startup_json, input_row_columns_json) 
						VALUES ($1, $2, $3, $4, $5, $6)`
	_, err2 := dbpool.Exec(ctx, stmt, args.PipelineExecKey, args.SessionId, string(shardingConfigJson),
		inputParquetSchemaJson, string(cpipesStartupJson), string(inputRowColumnsJson))
	if err2 != nil {
		return result, mainInputSchemaProvider, fmt.Errorf("error inserting in jetsapi.cpipes_execution_status table: %v", err2)
	}

	// Send CPIPES start notification to api gateway (install specific)
	// NOTE 2024-05-13 Added Notification to API Gateway via env var CPIPES_STATUS_NOTIFICATION_ENDPOINT or
	// CPIPES_STATUS_NOTIFICATION_ENDPOINT_JSON
	apiEndpoint := os.Getenv("CPIPES_STATUS_NOTIFICATION_ENDPOINT")
	var apiEndpointJson string
	override := mainInputSchemaProvider.NotifyApiGatewayOverride
	switch {
	case override == "no_notifications" || override == "failure_only" || override == "completion_and_failure_only":
		log.Printf("%s CPIPES_STATUS_NOTIFICATION: skipping start notification to API Gateway as notify_api_gateway_override is set to '%s' in the schema provider\n",
			args.SessionId, override)
		apiEndpoint = ""
		apiEndpointJson = ""
	case len(mainInputSchemaProvider.NotificationRoutingOverridesJson) > 0:
		apiEndpointJson = mainInputSchemaProvider.NotificationRoutingOverridesJson
	default:
		apiEndpointJson = os.Getenv("CPIPES_STATUS_NOTIFICATION_ENDPOINT_JSON")
	}
	if apiEndpoint != "" || apiEndpointJson != "" {
		customFileKeys := make([]string, 0)
		ck := os.Getenv("CPIPES_CUSTOM_FILE_KEY_NOTIFICATION")
		if len(ck) > 0 {
			customFileKeys = strings.Split(ck, ",")
		}
		var notificationTemplate string
		if mainInputSchemaProvider.NotificationTemplatesOverrides != nil {
			notificationTemplate = mainInputSchemaProvider.NotificationTemplatesOverrides["CPIPES_START_NOTIFICATION_JSON"]
		}
		if len(notificationTemplate) == 0 {
			notificationTemplate = os.Getenv("CPIPES_START_NOTIFICATION_JSON")
		}
		// ignore returned err
		utils.DoNotifyApiGateway(args.FileKey, apiEndpoint, apiEndpointJson,
			notificationTemplate, customFileKeys, "", mainInputSchemaProvider.Env)
	}

	return result, mainInputSchemaProvider, nil
}

// setClusterShardingEnv sets the variables a when reads about the sharding of the
// main input (GetComputePipes): its size, its number of partitions and whether
// it is sharded in several steps.
func setClusterShardingEnv(env map[string]any, info *ClusterShardingInfo) {
	env["multi_step_sharding"] = info.MultiStepSharding
	env["$MULTI_STEP_SHARDING"] = info.MultiStepSharding
	env["total_file_size_bytes"] = info.TotalFileSize
	env["${TOTAL_FILE_SIZE}"] = info.TotalFileSize
	env["total_file_size_gb"] = float64(info.TotalFileSize) / 1024 / 1024 / 1024
	env["${TOTAL_FILE_SIZE_GB}"] = env["total_file_size_gb"]
	env["nbr_partitions"] = info.NbrPartitions
	env["$NBR_PARTITIONS"] = info.NbrPartitions
}

// selectShardingStep plans the sharding of the main input with plan and selects
// the step that runs, so that the step planned is the step that runs.
//
// The plan reads the selected step's input channel (its files, format and
// compression), and a step's when may read the sizes the plan finds
// (setClusterShardingEnv), so the sizes cannot be set before a step is planned.
// The step is first selected with the sizes at 0, as not yet known, and
// planned; then selected again with the sizes found. When that selects another
// step, the other step is planned and selected again with its sizes, and the
// selection must then hold: a step whose input's sizes select another step,
// and the reverse, is a configuration error. Until 2026-11-29 the first plan
// was kept whatever the second selection, so a when reading the sizes could run
// one step with the shards planned for another.
//
// env is reset to what it held on entry before each selection, so it ends with
// the sizes of the plan returned and the addl_env of the step that runs only.
func selectShardingStep(cpConfig *ComputePipesConfig, env map[string]any, mainSp *SchemaProviderSpec,
	plan func(ic InputChannelConfig) (ShardFileKeyResult, error)) (pipeConfig []PipeSpec, stepId int,
	shardResult ShardFileKeyResult, err error) {
	entryEnv := maps.Clone(env)
	resetEnv := func(info *ClusterShardingInfo) {
		clear(env)
		maps.Copy(env, entryEnv)
		setClusterShardingEnv(env, info)
	}
	resetEnv(&ClusterShardingInfo{})
	plannedPipes, plannedId, err := cpConfig.GetComputePipes(0, env)
	if err != nil {
		err = fmt.Errorf("while peeking on compute pipes step 0: %v", err)
		return
	}
	firstId := plannedId
	for attempt := 0; ; attempt++ {
		if len(plannedPipes) == 0 {
			err = fmt.Errorf("error: no sharding step is selected to plan the sharding of the input (step %d of %d)",
				plannedId, cpConfig.NbrComputePipes())
			return
		}
		ic := plannedPipes[0].InputChannel
		ic.schemaProviderConfig = mainSp
		shardResult, err = plan(ic)
		if err != nil {
			return
		}
		// Select with the cluster info, used in When statements
		resetEnv(shardResult.clusterShardingInfo)
		pipeConfig, stepId, err = cpConfig.GetComputePipes(0, env)
		if err != nil {
			err = fmt.Errorf("while getting compute pipes steps: %v", err)
			return
		}
		if stepId == plannedId || len(pipeConfig) == 0 {
			return
		}
		if attempt > 0 {
			err = fmt.Errorf("configuration error: the when of the sharding steps does not settle: the sizes of "+
				"the input of step %q select step %q, and those of the input of step %q select step %q, "+
				"so no step can be planned with its own input", cpConfig.GetStepName(firstId),
				cpConfig.GetStepName(plannedId), cpConfig.GetStepName(plannedId), cpConfig.GetStepName(stepId))
			return
		}
		log.Printf("Sharding planned for step %q selects step %q: planning step %q",
			cpConfig.GetStepName(plannedId), cpConfig.GetStepName(stepId), cpConfig.GetStepName(stepId))
		firstId = plannedId
		plannedPipes, plannedId = pipeConfig, stepId
	}
}
