package compute_pipes

import (
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Compute Pipes main entry point
func init() {
	gob.Register(time.Now())
}

// Function to write transformed row to database
func (cpCtx *ComputePipesContext) StartComputePipes(dbpool *pgxpool.Pool,
	inputSchemaCh <-chan *ParquetSchemaInfo, computePipesInputCh <-chan []any,
	computePipesMergeChs []chan []any) {

	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println("Entering StartComputePipes")
	}

	defer func() {
		// Catch the panic that might be generated downstream
		if r := recover(); r != nil {
			var buf strings.Builder
			buf.WriteString(fmt.Sprintf("StartComputePipes: recovered error: %v\n", r))
			buf.WriteString(string(debug.Stack()))
			cpErr := errors.New(buf.String())
			log.Println(cpErr)
			cpCtx.ErrCh <- cpErr
			close(cpCtx.Done)
			close(cpCtx.ChResults.Copy2DbResultCh)
			close(cpCtx.ChResults.WritePartitionsResultCh)
			close(cpCtx.ChResults.JetrulesWorkerResultCh)
			close(cpCtx.ChResults.ClusteringResultCh)
		}
	}()

	var cpErr, err error
	var channelRegistry *ChannelRegistry
	var outChannel *Channel
	var wt *WriteTableSource
	var table chan ComputePipesResult
	var ctx *BuilderContext
	var inputChannel InputChannelConfig
	var inputRowChSpec *ChannelSpec
	var inputRowChannel *InputChannel
	var inputChannelName string
	var managersWg sync.WaitGroup
	var channelsSpec map[string]*ChannelSpec
	var channelsInUse map[string]*ChannelSpec
	var outputChannels []*OutputChannelConfig
	domainKeysByClass := cpCtx.ComputePipesCommonArgs.DomainKeysSpecByClass

	// Create the LookupTableManager and prepare the lookups async
	lookupManager := NewLookupTableManager(cpCtx.CpConfig.LookupTables, cpCtx.EnvSettings,
		cpCtx.CpConfig.ClusterConfig.IsDebugMode)
	managersWg.Add(1)
	go func() {
		defer managersWg.Done()
		err := lookupManager.PrepareLookupTables(dbpool)
		if err != nil {
			log.Println("error in lookupManager.PrepareLookupTables:", err)
			cpCtx.ErrCh <- err
			close(cpCtx.Done)
		}
	}()

	// Prepare the channel registry
	// ----------------------------
	mainInput := cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput
	mainInputSchemaProvider := cpCtx.SchemaManager.GetSchemaProvider("_main_input_")
	// log.Printf("*** StartComputePipes: mainInput.DomainKeys: %v, mainInput.DomainClass: %v\n", *mainInput.DomainKeys, mainInput.DomainClass)
	inputParquetSchema := mainInputSchemaProvider.ParquetSchema()
	if inputSchemaCh != nil {
		// Get the parquet schema from the channel as it is being extracted from the
		// first input file
		inputParquetSchema = <-inputSchemaCh
		if inputParquetSchema == nil {
			// Got an error, bail out
			goto gotError
		}
		mainInputSchemaProvider.SetParquetSchema(inputParquetSchema)
		// The main input's columns are the read's: it resolved them from this
		// schema, once, before handing the schema over (resolveParquetMainInput,
		// parquet_main_input.go). With none declared they are the first file's
		// columns, then the partfile_key_component columns, then the columns
		// added to input_row, the order the read gives a record its values in and
		// the sharding start appends to declared columns; either way they are made
		// unique, the originals kept. Here they are read, not written.
		//
		// Until 2026-12-13 they were written here, from the schema, while the read
		// went on to the node's next file and read them there: a data race. With
		// none declared, the casts to the domain class had also been built from no
		// columns, before the first file was read, and its first value panicked.
		// Until 2026-12-13 too, the input_row columns came first, which named each
		// group's values with the other's columns.
		irc, ircErr := cpCtx.inputRowColumnsOfSchema(inputParquetSchema)
		if ircErr != nil {
			cpErr = ircErr
			goto gotError
		}
		// Save the input row columns and the parquet schema in the
		// cpipes_execution_status table. The original headers are saved when this
		// node made the columns unique, as before 2026-12-13: when the sharding
		// start made declared columns unique, they are in the main input already
		// (InputSourceSpec.OriginalInputColumns), and are not saved again here.
		//
		// From here on StartComputePipes reads mainInput.InputColumns, as the
		// channels below do; no goroutine writes them once the schema is handed
		// over, so the read of the node's later files shares them safely, and
		// the casts it was given were built from them.
		//

		if cpCtx.NodeId == 0 {
			if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
				log.Println("GOT COLUMNS FROM SCHEMA:", mainInput.InputColumns)
			}
			// Save the columns and parquet schema to db
			inputRowColumnsJson, _ := json.Marshal(irc)
			inputParquetSchemaJson, _ := json.Marshal(inputParquetSchema)

			// Update in cpipes_execution_status
			stmt := `UPDATE jetsapi.cpipes_execution_status SET (input_row_columns_json, input_parquet_schema_json) = ($1, $2) WHERE session_id = $3`
			_, err2 := dbpool.Exec(context.TODO(), stmt, string(inputRowColumnsJson), string(inputParquetSchemaJson), cpCtx.ComputePipesCommonArgs.SessionId)
			if err2 != nil {
				cpErr = fmt.Errorf("error inserting in jetsapi.cpipes_execution_status table: %v", err2)
				goto gotError
			}
		}
	}

	// Collect all the channel that are in use in PipeConfig, looking at PipeConfig.TransformationSpec.OutputChannel
	// Make a lookup of channel spec using the channels config
	channelsSpec = make(map[string]*ChannelSpec)
	// Get the channels in used based on transformation pipe config, prime the channels using the provided channel spec
	channelsInUse = make(map[string]*ChannelSpec)

	for i := range cpCtx.CpConfig.Channels {
		chSpec := &cpCtx.CpConfig.Channels[i]
		if chSpec.Name == "input_row" {
			// Skip this one since this input_row is to indicate columns to add to the input file which is done
			// in start_sharding step
			continue
		}
		if chSpec.SameColumnsAsInput {
			// Use the input row columns
			chSpec.Columns = mainInput.InputColumns
		}
		// Make the lookup of column name to pos
		cm := make(map[string]int, len(chSpec.Columns))
		for j, c := range chSpec.Columns {
			cm[c] = j
		}
		chSpec.SetColumnsMap(&cm)
		channelsSpec[cpCtx.CpConfig.Channels[i].Name] = chSpec
		channelsInUse[cpCtx.CpConfig.Channels[i].Name] = chSpec
	}

	// inputChannel is the first channel in the pipes config, this channel is used to read the input rows
	// The data is loaded into that channel from computePipesInputCh and computePipesMergeChs
	inputChannel = cpCtx.CpConfig.PipesConfig[0].InputChannel
	inputChannelName = inputChannel.Name
	if inputChannelName == "input_row" {
		// case sharding or reducing
		// Setup the input channel for input_row
		headersPosMap := make(map[string]int)
		for i, c := range mainInput.InputColumns {
			headersPosMap[c] = i
		}
		inputRowChSpec = &ChannelSpec{
			Name:           "input_row",
			Columns:        mainInput.InputColumns,
			ClassName:      mainInput.DomainClass,
			DomainKeysInfo: mainInput.DomainKeys,
		}
		inputRowChSpec.SetColumnsMap(&headersPosMap)
		inputRowChannel = &InputChannel{
			Name:           "input_row",
			Channel:        computePipesInputCh,
			Columns:        &headersPosMap,
			DomainKeySpec:  inputRowChSpec.DomainKeysInfo,
			Config:         inputRowChSpec,
			HasGroupedRows: cpCtx.CpConfig.PipesConfig[0].InputChannel.HasGroupedRows,
		}
	}
	if inputRowChSpec != nil {
		channelsSpec[inputRowChSpec.Name] = inputRowChSpec
	}

	// Collect the output channels
	outputChannels = make([]*OutputChannelConfig, 0)
	for i := range cpCtx.CpConfig.PipesConfig {
		for j := range cpCtx.CpConfig.PipesConfig[i].Apply {
			transformationConfig := &cpCtx.CpConfig.PipesConfig[i].Apply[j]
			switch transformationConfig.Type {
			case "anonymize":
				outputChannel := &transformationConfig.OutputChannel
				outputChannels = append(outputChannels, outputChannel)
				outputChannel = transformationConfig.AnonymizeConfig.KeysOutputChannel
				if outputChannel != nil {
					outputChannels = append(outputChannels, outputChannel)
				}
			case "jetrules":
				// Jetrules config overrides the outputChannel
				jetruleConfig := transformationConfig.JetrulesConfig
				if jetruleConfig == nil {
					cpErr = fmt.Errorf("error: jetrules_config is required for transformation of type jetrules in PipesConfig")
					goto gotError
				}
				if len(jetruleConfig.OutputChannels) == 0 {
					cpErr = fmt.Errorf("error: at least one output channel is required in jetrules_config for transformation of type jetrules in PipesConfig")
					goto gotError
				}
				for k := range jetruleConfig.OutputChannels {
					outputChannel := &jetruleConfig.OutputChannels[k]
					outputChannels = append(outputChannels, outputChannel)
				}
			case "clustering":
				outputChannel := &transformationConfig.OutputChannel
				outputChannels = append(outputChannels, outputChannel)
				outputChannel = transformationConfig.ClusteringConfig.CorrelationOutputChannel
				outputChannels = append(outputChannels, outputChannel)
			default:
				// Note the ollama operator falls here: it augments the input record in
				// place, so its output channel shares the input channel's spec. A
				// claim_set_summary merge has none (claimSetSummaryOutputChannels).
				outputChannels = append(outputChannels, claimSetSummaryOutputChannels(transformationConfig)...)
			}
			// The operators that report row level errors write to an error channel, which
			// must be registered here too or it is missing from the channel registry.
			// See errorChannelConfig for the operators concerned.
			errorChannel := errorChannelConfig(transformationConfig)
			if errorChannel != nil && len(errorChannel.Name) > 0 {
				outputChannels = append(outputChannels, errorChannel)
			}
			// A site operator's `site_config.output_channels`, for the same reason and
			// through the same door: the builder resolves them out of this registry and
			// hands them to the factory on OperatorArgs.Outputs, so a channel declared
			// there and not registered here fails the resolution rather than the write.
			// The default: branch above has already taken the step's own output_channel.
			for _, siteChannel := range siteOutputChannelConfigs(transformationConfig) {
				if len(siteChannel.Name) > 0 {
					outputChannels = append(outputChannels, siteChannel)
				}
			}
		}
	}
	// Prepare the channels in use
	for _, outputChannel := range outputChannels {
		spec := channelsSpec[outputChannel.SpecName]
		if spec == nil {
			cpErr = fmt.Errorf("channel spec %s not found in Channel Registry", outputChannel.SpecName)
			goto gotError
		}
		channelsInUse[outputChannel.Name] = spec
	}

	// Use the channelsInUse map to create the Channel Registry
	channelRegistry = &ChannelRegistry{
		InputRowChannel:      inputRowChannel,
		ComputeChannels:      make(map[string]*Channel),
		OutputTableChannels:  make([]string, 0),
		ClosedChannels:       make(map[string]bool),
		DistributionChannels: make(map[string]*[]string),
	}
	for name, spec := range channelsInUse {
		channelRegistry.ComputeChannels[name] = &Channel{
			Name:          name,
			Channel:       make(chan []any),
			Columns:       spec.ColumnsMap(),
			DomainKeySpec: spec.DomainKeysInfo,
			Config:        spec,
		}
		if len(spec.ClassName) > 0 {
			if spec.DomainKeysInfo == nil && domainKeysByClass != nil {
				channelRegistry.ComputeChannels[name].DomainKeySpec = domainKeysByClass[spec.ClassName]
			}
		}
	}

	// Make inputChannelName called input_row to associate it with the channel containing the loaded input rows
	if inputChannelName != "input_row" {
		// Case reducing or sharding with domain table (in stage) as main input
		// Replace the first channel of the pipes and make it the "input_row"
		// Setup the input channel for input_row
		inChannel := channelRegistry.ComputeChannels[inputChannelName]
		if inChannel == nil {
			cpErr = fmt.Errorf("channel %s not found in Channel Registry", inputChannelName)
			goto gotError
		}
		inputRowChannel = &InputChannel{
			Name:           "input_row",
			Channel:        computePipesInputCh,
			Columns:        inChannel.Columns,
			DomainKeySpec:  inChannel.DomainKeySpec,
			Config:         inChannel.Config,
			HasGroupedRows: cpCtx.CpConfig.PipesConfig[0].InputChannel.HasGroupedRows,
		}
		cpCtx.CpConfig.PipesConfig[0].InputChannel.Name = "input_row"
		channelRegistry.InputRowChannel = inputRowChannel
	}

	// Check if we have merge input channels to add
	if len(inputChannel.MergeChannels) > 0 {
		// case merging channels
		// Populate the inputMergeChannels map
		for i := range inputChannel.MergeChannels {
			mergeChName := inputChannel.MergeChannels[i].Name
			// get the channel info from the channel registry
			inChannel := channelRegistry.ComputeChannels[mergeChName]
			if inChannel == nil {
				cpErr = fmt.Errorf("channel %s not found in Channel Registry", mergeChName)
				goto gotError
			}
			inChannel.Channel = computePipesMergeChs[i]
		}
	}
	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println("Compute Pipes channel registry initialized")
		log.Println("Channel Registry:")
		for name, channel := range channelRegistry.ComputeChannels {
			log.Println("  - Channel", name, "with ", len(*channel.Columns), "columns")
		}
	}

	// Built-in error reporting: the synthesised error channels are one per operator,
	// as validateErrorChannels requires, and they share one table writer rather than
	// taking one pooled connection each. Started before the writers so the sink is
	// being fed from the moment the writer's CopyFrom begins reading it.
	startDefaultErrorChannelFanIn(channelRegistry, cpCtx.CpConfig, cpCtx.Done)

	// Prepare the output tables
	for i := range cpCtx.CpConfig.OutputTables {
		tableName := cpCtx.CpConfig.OutputTables[i].Name
		tableName = utils.ReplaceEnvVars(tableName, cpCtx.EnvSettings)
		tableIdentifier, err := SplitTableName(tableName)
		if err != nil {
			cpErr = fmt.Errorf("while splitting table name: %s", err)
			goto gotError
		}
		if len(cpCtx.CpConfig.OutputTables[i].ChannelSpecName) == 0 {
			cpErr = fmt.Errorf("error: invalid Compute Pipes configuration: channel_spec_name missing for Output table %s",
				tableName)
			goto gotError
		}
		outChannel = channelRegistry.ComputeChannels[cpCtx.CpConfig.OutputTables[i].ChannelSpecName]
		if outChannel == nil {
			cpErr = fmt.Errorf("error: invalid Compute Pipes configuration: channel_spec_name '%s' not found for Output table %s",
				cpCtx.CpConfig.OutputTables[i].ChannelSpecName,
				tableName)
			goto gotError
		}
		channelRegistry.OutputTableChannels = append(channelRegistry.OutputTableChannels, cpCtx.CpConfig.OutputTables[i].ChannelSpecName)
		if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
			log.Println("*** Channel for Output Table", tableIdentifier, "is:", outChannel.Name)
		}
		// The DAG edge this writer is: from the channel named by
		// channel_spec_name to the output table, named by its key rather than
		// by tableIdentifier — the table name is env-var substituted and is not
		// unique across the output_tables entries of a config.
		wt = NewWriteTableSource(outChannel.Channel, tableIdentifier, outChannel.Config.Columns,
			cpCtx.CpConfig.OutputTables[i].ChannelSpecName, cpCtx.CpConfig.OutputTables[i].Key,
			cpCtx.CpConfig.OutputTables[i].ChannelSpecName, cpCtx.Done, cpCtx.ErrCh)
		table = make(chan ComputePipesResult, 1)
		cpCtx.ChResults.Copy2DbResultCh <- table
		go wt.WriteTable(dbpool, cpCtx.Done, table)
	}
	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println("Compute Pipes output tables ready")
	}

	ctx = &BuilderContext{
		dbpool:             dbpool,
		peKey:              cpCtx.PipelineExecKey,
		sessionId:          cpCtx.SessionId,
		jetsPartition:      cpCtx.JetsPartitionLabel,
		cpConfig:           cpCtx.CpConfig,
		processName:        cpCtx.ProcessName,
		channelRegistry:    channelRegistry,
		lookupTableManager: lookupManager,
		s3DeviceManager:    cpCtx.S3DeviceMgr,
		schemaManager:      cpCtx.SchemaManager,
		inputParquetSchema: inputParquetSchema,
		jetRules:           cpCtx.JetRules,
		siteOperators:      cpCtx.SiteOperators,
		mainMergeDone:      cpCtx.MainMergeDone,
		done:               cpCtx.Done,
		errCh:              cpCtx.ErrCh,
		chResults:          cpCtx.ChResults,
		env:                cpCtx.EnvSettings,
		nodeId:             cpCtx.NodeId,
	}

	// Start the metric reporting goroutine
	if cpCtx.CpConfig.MetricsConfig != nil && ctx.cpConfig.MetricsConfig.ReportInterval > 0 {
		go func() {
			for {
				time.Sleep(time.Duration(ctx.cpConfig.MetricsConfig.ReportInterval) * time.Second)
				select {
				case <-ctx.done:
					log.Println("Metric Reporting Interrupted")
					return
				default:
					ctx.ReportMetrics()
				}
			}
		}()
	}

	// Wait until the lookup tables are ready
	managersWg.Wait()

	err = ctx.BuildComputeGraph()
	if err != nil {
		cpErr = fmt.Errorf("while building the compute graph: %s", err)
		goto gotError
	}
	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println("*** Calling ctx.BuildComputeGraph() completed")
	}

	// All done!
	close(cpCtx.ChResults.Copy2DbResultCh)
	close(cpCtx.ChResults.WritePartitionsResultCh)
	close(cpCtx.ChResults.JetrulesWorkerResultCh)
	close(cpCtx.ChResults.ClusteringResultCh)
	return

gotError:
	if cpErr != nil {
		log.Println("error in StartComputePipes:", cpErr)
	}
	cpCtx.DoneAll(cpErr)
	close(cpCtx.ChResults.Copy2DbResultCh)
	close(cpCtx.ChResults.WritePartitionsResultCh)
	close(cpCtx.ChResults.JetrulesWorkerResultCh)
	close(cpCtx.ChResults.ClusteringResultCh)
}

func UnmarshalComputePipesConfig(computePipesJson *string) (*ComputePipesConfig, error) {

	// unmarshall the compute graph definition
	var cpConfig ComputePipesConfig
	err := json.Unmarshal([]byte(*computePipesJson), &cpConfig)
	if err != nil {
		return nil, fmt.Errorf("while unmarshaling compute pipes json (ComputePipes): %s", err)
	}

	// validate cluster config
	if cpConfig.ClusterConfig == nil {
		return nil, fmt.Errorf("error: cluster_config is required in compute_pipes_json")
	}
	return &cpConfig, nil
}
