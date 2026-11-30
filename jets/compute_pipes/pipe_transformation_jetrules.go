package compute_pipes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"

	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/artisoft-io/jetstore/jets/utils/jcsv"
	"github.com/artisoft-io/jetstore/jets/workspace"
	"github.com/jackc/pgx/v5"
)

// Jetrules operator. Execute rules for each record group (bundle) recieved from input chan

type JetrulesTransformationPipe struct {
	cpConfig       *ComputePipesConfig
	source         *InputChannel
	ruleEngine     JetRuleEngine
	jrPoolManager  *JrPoolManager
	errorOutputCh  *OutputChannel
	outputChannels []*JetrulesOutputChan
	builderContext *BuilderContext
	spec           *TransformationSpec
	env            map[string]any
	doneCh         chan struct{}
}

type JrSpecialColumnEncoding struct {
	Config            *ColumnEncodingSpec
	ExcludeProperties map[string]bool
}
type JetrulesOutputChan struct {
	ClassName         string
	JrColumnEncodings map[string]*JrSpecialColumnEncoding
	ColumnEvaluators  []TransformationColumnEvaluator
	OutputCh          *OutputChannel
}

// Implementing interface PipeTransformationEvaluator
// Each call to Apply, the input correspond to a rdf session on which to Apply the jetrules
// see jetrules_pool_worker.go for worker implementation
func (ctx *JetrulesTransformationPipe) Apply(input *[]any) error {
	if input == nil {
		return fmt.Errorf("error: unexpected null input arg in JetrulesTransformationPipe")
	}
	// Send out the input to the worker pool
	select {
	case ctx.jrPoolManager.WorkersTaskCh <- *input:
	case <-ctx.doneCh:
		log.Println("JetrulesTransformationPipe interrupted")
	}
	return nil
}

func (ctx *JetrulesTransformationPipe) Done() error {
	return nil
}

func (ctx *JetrulesTransformationPipe) Finally() {
	if ctx.jrPoolManager != nil {
		close(ctx.jrPoolManager.WorkersTaskCh)
		// Wait till the pool workers are done
		// This is to avoid to close the output channel too early since the pool workers
		// are writing to the output channel async
		if ctx.jrPoolManager.WaitForDone != nil {
			ctx.jrPoolManager.WaitForDone.Wait()
		}
	}
	// The workers are done with the engine, release it: it holds the sqlite
	// connections to workspace.db and lookup.db, which nothing else closes. A
	// lambda node serves many invocations in one process, so an engine left to
	// the process keeps its file descriptors until the execution environment is
	// retired, and a burst of runs reaches the descriptor limit.
	if ctx.ruleEngine != nil {
		if err := ctx.ruleEngine.Release(); err != nil {
			log.Printf("WARNING while releasing the jetrules engine: %v", err)
		}
		ctx.ruleEngine = nil
	}
	// Note - closing the error channel is moved with closing all the output channels in
	// the pipe_executor_fan_out.go and pipe_executor_fsplitter.go
}

