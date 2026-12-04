package compute_pipes

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/jackc/pgx/v5/pgxpool"
)

func (args *StartComputePipesArgs) StartReducingComputePipes(ctx context.Context, dbpool *pgxpool.Pool) (ComputePipesRun, error) {
	var result ComputePipesRun
	var err error
	// validate the args
	if args.FileKey == "" || args.SessionId == "" || args.StepId == nil {
		err = fmt.Errorf("error: missing file_key or session_id or step_id as input args of StartReducingComputePipes (reducing mode)")
		log.Println(err)
		return result, err
	}
	cpipesStartup, err := args.reducingInitializeCpipes(ctx, dbpool)
	if err != nil {
		return result, err
	}

	// Current  stepID, will automatically move to the next step is there is nothing to do on current step
	stepId := *args.StepId

	// Prepare the arguments for RunReports and StatusUpdate
	result.ReportsCommand = []string{
		"-client", cpipesStartup.MainInputSchemaProviderConfig.Client,
		"-processName", cpipesStartup.ProcessName,
		"-sessionId", args.SessionId,
		"-filePath", strings.Replace(args.FileKey, os.Getenv("JETS_s3_INPUT_PREFIX"), os.Getenv("JETS_s3_OUTPUT_PREFIX"), 1),
	}
	result.SuccessUpdate = map[string]any{
		"cpipesMode":     true,
		"cpipesEnv":      cpipesStartup.EnvSettings,
		"-peKey":         strconv.Itoa(args.PipelineExecKey),
		"-status":        "completed",
		"file_key":       args.FileKey,
		"failureDetails": "",
	}
	result.ErrorUpdate = map[string]any{
		"cpipesMode":     true,
		"cpipesEnv":      cpipesStartup.EnvSettings,
		"-peKey":         strconv.Itoa(args.PipelineExecKey),
		"-status":        "failed",
		"file_key":       args.FileKey,
		"failureDetails": "",
	}

	if args.MainInputRowCount == 0 {
		// Get the total input records from the main input source from step id 'reducing00'
		err = dbpool.QueryRow(context.Background(),
			`SELECT sum(input_records_count) 
			  FROM  jetsapi.pipeline_execution_details
				WHERE pipeline_execution_status_key = $1 
				  AND cpipes_step_id = 'reducing00'`,
			args.PipelineExecKey).Scan(&args.MainInputRowCount)
		if err != nil {
			return result, fmt.Errorf("while query sum(input_records_count) on pipeline_execution_details failed: %v", err)
		}
	}

	// Augment cpipesStartup.EnvSettings with cluster info, used in When statements
	log.Printf("Main input row count is %d\n", args.MainInputRowCount)
	cpipesStartup.EnvSettings["multi_step_sharding"] = args.ClusterInfo.MultiStepSharding
	cpipesStartup.EnvSettings["$MULTI_STEP_SHARDING"] = args.ClusterInfo.MultiStepSharding
	cpipesStartup.EnvSettings["total_file_size_bytes"] = args.ClusterInfo.TotalFileSize
	cpipesStartup.EnvSettings["${TOTAL_FILE_SIZE}"] = args.ClusterInfo.TotalFileSize
	cpipesStartup.EnvSettings["total_file_size_gb"] = float64(args.ClusterInfo.TotalFileSize) / 1024 / 1024 / 1024
	cpipesStartup.EnvSettings["${TOTAL_FILE_SIZE_GB}"] = cpipesStartup.EnvSettings["total_file_size_gb"]
	cpipesStartup.EnvSettings["nbr_partitions"] = args.ClusterInfo.NbrPartitions
	cpipesStartup.EnvSettings["$NBR_PARTITIONS"] = args.ClusterInfo.NbrPartitions
	cpipesStartup.EnvSettings["main_input_row_count"] = args.MainInputRowCount
	cpipesStartup.EnvSettings["$MAIN_INPUT_ROW_COUNT"] = args.MainInputRowCount

	// start the stepId, we comeback here with next step if there is nothing to do on current step
startStepId:

	// Validate that there is such stepId
	if stepId >= cpipesStartup.CpConfig.NbrComputePipes() {
		// we're past the last step - most likely there was only a sharding step
		// This is the exit point when we find out there is nothing to do
		result.NoMoreTask = true
		return result, nil
	}
	requestedStepId := stepId
	pipeConfig, stepId, err := cpipesStartup.CpConfig.GetComputePipes(stepId, cpipesStartup.EnvSettings)
	if err != nil {
		return result, fmt.Errorf("while getting compute pipes steps: %v", err)
	}
	// The steps GetComputePipes passed over, for a when that is not realised,
	// are recorded on the run (step_record.go); past the last step, every one
	// from requestedStepId on.
	recordSkippedSteps(ctx, dbpool, args.PipelineExecKey, args.SessionId,
		cpipesStartup.CpConfig.whenFalseEntries(requestedStepId, stepId))
	if pipeConfig == nil {
		// Got past last step, nothing to do
		// The last step must have a when that is not realized.
		result.NoMoreTask = true
		return result, nil
	}

	// Apply all conditional transformation specs
	err = ApplyAllConditionalTransformationSpec(pipeConfig, cpipesStartup.EnvSettings)
	if err != nil {
		return result, fmt.Errorf("while applying conditional transformation spec: %v", err)
	}

	// Resolve the abstract infer operator into the concrete backend the deployment
	// names. After the conditional pass, which may introduce one, and before the
	// error-channel synthesis, which dispatches on the operator type.
	err = ResolveInferBackend(pipeConfig, cpipesStartup.EnvSettings)
	if err != nil {
		return result, fmt.Errorf("while resolving the infer backend: %v", err)
	}

	// Built-in error reporting: give the operators that report row-level failures and
	// name no error channel one of their own, with the shared channel spec and table
	// binding they need. Ahead of both SelectActiveOutputTable and
	// ValidatePipeSpecConfig, which the two startup paths call in opposite orders.
	SynthesizeDefaultErrorChannels(&cpipesStartup.CpConfig, pipeConfig)

	// Validate the PipeSpec.TransformationSpec.OutputChannel configuration
	// also sync the input and output channels with the associated schema provider.
	err = cpipesStartup.ValidatePipeSpecConfig(&cpipesStartup.CpConfig, pipeConfig)
	if err != nil {
		return result, err
	}

	// Refuse a map_record step whose mapping table names a target column its output
	// channel does not have, naming them all (map_record_targets_check.go).
	err = validateMapRecordTargets(ctx, dbpool, &cpipesStartup.CpConfig, pipeConfig, cpipesStartup.EnvSettings, stepId)
	if err != nil {
		return result, err
	}

	// Refuse a step whose document names a bucket that substitution did not reach,
	// here rather than at the write: the write succeeds into a bucket literally
	// named ${SOMETHING} and nothing reports it. After ValidatePipeSpecConfig,
	// which normalises the stage channels onto jetstore_bucket.
	err = ValidateResolvedBuckets(&cpipesStartup.CpConfig, pipeConfig, cpipesStartup.EnvSettings)
	if err != nil {
		return result, err
	}

	// Get the input channel config
	inputChannelConfig := &pipeConfig[0].InputChannel
	inputChannelConfig.schemaProviderConfig = GetSchemaProviderConfigByKey(cpipesStartup.CpConfig.SchemaProviders, inputChannelConfig.SchemaProvider)
	mainInputStepId := inputChannelConfig.ReadStepId
	stepName := cpipesStartup.CpConfig.GetStepName(stepId)
	switch {
	case len(inputChannelConfig.FileKey) > 0:
		// Reading historical data from stage.
		log.Printf("Step %d - %s - is reading historical data from stage with file key %s\n", stepId, stepName, inputChannelConfig.FileKey)

	default:
		log.Printf("Step %d - %s - is reading from previous reducing step with step id %s\n", stepId, stepName, mainInputStepId)
	}

	var partitions []JetsPartitionInfo
	var stageFileKeys []StageFileKey
	if inputChannelConfig.Type == "generator" {
		// Case of generator, we generate the partitions based on the number of concurrent tasks we want to run
		if inputChannelConfig.NbrNodesAny == nil {
			inputChannelConfig.NbrNodesAny = "${NBR_PARTITIONS}"
		}
		nbrNodes, err := utils.ToIntWithEnv(inputChannelConfig.NbrNodesAny, cpipesStartup.EnvSettings)
		if err != nil {
			return result, fmt.Errorf("while evaluating nbr_nodes for generator input channel: %v", err)
		}
		log.Printf("Start Reducing with input channel of type 'generator' with %d nodes", nbrNodes)
		for i := range nbrNodes {
			partitions = append(partitions, JetsPartitionInfo{
				PartitionLabel: fmt.Sprintf("%04dP", i),
			})
		}
	} else if readsStageByFileKey(inputChannelConfig) {
		// Files of other sessions: re-shard them across this step's nodes rather than
		// run one node per partition label the producers happened to use
		// (stage_file_assignment.go).
		var nbrNodes int
		stageFileKeys, nbrNodes, err = AssignStageFileKeys(ctx, dbpool, inputChannelConfig, cpipesStartup.CpConfig.ClusterConfig,
			pipeConfig[0].Type == "merge_files", args.ClusterInfo.NbrPartitions, cpipesStartup.EnvSettings)
		if err != nil {
			return result, fmt.Errorf("while assigning the stage files of step %d - %s: %v", stepId, stepName, err)
		}
		for i := range nbrNodes {
			partitions = append(partitions, JetsPartitionInfo{
				PartitionLabel: fmt.Sprintf("%04dP", i),
			})
		}
	} else {
		// Check if we need to get the partitions size from s3
		// Root dir of each partition:
		//		<JETS_s3_STAGE_PREFIX>/process_name=QcProcess/session_id=123456789/step_id=reducing01/jets_partition=22p/
		partitions, err = cpipesStartup.GetComputePipesPartitions(dbpool, cpipesStartup.ProcessName, args.SessionId, inputChannelConfig)
		if err != nil {
			return result, err
		}
	}

	// Check if there are no partitions for the step, then move to next step,
	// unless the stage was written to and lost (stage_lost_guard.go)
	if len(partitions) == 0 {
		err = checkEmptyStageNotLost(ctx, dbpool, cpipesStartup.ProcessName, args.SessionId,
			inputChannelConfig, stepId, stepName)
		if err != nil {
			log.Println(args.SessionId, err)
			return result, err
		}
		log.Println("WARNING: no partitions found during start reducing for step", stepId, "moving on to next step")
		recordSkippedSteps(ctx, dbpool, args.PipelineExecKey, args.SessionId,
			[]string{cpipesStartup.CpConfig.skippedStepEntry(stepId, SkipEmptyStage)})
		stepId += 1
		goto startStepId
	}

	log.Printf("%s Start StepId %d - %s - Read from: %s, file key: %s",
		args.SessionId, stepId, stepName, mainInputStepId, args.FileKey)

	// Identify the output tables for this step
	outputTables, err := SelectActiveOutputTable(cpipesStartup.CpConfig.OutputTables, pipeConfig)
	if err != nil {
		return result, fmt.Errorf("while calling SelectActiveOutputTable for stepId %d: %v", stepId, err)
	}

	// Check if have a merge_files operator
	isMergeFiles := false
	// Check and validate if we're on a merge_files step
	if pipeConfig[0].Type == "merge_files" {
		isMergeFiles = true
		// perform validation
		if len(partitions) != 1 {
			return result,
				fmt.Errorf("error: last step of type 'merge_files' requires a single partition, currently has %d partitons",
					len(partitions))
		}
	}

	// A claim_set_summary merge writes the whole delivery's summary, so its step runs on one
	// node; the operator's feed and delivery are resolved once here, for every node.
	if err := firstError(validateClaimSetSummaryNodes(pipeConfig, len(partitions), stepName), resolveClaimSetSummaries(ctx, dbpool, args.PipelineExecKey, pipeConfig)); err != nil {
		return result, err
	}

	// Check if at last step
	isLastReducing := false
	if stepId == cpipesStartup.CpConfig.NbrComputePipes()-1 {
		isLastReducing = true
	}

	// Make the reducing pipeline config
	// Note that S3WorkerPoolSize is set to the  value set at the ClusterSpec
	// with a default of max(len(partitions), 20)
	clusterSpec := &ClusterSpec{
		ShardingInfo:          args.ClusterInfo,
		DefaultMaxConcurrency: cpipesStartup.CpConfig.ClusterConfig.DefaultMaxConcurrency,
		S3WorkerPoolSize:      cpipesStartup.CpConfig.ClusterConfig.S3WorkerPoolSize,
		IsDebugMode:           cpipesStartup.CpConfig.ClusterConfig.IsDebugMode,
		// The node's time limit on a Lambda (actions_kill_switch.go).
		KillSwitchMin: cpipesStartup.CpConfig.ClusterConfig.KillSwitchMin,
	}
	if clusterSpec.S3WorkerPoolSize == 0 {
		clusterSpec.S3WorkerPoolSize = min(len(partitions), 20)
	}

	// Determine if using ecs tasks for this stepId
	result.UseECSReducingTask, err = cpipesStartup.EvalUseEcsTask(stepId)
	if err != nil {
		return result, fmt.Errorf("while calling UseECSReducingTask: %v", err)
	}
	if !result.UseECSReducingTask {
		warnKillSwitchMin(args.SessionId, stepId, clusterSpec.KillSwitchMin)
	}

	// Determine if using the Python cp_node for this stepId.
	// This is the only live call site: the sharding starter's ECS sibling below is commented out,
	// and a generator step cannot run in sharding mode anyway (ShardFileKeys refuses one), so the
	// corpus's step 0 is the Go worker's by construction rather than by this choice.
	result.UsePythonReducingTask, err = cpipesStartup.EvalUsePythonNode(stepId)
	if err != nil {
		return result, fmt.Errorf("while calling UsePythonReducingTask: %v", err)
	}

	// Set the nbr of concurrent map tasks
	result.CpipesMaxConcurrency = GetMaxConcurrency(len(partitions), cpipesStartup.CpConfig.ClusterConfig.DefaultMaxConcurrency)

	// Get the input columns from Pipes Config, from the first pipes channel
	inputChannel := inputChannelConfig.Name
	if inputChannel == "input_row" {
		// Validate we have input columns
		if len(cpipesStartup.InputColumns) == 0 {
			return result, fmt.Errorf("error: expecting main input column names from input_row_columns_json")
		}
	} else {
		// Get the columns from the channel spec
		chSpec := cpipesStartup.CpConfig.GetChannelSpec(inputChannel)
		if chSpec != nil {
			cpipesStartup.InputColumns = chSpec.Columns
		}
		if !isMergeFiles && len(cpipesStartup.InputColumns) == 0 {
			return result, fmt.Errorf("error: cpipes config is missing channel config for input %s", inputChannel)
		}
	}

	lookupTables, err := SelectActiveLookupTable(cpipesStartup.CpConfig.LookupTables, pipeConfig)
	if err != nil {
		return result, err
	}

	mainInputSchemaProvider := cpipesStartup.MainInputSchemaProviderConfig
	cpReducingConfig := &ComputePipesConfig{
		CommonRuntimeArgs: &ComputePipesCommonArgs{
			CpipesMode:      "reducing",
			Client:          mainInputSchemaProvider.Client,
			Org:             mainInputSchemaProvider.Vendor,
			ObjectType:      mainInputSchemaProvider.ObjectType,
			FileKey:         args.FileKey,
			SessionId:       args.SessionId,
			MainInputStepId: mainInputStepId,
			MergeFiles:      isMergeFiles,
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
			StageFileKeys:         stageFileKeys,
			StepIndex:             &stepId,
		},
		ClusterConfig: clusterSpec,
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
	reducingConfigJson, err := json.Marshal(cpReducingConfig)
	if err != nil {
		return result, err
	}

	// avoid to serialize twice some constructs
	cpipesStartup.MainInputSchemaProviderConfig.ParquetSchema = nil
	cpipesStartup.MainInputSchemaProviderConfig = nil
	cpipesStartup.EnvSettings = nil
	cpipesStartup.InputColumns = nil
	cpipesStartup.InputColumnsOriginal = nil
	cpipesStartupJson, err := json.Marshal(cpipesStartup)
	if err != nil {
		return result, err
	}
	// Update entry in cpipes_execution_status with reducing config json
	stmt := "UPDATE jetsapi.cpipes_execution_status SET (cpipes_config_json, cpipes_startup_json) = ($1, $2) WHERE session_id = $3"
	_, err2 := dbpool.Exec(ctx, stmt, string(reducingConfigJson), string(cpipesStartupJson), args.SessionId)
	if err2 != nil {
		return result, fmt.Errorf("error inserting in jetsapi.cpipes_execution_status table (reducing): %v", err2)
	}

	// Check if this is the last iteration of reducing
	result.IsLastReducing = isLastReducing
	if !isLastReducing {
		// next iteration
		nextStepId := stepId + 1
		result.StartReducing = StartComputePipesArgs{
			PipelineExecKey:   args.PipelineExecKey,
			FileKey:           args.FileKey,
			MainInputRowCount: args.MainInputRowCount,
			ClusterInfo:       args.ClusterInfo,
			SessionId:         args.SessionId,
			StepId:            &nextStepId,
		}
	}

	// Build CpipesReducingCommands
	log.Printf("%s Got %d partitions, use_ecs_tasks: %v", args.SessionId, len(partitions), result.UseECSReducingTask)
	if result.UseECSReducingTask {
		// Using ecs tasks for reducing, cpipesCommands must be of type [][]string
		cpipesCommands := make([][]string, len(partitions))
		template, err := json.Marshal(ComputePipesNodeArgs{
			NodeId:             123456789,
			JetsPartitionLabel: "__LABEL__",
			PipelineExecKey:    args.PipelineExecKey,
		})
		if err != nil {
			return result, err
		}
		templateStr := string(template)
		for i := range cpipesCommands {
			value := strings.Replace(templateStr, "123456789", strconv.Itoa(i), 1)
			cpipesCommands[i] = []string{
				strings.Replace(value, "__LABEL__", partitions[i].PartitionLabel, 1),
			}
		}
		result.CpipesCommands = cpipesCommands
	} else {
		// Using lambda functions for reducing, cpipesCommands must be []ComputePipesNodeArgs
		cpipesCommands := make([]ComputePipesNodeArgs, len(partitions))
		for i := range cpipesCommands {
			cpipesCommands[i] = ComputePipesNodeArgs{
				NodeId:             i,
				JetsPartitionLabel: partitions[i].PartitionLabel,
				PipelineExecKey:    args.PipelineExecKey,
			}
		}
		result.CpipesCommands = cpipesCommands
	}
	// // WHEN Using Distributed Map:
	// // write to location: stage_prefix/cpipesCommands/session_id/shardingCommands.json
	// stagePrefix := os.Getenv("JETS_s3_STAGE_PREFIX")
	// if stagePrefix == "" {
	// 	return result, fmt.Errorf("error: missing env var JETS_s3_STAGE_PREFIX in deployment")
	// }
	// // write to location: stage_prefix/cpipesCommands/session_id/reducingXCommands.json
	// // the result would carry that key, a field ComputePipesRun no longer has (CpipesCommandsS3Key, removed 2026-11-28)
	// // Copy the cpipesCommands to S3 as a json file
	// // (as json, with awsi.UploadToS3: WriteCpipesArgsToS3, which did, was removed unused)

	return result, nil
}
