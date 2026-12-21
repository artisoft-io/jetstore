package compute_pipes

import (
	"encoding/json"
	"fmt"
	"github.com/artisoft-io/jetstore/jets/compute_pipes/pipesmodel"
	"log"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
)

// This file contains the Compute Pipes runtime data structures

// ChannelRegistry keeps track of all input and output channels
// inputRowChannel, called input_row correspond to the main input file.
// InputMergeChannels correspond to any merge input files.
// ComputeChannels correspond to all other channels created for intermediate
// steps in the compute graph.
// OutputTableChannels correspond to the output tables that need to be written
// ClosedChannels keeps track of which channels have been closed
type ChannelRegistry struct {
	InputRowChannel      *InputChannel
	ComputeChannels      map[string]*Channel
	OutputTableChannels  []string
	ClosedChannels       map[string]bool
	ClosedChMutex        sync.Mutex
	DistributionChannels map[string]*[]string
	// whenProducers counts the operators passed over by their when, per
	// channel (when_false_channels.go).
	whenProducers whenProducers
}

func (r *ChannelRegistry) AddDistributionChannel(input string) string {
	channels := r.DistributionChannels[input]
	if channels == nil {
		c := make([]string, 0)
		channels = &c
		r.DistributionChannels[input] = channels
	}
	echo := fmt.Sprintf("%s_%d", input, len(*channels))
	*channels = append(*channels, echo)
	// create the echo channel
	r.ComputeChannels[echo] = &Channel{
		Name:    echo,
		Channel: make(chan []any),
		Columns: r.ComputeChannels[input].Columns,
		Config:  r.ComputeChannels[input].Config,
	}
	log.Printf("AddDistributionChannel %s -> %s", input, echo)
	return echo
}

func (r *ChannelRegistry) CloseChannel(name string) {
	r.ClosedChMutex.Lock()
	defer r.ClosedChMutex.Unlock()
	if r.ClosedChannels[name] {
		return
	}
	c := r.ComputeChannels[name]
	if c != nil {
		// log.Println("** Closing channel", name)
		close(c.Channel)
	}
	r.ClosedChannels[name] = true
}

func (r *ChannelRegistry) GetInputChannel(name string, hasGroupedRows bool) (*InputChannel, error) {
	if name == "input_row" {
		if r.InputRowChannel.HasGroupedRows != hasGroupedRows {
			return &InputChannel{
				Name:           name,
				Channel:        r.InputRowChannel.Channel,
				Config:         r.InputRowChannel.Config,
				Columns:        r.InputRowChannel.Columns,
				DomainKeySpec:  r.InputRowChannel.DomainKeySpec,
				HasGroupedRows: hasGroupedRows,
			}, nil
		}
		return r.InputRowChannel, nil
	}
	ch, ok := r.ComputeChannels[name]
	if !ok {
		return nil, fmt.Errorf("error: input channel '%s' not found in ChannelRegistry", name)
	}
	return &InputChannel{
		Name:           name,
		Channel:        ch.Channel,
		Config:         ch.Config,
		Columns:        ch.Columns,
		DomainKeySpec:  ch.DomainKeySpec,
		HasGroupedRows: hasGroupedRows,
	}, nil
}
func (r *ChannelRegistry) GetOutputChannel(name string) (*OutputChannel, error) {
	ch, ok := r.ComputeChannels[name]
	if !ok {
		return nil, fmt.Errorf("error: output channel '%s' not found in ChannelRegistry", name)
	}
	return &OutputChannel{
		Name:    name,
		Channel: ch.Channel,
		Config:  ch.Config,
		Columns: ch.Columns,
	}, nil
}

type Channel struct {
	Name          string
	Channel       chan []any
	Columns       *map[string]int
	DomainKeySpec *DomainKeysSpec
	Config        *ChannelSpec
}
type InputChannel = pipesmodel.InputChannel
type OutputChannel = pipesmodel.OutputChannel

type BuilderContext struct {
	dbpool             *pgxpool.Pool
	peKey              int
	sessionId          string
	jetsPartition      string
	cpConfig           *ComputePipesConfig
	processName        string
	lookupTableManager *LookupTableManager
	schemaManager      *SchemaManager
	channelRegistry    *ChannelRegistry
	inputParquetSchema *ParquetSchemaInfo
	jetRules           JetRulesProxy
	done               chan struct{}
	mainMergeDone      *chan struct{}
	errCh              chan error
	chResults          *ChannelResults
	env                map[string]any
	s3DeviceManager    *S3DeviceManager
	nodeId             int
	// siteOperators is this deployment's own operators, reaching here the way
	// jetRules does: an argument to CoordinateComputePipes, carried on
	// ComputePipesContext, placed on the builder. Nil in every stock build.
	siteOperators map[string]SiteOperatorFactory
}

