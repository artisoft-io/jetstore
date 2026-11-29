package compute_pipes

import (
	"context"
	"fmt"
	"log"
	"os"
	"regexp"
	"time"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/workspace"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Compute Pipes Actions

func getTotNbrFileKeys(fileKeys [][]*FileKeyInfo) int {
	nbrFileKeys := 0
	for i := range fileKeys {
		nbrFileKeys += len(fileKeys[i])
	}
	return nbrFileKeys
}

// CoordinateComputePipes runs one compute pipes node.
//
// The opts are variadic so that a deployment adding its own operators does it
// with one extra argument and every existing caller compiles unchanged -- the
// two lambda entries, the two task entries and the local test driver's two
// calls. See WithOperators.
func (args *ComputePipesNodeArgs) CoordinateComputePipes(ctx context.Context, dbpool *pgxpool.Pool,
	jrProxy JetRulesProxy, opts ...CPOption) error {
	// The start of this invocation, which the kill switch measures from.
	nodeStart := time.Now()
	var cpErr, err error
	cpOpts := applyCPOptions(opts)
	var didSync bool
	var inFolderPath []string
	var cpContext *ComputePipesContext
	var fileKeyComponents map[string]any
	var fileKeys [][]*FileKeyInfo
	var cpipesConfigJson string
	var cpConfig *ComputePipesConfig
	var mainSchemaProviderConfig *SchemaProviderSpec
	var envSettings map[string]any
	var schemaManager *SchemaManager
	var externalBucket string
	var fileNamesCh []chan FileName
	var inputChannelConfig *InputChannelConfig
	var nbrMergeChannels int

	// Check if we need to sync the workspace files
	didSync, err = workspace.SyncComputePipesWorkspace(dbpool)
	if err != nil {
		return fmt.Errorf("error while synching workspace files from db: %v", err)
	}
	if didSync {
		// The workspace content changed under us, so what is cached is stale.
		ClearJetrulesCaches()
	}
	// **Pre-load on both paths, not only after a fetch.** `didSync` is true only
	// when the workspace was pulled from the database; the image-workspace skip
	// returns false (`SyncComputePipesWorkspace`), so from the moment that skip
	// was enabled this pre-load stopped running on the native lambda and the
	// three caches first loaded inside the worker pool instead.
	//
	// That is what surfaced the race in `GetWorkspaceDomainTables` on
	// 2026-08-31: six workers, one winner, five reading an empty cache. The race
	// is fixed where it lives, so this is no longer load-bearing for
	// correctness — it is here because loading three files once, before the
	// goroutines start, is what the code always intended and is strictly better
	// than having six of them arrive at a cold cache together.
	LoadJetrulesCaches()

	// Make sure we have a jet partition key set
	if len(args.JetsPartitionLabel) == 0 {
		args.JetsPartitionLabel = fmt.Sprintf("%04dP", args.NodeId)
	}

	stmt := "SELECT cpipes_config_json FROM jetsapi.cpipes_execution_status WHERE pipeline_execution_status_key = %d"

	// Get the cpipes config from cpipes_execution_status
	err = dbpool.QueryRow(ctx, fmt.Sprintf(stmt, args.PipelineExecKey)).Scan(&cpipesConfigJson)
	if err != nil {
		cpErr = fmt.Errorf("while reading cpipes config from cpipes_execution_status table (CoordinateComputePipes): %v", err)
		goto gotError
	}
	cpConfig, err = UnmarshalComputePipesConfig(&cpipesConfigJson)
	if err != nil {
		cpErr = fmt.Errorf("failed to unmarshal cpipes config json: %v", err)
		goto gotError
	}

	// Get the main_input schema provider. Don't use the key "_main_input_" as it is not guarantee to have
	// that specific key
	for i := range cpConfig.SchemaProviders {
		if cpConfig.SchemaProviders[i].SourceType == "main_input" {
			mainSchemaProviderConfig = cpConfig.SchemaProviders[i]
			break
		}
	}
	if mainSchemaProviderConfig == nil {
		// Did not find the main_input schema provider
		cpErr = fmt.Errorf("unexpected error in CoordinateComputePipes: could not find the main_input schema provider")
		goto gotError
	}
	envSettings = mainSchemaProviderConfig.Env

	//* IMPORTANT: Make sure a key is not the prefix of another key
	//  e.g. $FILE_KEY and $FILE_KEY_PATH is BAD since $FILE_KEY_PATH may get
	//  the value of $FILE_KEY with a dandling _PATH
	envSettings["$SHARD_ID"] = args.NodeId
	envSettings["$JETS_PARTITION_LABEL"] = args.JetsPartitionLabel

	inputChannelConfig = &cpConfig.PipesConfig[0].InputChannel
	inputChannelConfig.schemaProviderConfig = GetSchemaProviderConfigByKey(cpConfig.SchemaProviders, inputChannelConfig.SchemaProvider)
	nbrMergeChannels = len(inputChannelConfig.MergeChannels)

	// Get file keys
	switch cpConfig.CommonRuntimeArgs.CpipesMode {
	case "sharding":
		// Case sharding, get the file keys from compute_pipes_shard_registry
		fileKeys, err = GetFileKeys(ctx, dbpool, cpConfig.CommonRuntimeArgs.SessionId, args.NodeId)
		if err != nil {
			cpErr = fmt.Errorf("while loading aws configuration (in CoordinateComputePipes): %v", err)
			goto gotError
		}
		log.Printf("%s node %d %s Got %d file keys from database for file_key: %s",
			cpConfig.CommonRuntimeArgs.SessionId, args.NodeId,
			cpConfig.CommonRuntimeArgs.MainInputStepId, getTotNbrFileKeys(fileKeys), cpConfig.CommonRuntimeArgs.FileKey)

	case "reducing":
		if inputChannelConfig.Type == "generator" {
			// Case reducing with generator input channel, put a file key proxy in fileKeys to trigger the generator at the row level
			fileKeys = [][]*FileKeyInfo{{
				{
					key: "generator_file_proxy",
				},
			}}
			log.Printf("%s node %d Got input channel of type 'generator'", cpConfig.CommonRuntimeArgs.SessionId, args.NodeId)
		} else if len(cpConfig.CommonRuntimeArgs.StageFileKeys) > 0 {
			// Case reducing a file_key read of the stage, the starter assigned this node's files
			fileKeys, err = stageFileKeysOfNode(cpConfig.CommonRuntimeArgs.StageFileKeys, args.NodeId, 1+nbrMergeChannels)
			if err != nil {
				cpErr = err
				goto gotError
			}
			log.Printf("%s node %d Got %d file keys assigned by the starter for file_key: %s",
				cpConfig.CommonRuntimeArgs.SessionId, args.NodeId, getTotNbrFileKeys(fileKeys), inputChannelConfig.FileKey)
		} else {
			// Case reducing, get the file keys from s3
			fileKeys, err = GetS3FileKeys(ctx, dbpool, cpConfig.CommonRuntimeArgs.ProcessName, cpConfig.CommonRuntimeArgs.SessionId,
				cpConfig.CommonRuntimeArgs.MainInputStepId, args.JetsPartitionLabel, inputChannelConfig, envSettings)
			if err != nil {
				cpErr = err
				goto gotError
			}
			log.Printf("%s node %d %s Got %d file keys from s3",
				cpConfig.CommonRuntimeArgs.SessionId, args.NodeId,
				cpConfig.CommonRuntimeArgs.MainInputStepId, getTotNbrFileKeys(fileKeys))
			if cpConfig.ClusterConfig.IsDebugMode {
				for i := range fileKeys {
					for _, k := range fileKeys[i] {
						log.Printf("%s node %d %s Got file key from s3[%d]: %s",
							cpConfig.CommonRuntimeArgs.SessionId, args.NodeId,
							cpConfig.CommonRuntimeArgs.MainInputStepId, i, k.key)
					}
				}
			}
		}

	default:
		cpErr = fmt.Errorf("error: invalid cpipesMode in CoordinateComputePipes: %s", cpConfig.CommonRuntimeArgs.CpipesMode)
		goto gotError
	}

	// Create the SchemaManager and prepare the providers
	schemaManager = NewSchemaManager(cpConfig.SchemaProviders, envSettings, cpConfig.ClusterConfig.IsDebugMode)
	err = schemaManager.PrepareSchemaProviders(dbpool)
	if err != nil {
		cpErr = fmt.Errorf("while calling schemaManager.PrepareSchemaProviders: %v", err)
		goto gotError
	}
	if cpConfig.CommonRuntimeArgs.CpipesMode == "sharding" {
		switch {
		case len(inputChannelConfig.Bucket) == 0:
			externalBucket = mainSchemaProviderConfig.Bucket
		case awsi.IsJetStoreBucket(inputChannelConfig.Bucket):
			externalBucket = ""
		default:
			externalBucket = inputChannelConfig.Bucket
		}
	}

	cpContext = &ComputePipesContext{
		ComputePipesArgs: ComputePipesArgs{
			ComputePipesNodeArgs:   *args,
			ComputePipesCommonArgs: *cpConfig.CommonRuntimeArgs,
		},
		CpConfig:           cpConfig,
		EnvSettings:        envSettings,
		FileKeyComponents:  fileKeyComponents,
		SchemaManager:      schemaManager,
		InputFileKeys:      fileKeys,
		JetRules:           jrProxy,
		SiteOperators:      cpOpts.siteOperators,
		KillSwitch:         make(chan struct{}),
		Done:               make(chan struct{}),
		ErrCh:              make(chan error, 1000),
		DownloadS3ResultCh: make(chan DownloadS3Result, 1000),
		killSwitch:         newKillSwitch(ctx, nodeStart, cpConfig.ClusterConfig.KillSwitchMin),
	}

	if cpConfig.CommonRuntimeArgs.CpipesMode == "sharding" {
		// Prepare the extended input_row columns, ie column added to input file
		cpContext.AddionalInputHeaders = GetAdditionalInputColumns(cpConfig)

		// partfile_key_component :: explained
		// ContextSpec.Type == partfile_key_component:
		//		Key is column name of input_row to put the key component (must be at end of columns comming from parquet parfiles)
		//		Expr is key in partfile file_key
		// Prepare the regex for the partfile_key_component
		cpContext.PartFileKeyComponents = make([]CompiledPartFileComponent, 0)
		for i := range cpContext.CpConfig.Context {
			if cpContext.CpConfig.Context[i].Type == "partfile_key_component" {
				regex_query := fmt.Sprintf(`%s=(.*?)\/`, cpContext.CpConfig.Context[i].Expr)
				// log.Println("**!@@",args.SessionId,"partfile_key_component Got regex_query",regex_query,"for column",cpContext.CpConfig.Context[i].Key)
				re, err := regexp.Compile(regex_query)
				if err == nil {
					cpContext.PartFileKeyComponents = append(cpContext.PartFileKeyComponents, CompiledPartFileComponent{
						ColumnName: cpContext.CpConfig.Context[i].Key,
						Regex:      re,
					})
				} else {
					log.Println("*** WARNING *** error compiling regex:", regex_query, "err:", err)
				}
			}
		}
	}

	// Create the main temp folder for this compute pipes node
	cpContext.JetStoreTempFolder, err = os.MkdirTemp("", "jetstore")
	if err != nil {
		cpErr = fmt.Errorf("failed to create JetStore temp directory: %v", err)
		goto gotError
	}

	// Create a local temp directory to hold the file(s)
	inFolderPath = make([]string, 0, 1+nbrMergeChannels)
	for i := range 1 + nbrMergeChannels {
		var folderPath string
		folderPath, err = os.MkdirTemp(cpContext.JetStoreTempFolder, fmt.Sprintf("input_files_%d", i))
		if err != nil {
			cpErr = fmt.Errorf("failed to create local input_files directory: %v", err)
			goto gotError
		}
		inFolderPath = append(inFolderPath, folderPath)
	}
	defer func() {
		err := os.RemoveAll(cpContext.JetStoreTempFolder)
		if err != nil {
			log.Printf("%s - WARNING while calling RemoveAll in JetStore temp folder:%v", cpContext.SessionId, err)
		}
	}()

	defer cpContext.DoneAll(nil)
	// Allocate the MergeFileNamesCh if have merge channels
	fileNamesCh = make([]chan FileName, 0, 1+nbrMergeChannels)
	fileNamesCh = append(fileNamesCh, make(chan FileName, 2))
	for range nbrMergeChannels {
		fileNamesCh = append(fileNamesCh, make(chan FileName, 2))
	}
	cpContext.FileNamesCh = fileNamesCh

	// Download files from s3
	err = cpContext.DownloadS3Files(inFolderPath, externalBucket, fileKeys)
	if err != nil {
		cpErr = fmt.Errorf("while DownloadingS3Files (in CoordinateComputePipes): %v", err)
		goto gotError
	}

	// Process the downloaded file(s)
	return cpContext.ProcessFilesAndReportStatus(ctx, dbpool)

gotError:
	if cpConfig == nil || cpConfig.CommonRuntimeArgs == nil {
		// Without the cpipes config, the error cannot be recorded in pipeline_execution_details
		log.Println("node", args.NodeId, "error in CoordinateComputePipes:", cpErr)
		return cpErr
	}
	log.Println(cpConfig.CommonRuntimeArgs.SessionId, "node", args.NodeId, "error in CoordinateComputePipes:", cpErr)

	// Record the error in pipeline_execution_details, the status update reports it from there
	// since it is not available to the state machine when the node runs as an ecs task
	err = args.RegisterNodeError(dbpool, cpConfig, cpErr)
	if err != nil {
		log.Println(cpConfig.CommonRuntimeArgs.SessionId, "node", args.NodeId, "WARNING", err)
	}
	return cpErr
}