func (ctx *BuilderContext) NewJetrulesTransformationPipe(source *InputChannel, _ *OutputChannel, spec *TransformationSpec) (
	*JetrulesTransformationPipe, error) {

	if spec == nil || spec.JetrulesConfig == nil {
		return nil, fmt.Errorf("error: Jetrules Pipe Transformation spec is missing jetrules_config element")
	}
	spec.NewRecord = true
	config := spec.JetrulesConfig

	// Apply the on_error policy defaults and validate, mirroring the ollama operator
	if len(config.OnError) == 0 {
		config.OnError = OnErrorPassThrough
	}
	switch config.OnError {
	case OnErrorPassThrough, OnErrorDrop, OnErrorFail:
	default:
		return nil, fmt.Errorf("error: unknown jetrules_config on_error '%s', expecting one of %s, %s, %s",
			config.OnError, OnErrorPassThrough, OnErrorDrop, OnErrorFail)
	}
	if config.MaxErrorCount < 1 {
		config.MaxErrorCount = 20
	}

	// Prepare JetRules engine: there is one, C++. A request for the Go engine is
	// refused at start (validateNoGoEngine) and again here, for a configuration that
	// reached the node another way; use_jet_rules_native is the only engine and is
	// accepted, set or not. A node with no engine fails rather than fall back.
	if config.UseJetRulesGo {
		return nil, fmt.Errorf("error: jetrules_config sets use_jet_rules_go: %s; remove it or set it to false",
			GoEngineRetired)
	}
	var jrFactory JetRulesFactory
	if ctx.jetRules != nil {
		jrFactory = ctx.jetRules.GetNativeFactory()
	}
	if jrFactory == nil {
		return nil, fmt.Errorf("error: %s", NoRuleEngineOnNode)
	}
	log.Printf("%s node %d %s - Using Jetrule engine: %s",
		ctx.cpConfig.CommonRuntimeArgs.SessionId,
		ctx.nodeId, ctx.cpConfig.CommonRuntimeArgs.MainInputStepId, jrFactory.JetRulesName())

	// Get the main input channel config, it will be used to get the input domain class and to check if we have merge channels
	inputChannelConfig := &ctx.cpConfig.PipesConfig[0].InputChannel
	rdfType2Columns := make(map[string][]string)
	if len(source.Config.ClassName) > 0 {
		rdfType2Columns[source.Config.ClassName] = source.Config.Columns
	}
	for _, mergeChannelConfig := range inputChannelConfig.MergeChannels {
		c := ctx.channelRegistry.ComputeChannels[mergeChannelConfig.Name]
		if c == nil {
			err := fmt.Errorf("unexpected error: channel '%s' not found for merge channel config", mergeChannelConfig.Name)
			log.Println(err)
			return nil, err
		}
		rdfType2Columns[c.Config.ClassName] = c.Config.Columns
	}

	// Get the jetrules engine for the process
	// Apply environment variables
	processName := utils.ReplaceEnvVars(config.ProcessName, ctx.env)
	log.Printf("%s NewJetrulesTransformationPipe - ProcessName: %s", ctx.cpConfig.CommonRuntimeArgs.SessionId, processName)
	ruleEngine, err := jrFactory.NewJetRuleEngine(ctx.dbpool, processName, config.IsDebug)
	if err != nil {
		return nil, err
	}
	// From here the pipe owns the engine and Finally releases it; on an error
	// before the pipe is returned, nobody else would.
	pipeBuilt := false
	defer func() {
		if !pipeBuilt {
			if err := ruleEngine.Release(); err != nil {
				log.Printf("WARNING while releasing the jetrules engine: %v", err)
			}
		}
	}()

	// Create the output channels for each of the exported rdf type
	jetrulesOutputChan := make([]*JetrulesOutputChan, 0, len(config.OutputChannels))
	for i := range config.OutputChannels {
		outCh, err := ctx.channelRegistry.GetOutputChannel(config.OutputChannels[i].Name)
		if err != nil {
			return nil, err
		}
		if len(outCh.Config.ClassName) == 0 {
			return nil, fmt.Errorf("error: missing class name on jetrules output channel named %s",
				config.OutputChannels[i].Name)
		}

		// The ChannelSpec associated with the output channel will give use the special encoding to use
		//TODO: ColumnEncodingSpec will exist in Class metadata sidecar.
		// The ColumnEncodingSpec on the ChannelSpec will override at the column level the one in the Class metadata sidecar.
		// Make a lookup of column -> *JrSpecialColumnEncoding for the output channel
		columnEncodings := make(map[string]*JrSpecialColumnEncoding)
		for j := range outCh.Config.ColumnEncodings {
			se := outCh.Config.ColumnEncodings[j]
			if len(se.Column) == 0 {
				return nil, fmt.Errorf("error: missing column name on jetrules output channel named %s column_encodings[%d]",
					outCh.Config.Name, j)
			}
			excludeProperties := make(map[string]bool)
			for _, p := range se.ExcludeProperties {
				excludeProperties[p] = true
			}
			columnEncodings[se.Column] = &JrSpecialColumnEncoding{
				Config:            se,
				ExcludeProperties: excludeProperties,
			}
		}

		// Make a set of TransformationColumnEvaluator for each of the output channel
		columnEvaluators := make([]TransformationColumnEvaluator, len(spec.Columns))
		for i := range spec.Columns {
			// log.Printf("**& *JETRULES* build TransformationColumn[%d] of type %s for output %s", i, spec.Type, config.OutputChannels[i].Name)
			columnEvaluators[i], err = ctx.BuildTransformationColumnEvaluator(source, outCh, &spec.Columns[i])
			if err != nil {
				err = fmt.Errorf("while BuildTransformationColumnEvaluator (in NewJetrulesTransformationPipe) %v", err)
				log.Println(err)
				return nil, err
			}
		}
		jetrulesOutputChan = append(jetrulesOutputChan, &JetrulesOutputChan{
			ClassName:         outCh.Config.ClassName,
			ColumnEvaluators:  columnEvaluators,
			OutputCh:          outCh,
			JrColumnEncodings: columnEncodings,
		})
	}

	// Assert current source period to meta graph
	err = AssertSourcePeriodInfo(ruleEngine, config, ctx.env)
	if err != nil {
		return nil, fmt.Errorf("while AssertSourcePeriodInfo: %v", err)
	}

	// Get rule_config, there is 3 sources of rule configuration:
	// 	- cpipes_config_json: This rule configuration is pipeline specific.
	//    This rule configuration is used for all clients and is json encoded.
	//    This rule configuratin is embeded in the cpipes config.

	// 	- Table rule_configv2: This rule configuration is process & client specific and
	//    is used across all pipelines using this process. This configuration is either csv or json encoded.
	//
	// 	- Table pipeline_config: This rule configuration is pipeline & client specific.
	//    This configuration is either csv or json encoded.

	// Get process / client specific rule configuration from rule_configv2
	var ruleConfigJson string
	err = ctx.dbpool.QueryRow(context.Background(),
		`SELECT rule_config_json FROM jetsapi.rule_configv2 WHERE process_name = $1 AND client = $2`,
		ctx.processName, ctx.cpConfig.CommonRuntimeArgs.Client).Scan(&ruleConfigJson)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("while reading rule_config_json from jetsapi.rule_configv2: %v", err)
	}
	if len(ruleConfigJson) > 0 {
		// parse and append to ruleConfig
		config.RuleConfig, err = appendRuleConfig(config.RuleConfig, &ruleConfigJson)
		if err != nil {
			return nil, fmt.Errorf("while parsing and appending rule config from rule_configv2: %v", err)
		}
	}

	// Get pipeline / client specific rule config from pipeline_config. A run
	// names its pipeline by key; when no pipeline has that key the run would
	// lose the pipeline's rule configuration without a word, so it is an
	// error, not a pipeline with no rule configuration.
	ruleConfigJson, err = readPipelineRuleConfig(ctx.dbpool, ctx.cpConfig.CommonRuntimeArgs)
	if err != nil {
		return nil, err
	}
	if len(ruleConfigJson) > 0 {
		// parse and append to ruleConfig
		config.RuleConfig, err = appendRuleConfig(config.RuleConfig, &ruleConfigJson)
		if err != nil {
			return nil, fmt.Errorf("while parsing and appending rule config from pipeline_config table: %v", err)
		}
	}

	// Assert rule config to meta graph from the pipeline configuration
	err = AssertRuleConfiguration(ruleEngine, config, ctx.env)
	if err != nil {
		return nil, fmt.Errorf("while AssertRuleConfiguration: %v", err)
	}

	// Assert metadata source
	err = AssertMetadataSource(ruleEngine, config, ctx.env)
	if err != nil {
		return nil, fmt.Errorf("while AssertMetadataSource: %v", err)
	}

	// Get the error channel if configured
	var errorOutputCh *OutputChannel
	if config.ErrorChannel != nil {
		if len(config.ErrorChannel.Name) == 0 {
			return nil, fmt.Errorf("error: error_channel name cannot be empty")
		}
		if len(config.ErrorChannel.SpecName) == 0 {
			return nil, fmt.Errorf("error: error_channel spec name cannot be empty")
		}
		errorOutputCh, err = ctx.channelRegistry.GetOutputChannel(config.ErrorChannel.Name)
		if err != nil {
			return nil, err
		}
	}

	// Setup a worker pool
	// The optimizer's statistics, counted only when the step asks for them.
	var stats *OptimizerStats
	if config.OptimizerStatistics {
		stats, err = LoadOptimizerStats(workspace.WorkspaceDbPath())
		if err != nil {
			return nil, err
		}
	}

	var jrPoolManager *JrPoolManager
	workerResultCh := make(chan JetrulesWorkerResult, 10)
	ctx.chResults.JetrulesWorkerResultCh <- workerResultCh
	jrPoolManager = ctx.NewJrPoolManager(config, source, rdfType2Columns, ruleEngine,
		errorOutputCh, jetrulesOutputChan, workerResultCh, stats)

	// All good!
	pipeBuilt = true
	log.Printf("*** NewJetrulesTransformationPipe: exiting SUCCESS")
	return &JetrulesTransformationPipe{
		cpConfig:       ctx.cpConfig,
		source:         source,
		ruleEngine:     ruleEngine,
		jrPoolManager:  jrPoolManager,
		errorOutputCh:  errorOutputCh,
		outputChannels: jetrulesOutputChan,
		builderContext: ctx,
		spec:           spec,
		env:            ctx.env,
		doneCh:         ctx.done,
	}, nil
}