func (ctx *BuilderContext) FileKey() string {
	return ctx.cpConfig.CommonRuntimeArgs.FileKey
}

// Delegate to ExprBuilderContext
func (ctx *BuilderContext) BuildExprNodeEvaluator(sourceName string, columns map[string]int, spec *ExpressionNode) (evalExpression, error) {
	if ctx == nil {
		m := make(map[string]any)
		return ExprBuilderContext(m).BuildExprNodeEvaluator(sourceName, columns, spec)
	}
	return ExprBuilderContext(ctx.env).BuildExprNodeEvaluator(sourceName, columns, spec)
}

// Delegate to ExprBuilderContext
func (ctx *BuilderContext) parseValue(expr *string, maxSubstitutions int) (any, error) {
	if ctx == nil {
		m := make(map[string]any)
		return ExprBuilderContext(m).parseValue(expr, maxSubstitutions)
	}
	return ExprBuilderContext(ctx.env).parseValue(expr, maxSubstitutions)
}

type PipeTransformationEvaluator = pipesmodel.PipeTransformationEvaluator

// Initialize and Done are intended for aggregate transformations column evaluators.
// The declaration moved to pipesmodel: it is OperatorEnv.ColumnEvaluator's
// return type, so a site operator has to be able to name it.
type TransformationColumnEvaluator = pipesmodel.TransformationColumnEvaluator

type PipeSet map[*PipeSpec]bool
type Input2PipeSet map[string]*PipeSet

func (ctx *BuilderContext) BuildComputeGraph() error {
	if ctx.cpConfig.ClusterConfig.IsDebugMode {
		b, _ := json.Marshal(ctx.env)
		log.Printf("Entering BuildComputeGraph: ctx env var: %s\n", string(b))
	}

	var wg sync.WaitGroup
	for i := range ctx.cpConfig.PipesConfig {
		pipeSpec := &ctx.cpConfig.PipesConfig[i]
		input := pipeSpec.InputChannel.Name
		source, err := ctx.channelRegistry.GetInputChannel(input, pipeSpec.InputChannel.HasGroupedRows)
		if err != nil {
			return fmt.Errorf("while building Pipe: %v", err)
		}

		switch pipeSpec.Type {
		case "fan_out":
			// log.Println("**& starting PipeConfig", i, "fan_out", "on source", source.name)
			// Create the writePartitionResultCh in case it contains a partition_writter,
			// it would write a single partition, the ch will contain the number of rows for the partition
			writePartitionsResultCh := make(chan ComputePipesResult, 10)
			ctx.chResults.WritePartitionsResultCh <- writePartitionsResultCh
			wg.Go(func() {
				if ctx.cpConfig.ClusterConfig.IsDebugMode {
					log.Println("BuildComputeGraph: starting StartFanOutPipe on source", source.Name)
				}
				ctx.StartFanOutPipe(pipeSpec, source, writePartitionsResultCh)
				if ctx.cpConfig.ClusterConfig.IsDebugMode {
					log.Println("BuildComputeGraph: StartFanOutPipe on source", source.Name, "DONE")
				}
			})

		case "splitter":
			// log.Println("**& starting PipeConfig", i, "splitter", "on source", source.name)
			// Create the writePartitionResultCh that will contain the number of rows for each partition
			writePartitionsResultCh := make(chan ComputePipesResult, 15000) // NOTE Max number of partitions
			ctx.chResults.WritePartitionsResultCh <- writePartitionsResultCh
			wg.Go(func() {
				if ctx.cpConfig.ClusterConfig.IsDebugMode {
					log.Println("BuildComputeGraph: starting StartSplitterPipe on source", source.Name)
				}
				ctx.StartSplitterPipe(pipeSpec, source, writePartitionsResultCh)
				if ctx.cpConfig.ClusterConfig.IsDebugMode {
					log.Println("BuildComputeGraph: StartSplitterPipe on source", source.Name, "DONE")
				}
			})

		default:
			return fmt.Errorf("error: unknown PipeSpec type: %s", pipeSpec.Type)
		}
	}
	// Wait for the graph to build
	if ctx.cpConfig.ClusterConfig.IsDebugMode {
		log.Println("BuildComputeGraph: Waiting for the graph to be build and terminate the execution...")
	}
	wg.Wait()
	if ctx.cpConfig.ClusterConfig.IsDebugMode {
		log.Println("BuildComputeGraph: Graph build and executed DONE")
	}
	return nil
}