func appendRuleConfig(ruleConfig []map[string]any, configJson *string) ([]map[string]any, error) {
	if len(*configJson) > 0 {
		config := make([]map[string]any, 0)
		if err := json.Unmarshal([]byte(*configJson), &config); err != nil {
			// Assume it's csv
			var err2 error
			config, err2 = parseRuleConfigCsv(config, configJson)
			if err2 != nil {
				return nil, fmt.Errorf("while reading jetsapi.pipeline_config table, invalid rule_config_json\nJSON ERR:%v\nCSV ERR: %v", err, err2)
			}
			log.Println("Got pipeline-specific rule config in csv format")
		} else {
			if len(config) > 0 {
				log.Println("Got pipeline-specific rule config in json format")
			}
		}
		ruleConfig = append(ruleConfig, config...)
	}
	return ruleConfig, nil
}

func parseRuleConfigCsv(config []map[string]any, ruleConfig *string) ([]map[string]any, error) {
	rows, err := jcsv.Parse(*ruleConfig)
	if len(rows) > 1 && len(rows[0]) > 3 && err == nil {
		entities := make(map[string]map[string]any)
		for i := range rows {
			// Skip the header
			if i > 0 {
				// Transform triples:
				// subject:   rows[i][0],
				// predicate: rows[i][1],
				// object:    rows[i][2],
				// rdfType:   rows[i][3],
				// Into json struct:
				// [
				//   {
				//   "acme:clientName": {
				//     "value": "Example Client",
				//     "type": "text"
				//   }
				// ]
				entity := entities[rows[i][0]]
				if entity == nil {
					entity = make(map[string]any)
					entities[rows[i][0]] = entity
				}
				// predicate to value / type
				entity[rows[i][1]] = map[string]any{
					"value": rows[i][2],
					"type":  rows[i][3],
				}
			}
		}
		// Get the list of entities into config
		for _, entity := range entities {
			config = append(config, entity)
		}
	}
	return config, err
}

// readPipelineRuleConfig reads the rule_config_json of the run's pipeline
// configuration, args.PipelineConfigKey, and fails, naming the session and the
// key, when no pipeline_config row has the key.
func readPipelineRuleConfig(db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, args *ComputePipesCommonArgs) (string, error) {
	var ruleConfigJson string
	err := db.QueryRow(context.Background(),
		`SELECT rule_config_json FROM jetsapi.pipeline_config WHERE key = $1`,
		args.PipelineConfigKey).Scan(&ruleConfigJson)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", fmt.Errorf("error: the run of session %s names pipeline configuration %d, which no longer exists: "+
			"its rule configuration cannot be read", args.SessionId, args.PipelineConfigKey)
	case err != nil:
		return "", fmt.Errorf("while reading rule_config_json from pipeline_config table: %v", err)
	}
	return ruleConfigJson, nil
}