// Build the PipeTransformationEvaluator: one of map_record, aggregate, or partition_writer
// The partitionResultCh argument is used only by partition_writer to return the number of rows written and
// the error that might occur.
// The jetsPartitionKey argument is used only by partition_writer
// to know which partition it is writing (eg for logging purposes).
// The source argument is used by all transformations but the columns and domain key spec of
// the source are used only by some transformations (eg group_by, aggregate).
// The returned PipeTransformationEvaluator may be nil if the spec contains a `when` condition
// that is not verified at the moment of the call, in that case the caller should not call Apply on it.
func (ctx *BuilderContext) BuildPipeTransformationEvaluator(source *InputChannel, jetsPartitionKey any,
	partitionResultCh chan ComputePipesResult, spec *TransformationSpec) (PipeTransformationEvaluator, error) {

	spec = ownTransformationSpec(spec) // this build's own copy, its constructor writes to it
	// log.Println("**& BuildPipeTransformationEvaluator for", spec.Type, "source:", source.name, "jetsPartitionKey:", jetsPartitionKey, "output:", spec.Output)

	// Get the output channel
	var outCh *OutputChannel
	var err error
	if len(spec.OutputChannel.Name) > 0 {
		outCh, err = ctx.channelRegistry.GetOutputChannel(spec.OutputChannel.Name)
		if err != nil {
			err = fmt.Errorf("while in BuildPipeTransformationEvaluator for %s from source %s requesting output channel %s: %v",
				spec.Type, source.Name, spec.OutputChannel.Name, err)
			log.Println(err)
			return nil, err
		}
	}

	// Check for the when condition, if not verified return a nil evaluator
	if spec.When != nil {
		builderContext := ExprBuilderContext(ctx.env)

		evaluator, err := builderContext.BuildExprNodeEvaluator("conditional_apply", nil, spec.When)
		if err != nil {
			return nil, err
		}
		v, err := evaluator.Eval(ctx.env)
		if err != nil {
			return nil, err
		}
		if !ToBool(v) {
			ctx.channelRegistry.recordProducer(transformationOutputChannels(spec), false)
			return nil, nil
		}
	}
	ctx.channelRegistry.recordProducer(transformationOutputChannels(spec), true)

	// Build the transformation evaluator based on the type
	switch spec.Type {
	case "map_record":
		return ctx.NewMapRecordTransformationPipe(source, outCh, spec)

	case "aggregate":
		return ctx.NewAggregateTransformationPipe(source, outCh, spec)

	case "partition_writer":
		return ctx.NewPartitionWriterTransformationPipe(source, jetsPartitionKey, outCh, partitionResultCh, spec)

	case "group_by":
		return ctx.NewGroupByTransformationPipe(source, outCh, spec)

	case "merge":
		return ctx.NewMergeTransformationPipe(source, outCh, spec)

	case "distinct":
		return ctx.NewDistinctTransformationPipe(source, outCh, spec)

	case "filter":
		return ctx.NewFilterTransformationPipe(source, outCh, spec)

	case "sort":
		return ctx.NewSortTransformationPipe(source, outCh, spec)

	case "jetrules":
		return ctx.NewJetrulesTransformationPipe(source, outCh, spec)

	case "ollama":
		return ctx.NewOllamaTransformationPipe(source, outCh, spec)

	case "embed":
		return ctx.NewEmbedTransformationPipe(source, outCh, spec)

	case "vllm":
		return ctx.NewVllmTransformationPipe(source, outCh, spec)

	case "analyze":
		return ctx.NewAnalyzeTransformationPipe(source, outCh, spec)

	case "anonymize":
		return ctx.NewAnonymizeTransformationPipe(source, outCh, spec)

	case "clustering":
		return ctx.NewClusteringTransformationPipe(source, outCh, spec)

	case "high_freq":
		return ctx.NewHighFreqTransformationPipe(source, outCh, spec)

	case "shuffling":
		return ctx.NewShufflingTransformationPipe(source, outCh, spec)

	case RenderOperatorType:
		return ctx.NewRenderTransformationPipe(source, outCh, spec)

	case ClaimSetSummaryOperatorType:
		return ctx.NewClaimSetSummaryTransformationPipe(source, outCh, spec)

	default:
		// A site-supplied operator is reached here and only here, which is what
		// makes a site token unable to shadow a built-in: the nineteen cases
		// above are tried first. An unregistered token falls through to
		// the message it has always produced.
		if pipe, registered, err := ctx.buildSiteOperator(source, outCh, spec); registered {
			return pipe, err
		}
		return nil, fmt.Errorf("error: unknown TransformationSpec type: %s", spec.Type)
	}
}
