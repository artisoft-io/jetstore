package compute_pipes

import (
	"context"
	"fmt"
	"log"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Contains action or functions invoked by process tasks
// Action to assign input file keys to nodes aka shards.
// Assign file_key to shard into jetsapi.compute_pipes_shard_registry

var sentinelFileName string = os.Getenv("JETS_SENTINEL_FILE_NAME")

type ShardFileKeyResult struct {
	clusterShardingInfo *ClusterShardingInfo
	nbrShardingNodes    int
	firstKey            string
	firstKeyFileSize    int64
	clusterSpec         *ClusterShardingSpec
	// shardRegistryRows are the rows of jetsapi.compute_pipes_shard_registry the
	// plan assigns, written by writeShardRegistry.
	shardRegistryRows [][]any
}

// ShardFileKeys: assign file keys to nodes for sharding mode according to inputChannelConfig and the
// cluster config of cpConfig. It plans and writes nothing: the start writes the plan
// (writeShardRegistry) once it has settled which step it runs, since the step's when may read
// the sizes the plan finds (selectShardingStep). The sharding step reads no merge channel (validateMergeChannelPlacement):
// it is refused here, before a file is listed or assigned. Until 2026-11-29 a merge channel's files were
// assigned to shards beside the main input's, numbered on their own and split by size.
func ShardFileKeys(exeCtx context.Context, dbpool *pgxpool.Pool, baseFileKey string, sessionId string,
	inputChannelConfig InputChannelConfig, cpConfig *ComputePipesConfig, isMergeFileOnly bool,
	schemaProviderConfig *SchemaProviderSpec) (result ShardFileKeyResult, cpErr error) {

	if cpErr = validateMergeChannelPlacement(cpConfig); cpErr != nil {
		return
	}
	if len(inputChannelConfig.MergeChannels) > 0 {
		cpErr = fmt.Errorf("configuration error: input_channel '%s' of the sharding step has merge channel '%s': "+
			"the sharding step splits its input by size, not by key, so a merge there is not defined",
			inputChannelConfig.Name, inputChannelConfig.MergeChannels[0].Name)
		return
	}
	clusterConfig := cpConfig.ClusterConfig
	var err error
	var totalSizeMb int
	var maxShardSize, shardSize, offset int64
	envSettings := schemaProviderConfig.Env
	// The format and compression the nodes read the channel with
	format, compression := shardingFileSettingsOf(&inputChannelConfig, cpConfig, schemaProviderConfig)
	// The compression may come from the source configuration, which the save
	// check of the document does not see: one no reader reads would otherwise
	// fail every node, so the start refuses it before a file is listed.
	if cpErr = checkShardingCompression(inputChannelConfig.Name, format, compression); cpErr != nil {
		return
	}

	result.clusterShardingInfo = &ClusterShardingInfo{}

	// Get the file keys for the main input source
	var s3Objects []*awsi.S3Object
	switch inputChannelConfig.Type {
	case "input":
		// Most common case, input from s3 input folder based on baseFileKey
		// Get all the file keys having baseFileKey as prefix
		baseFileKey = utils.ReplaceEnvVars(baseFileKey, envSettings)
		log.Printf("Downloading file keys from s3 folder: %s", baseFileKey)
		s3Objects, err = listS3Objects(schemaProviderConfig.Bucket, &baseFileKey)
		if err != nil {
			cpErr = fmt.Errorf("failed to download list of files from s3: %v", err)
			return
		}
		// Prune the file keys the schema provider asks to ignore (see pruneIgnoredFileKeys).
		// The input folder is the only place a client writes files, so this applies to the
		// "input" channel type only; the stage folder below is JetStore's own.
		ignoredFileKeys, _ := envSettings["${JETS_IGNORE_FILE}"].(string)
		s3Objects = pruneIgnoredFileKeys(s3Objects, ignoredFileKeys)

	case "stage":
		// Input from s3 stage folder based on inputChannelConfig.FileKey
		fileKey := fmt.Sprintf("%s/%s", awsi.JetStoreStagePrefix(), inputChannelConfig.FileKey)
		lback := inputChannelConfig.LookbackPeriods
		if len(lback) > 0 {
			s3Objects, err = ListStageChannel(exeCtx, dbpool, "", &inputChannelConfig, envSettings)
			if err != nil {
				cpErr = fmt.Errorf("failed to download list of files from s3 for lookback periods: %v", err)
				return
			}
		} else {
			fileKeyPrefix := utils.ReplaceEnvVars(fileKey, envSettings)
			log.Printf("Downloading file keys from s3 stage folder: %s", fileKeyPrefix)
			s3Objects, err = awsi.ListS3Objects("", &fileKeyPrefix)
			if err != nil {
				cpErr = fmt.Errorf("failed to download list of files from s3: %v", err)
				return
			}
			// The folder may hold several sessions' folders (a period's deliveries):
			// skip those a user deleted, as a lookback read does (cumulative_source.go).
			s3Objects = dropDeletedSessionObjects(fileKeyPrefix, s3Objects, envSettings)
			// And keep only the latest completed session when the channel says so
			// (latest_session.go).
			opts, err := stageReadOptionsOf(exeCtx, dbpool, &inputChannelConfig)
			if err == nil {
				s3Objects, err = keepLatestCompletedSessionOfFolder(fileKeyPrefix, s3Objects, opts)
			}
			if err != nil {
				cpErr = err
				return
			}
		}

	case "generator":
		cpErr = fmt.Errorf("error: input channel type 'generator' is not supported for sharding mode in ShardFileKeys")
		return
	}

	if len(s3Objects) == 0 {
		cpErr = fmt.Errorf("error: input folder contains no data files")
		return
	}

	// Select cluster config based on main input files (s3Objects)
	// Get the total file size
	for _, obj := range s3Objects {
		result.clusterShardingInfo.TotalFileSize += obj.Size
	}
	if result.clusterShardingInfo.TotalFileSize == 0 {
		cpErr = fmt.Errorf("error: input folder contains no data files")
		return
	}
	totalSizeMb = int(result.clusterShardingInfo.TotalFileSize / 1024 / 1024)
	// With size_with_stage_inputs, the stage inputs of the later steps count in the
	// tier and the partitions, not in TotalFileSize (stage_inputs_size.go).
	var stageInputsSize int64
	if !isMergeFileOnly {
		stageInputsSize = stageInputsSizeOf(cpConfig, &inputChannelConfig, envSettings,
			func(ic *InputChannelConfig, env map[string]any) ([]*awsi.S3Object, error) {
				return listStageChannel(exeCtx, dbpool, "", ic, env)
			})
	}
	sizingSizeMb := int((result.clusterShardingInfo.TotalFileSize + stageInputsSize) / 1024 / 1024)

	if isMergeFileOnly {
		// If it's merge file only, we want to put all files in one shard
		result.clusterSpec = &ClusterShardingSpec{
			MaxNbrPartitions: 1,
			ShardSizeMb:      0,
			ShardSizeBy:      float64(result.clusterShardingInfo.TotalFileSize + 1024), // add 1KB buffer to avoid shard size limit error
			ShardMaxSizeMb:   0,
			ShardMaxSizeBy:   float64(result.clusterShardingInfo.TotalFileSize + 1024*1024), // add 1MB buffer to avoid shard size limit error
			MaxConcurrency:   clusterConfig.DefaultMaxConcurrency,
		}
		log.Printf("Merge file only, put all files in one shard with size %d MB", totalSizeMb)
	} else {
		// Determine the tier of sharding, by the format the nodes read
		result.clusterSpec = selectClusterShardingTier(sizingSizeMb, format, clusterConfig)
	}

	if result.clusterSpec.ShardSizeBy > 0 {
		shardSize = int64(result.clusterSpec.ShardSizeBy)
	} else {
		shardSize = int64(result.clusterSpec.ShardSizeMb * 1024 * 1024)
	}
	if result.clusterSpec.ShardMaxSizeBy > 0 {
		maxShardSize = int64(result.clusterSpec.ShardMaxSizeBy)
	} else {
		maxShardSize = int64(result.clusterSpec.ShardMaxSizeMb * 1024 * 1024)
	}
	// Validate ClusterShardingSpec
	if shardSize == 0 {
		cpErr = fmt.Errorf(
			"error: invalid cluster config, need to specify shard_size_mb/shard_max_size_mb or their default values")
		return
	}
	if maxShardSize < shardSize {
		maxShardSize = shardSize
	}

	// Allocate file keys to nodes
	offset = int64(clusterConfig.ShardOffset)

	// shardRegistryRow row of jetsapi.compute_pipes_shard_registry
	var shardRegistryRows [][]any
	if isMergeFileOnly {
		shardRegistryRows, result.nbrShardingNodes = assignShardInfo(s3Objects, shardSize, maxShardSize,
			0, false, sessionId, 0)
		if result.nbrShardingNodes > 1 {
			cpErr = fmt.Errorf("unexpected error: got %d shards for merge file only, expected 1 shard.",
				result.nbrShardingNodes)
			return
		}
	} else {
		shardRegistryRows, result.nbrShardingNodes = assignFileShards(s3Objects, format, compression,
			shardSize, maxShardSize, offset, sessionId, 0)
	}

	if clusterConfig.IsDebugMode {
		log.Println("Sharding File Keys:")
		log.Println(shardRegistryColumns)
		for i := range shardRegistryRows {
			log.Println(shardRegistryRows[i])
		}
	}

	result.firstKey = shardRegistryRows[0][1].(string)
	result.firstKeyFileSize = shardRegistryRows[0][2].(int64)

	if result.clusterSpec.S3WorkerPoolSize == 0 {
		result.clusterSpec.S3WorkerPoolSize = clusterConfig.S3WorkerPoolSize
	}

	multiStepThreshold := clusterConfig.MultiStepShardingThresholds
	if result.clusterSpec.MultiStepShardingThresholds > 0 {
		multiStepThreshold = result.clusterSpec.MultiStepShardingThresholds
	}

	// Determine the NbrPartitions, from the main input's shards and the stage inputs' size
	sizingNodes := sizingNodesOf(result.nbrShardingNodes, stageInputsSize, shardSize)
	if sizingNodes != result.nbrShardingNodes {
		log.Printf("size_with_stage_inputs: %d shards of main input (%d bytes) and %d bytes of stage inputs: partitions counted from %d nodes",
			result.nbrShardingNodes, result.clusterShardingInfo.TotalFileSize, stageInputsSize, sizingNodes)
	}
	result.clusterShardingInfo.NbrPartitions = sizingNodes
	if multiStepThreshold > 0 && sizingNodes >= multiStepThreshold {
		// Got multi step sharding enable
		result.clusterShardingInfo.MultiStepSharding = 1
		result.clusterShardingInfo.NbrPartitions = int(math.Sqrt(float64(sizingNodes))) + 1
	}

	// Caping the nbr of partitions
	maxPartitions := clusterConfig.MaxNbrPartitions
	if result.clusterSpec.MaxNbrPartitions > 0 {
		maxPartitions = result.clusterSpec.MaxNbrPartitions
	}
	result.clusterShardingInfo.MaxNbrPartitions = maxPartitions
	if maxPartitions > 0 && result.clusterShardingInfo.NbrPartitions > maxPartitions {
		result.clusterShardingInfo.NbrPartitions = maxPartitions
	}
	// Make sure max concurrency is set in the cluster spec
	if result.clusterSpec.MaxConcurrency == 0 {
		result.clusterSpec.MaxConcurrency = clusterConfig.DefaultMaxConcurrency
	}

	result.shardRegistryRows = shardRegistryRows
	return
}

// shardRegistryColumns are the columns of a row of shardRegistryRows.
var shardRegistryColumns = []string{"session_id", "file_key", "file_size", "shard_start", "shard_end", "shard_id", "channel_pos"}

// writeShardRegistry writes the plan's rows to jetsapi.compute_pipes_shard_registry.
func (result *ShardFileKeyResult) writeShardRegistry(exeCtx context.Context, dbpool *pgxpool.Pool) error {
	copyCount, err := dbpool.CopyFrom(exeCtx, pgx.Identifier{"jetsapi", "compute_pipes_shard_registry"},
		shardRegistryColumns, pgx.CopyFromRows(result.shardRegistryRows))
	if err != nil {
		return fmt.Errorf("while copying shard registry row to compute_pipes_shard_registry table: %v", err)
	}
	if int(copyCount) != len(result.shardRegistryRows) {
		return fmt.Errorf("error: expecting %d copied rows to compute_pipes_shard_registry table but got %d",
			len(result.shardRegistryRows), copyCount)
	}
	return nil
}

// splitsFilesOf reports how a channel's files of format and compression are
// assigned to shards when the cluster's shard_offset is offset: whether a file
// larger than the shard's maximum size is split across shards, and whether its
// shards are shares of its rows (a parquet file) rather than byte ranges. Without
// a shard_offset no file is split.
//
// A compressed csv or fixed-width file (snappy, gzip or zip) is not split: a
// byte range of a compressed stream is not a stream, a zip archive is read from
// its end, and a node finds its range's first row (the shard offset) in
// uncompressed bytes only. It is one shard, downloaded whole and decompressed
// as it is read, so a file too large for its node fails the pipeline there.
// Until 2026-11-29 it was split as an uncompressed file is, and each node read
// its fragment wrongly or failed. A parquet file's shards are shares of its
// rows, each downloaded whole, whatever the channel's compression.
//
// Decompressing a compressed file to the stage first, so that an uncompressed
// copy could be split, was weighed against this on 2026-12-03 and not chosen.
// Measured on a workstation (one reader, file cached) with a csv of 1 GB, 9.7
// million rows: read uncompressed in 11.7 s, as gzip (391 MB) in 18.5 to 18.9 s,
// as zip in 19.0 s, as snappy (658 MB) in 13.4 s; decompressing the gzip file
// to a local copy took 8.5 s. The copy would be written by one node before any
// other could read it, and needs a step and a stage location of its own; it
// pays off only where the sharding step's work per row, not the read, is what
// is slow.
func splitsFilesOf(format, compression string, offset int64) (doSplitFiles, byRows bool) {
	if offset <= 0 {
		return false, false
	}
	switch format {
	case "csv", "headerless_csv", "fixed_width":
		if compression != "none" && compression != "" {
			return false, false
		}
		return true, false
	case "parquet", "parquet_select":
		return true, true
	}
	return false, false
}

// assignFileShards assigns a channel's files, of format and compression, to
// shards, numbering them from 0, and records chanPos as their channel_pos.
func assignFileShards(s3Objects []*awsi.S3Object, format, compression string, shardSize, maxShardSize, offset int64,
	sessionId string, chanPos int) ([][]any, int) {
	doSplitFiles, byRows := splitsFilesOf(format, compression, offset)
	if byRows {
		return assignShardInfoParquet(s3Objects, shardSize, maxShardSize, doSplitFiles, sessionId, chanPos)
	}
	return assignShardInfo(s3Objects, shardSize, maxShardSize, offset, doSplitFiles, sessionId, chanPos)
}

func assignShardInfoParquet(s3Objects []*awsi.S3Object, shardSize, maxShardSize int64,
	doSplitFiles bool, sessionId string, chanPos int) ([][]any, int) {

	shardRegistryRows := make([][]any, 0, len(s3Objects))
	hasSentinelFile := len(sentinelFileName) > 0
	var currentShardId int
	var currentShardSize int64
	// Sort s3Objects by size incrementing to minimize the number of shards by grouping the small files together
	slices.SortFunc(s3Objects, func(a, b *awsi.S3Object) int {
		if a.Size < b.Size {
			return -1
		} else if a.Size > b.Size {
			return 1
		}
		return 0
	})

	iObj := 0
	for iObj < len(s3Objects) {
		obj := s3Objects[iObj]
		iObj++
		if obj.Size == 0 || (hasSentinelFile && strings.HasSuffix(obj.Key, sentinelFileName)) {
			continue
		}
		if obj.Size > maxShardSize && doSplitFiles {

			// Split the file into chunks, calculate the number of chuncks based on shardSize, then assign each chunk to a shard
			nbrShards := int(math.Ceil(float64(obj.Size) / float64(shardSize)))
			currentShardSize = 0
			for i := range nbrShards {
				shardRegistryRows = append(shardRegistryRows, []any{
					sessionId,
					obj.Key,
					obj.Size,
					int64(i),
					int64(nbrShards),
					currentShardId,
					chanPos,
				})
				currentShardId += 1
			}

		} else {
			// assign the file to it's own shard or with other files until reaching the shard size or max shard size
			if currentShardSize > 0 && currentShardSize+obj.Size > maxShardSize {
				// put obj in next shard
				currentShardId += 1
				currentShardSize = 0
			}
			shardRegistryRows = append(shardRegistryRows, []any{
				sessionId,
				obj.Key,
				obj.Size,
				int64(0),
				int64(0),
				currentShardId,
				chanPos,
			})
			currentShardSize += obj.Size
			if currentShardSize > shardSize {
				currentShardId += 1
				currentShardSize = 0
			}
		}
	}
	if currentShardSize > 0 {
		// close the current shard
		currentShardId += 1
	}
	return shardRegistryRows, currentShardId
}

func assignShardInfo(s3Objects []*awsi.S3Object, shardSize, maxShardSize, offset int64,
	doSplitFiles bool, sessionId string, chanPos int) ([][]any, int) {

	shardRegistryRows := make([][]any, 0, len(s3Objects))
	hasSentinelFile := len(sentinelFileName) > 0
	var currentShardId int
	var currentShardSize int64
	for _, obj := range s3Objects {
		if obj.Size == 0 || (hasSentinelFile && strings.HasSuffix(obj.Key, sentinelFileName)) {
			continue
		}
		if obj.Size > maxShardSize && doSplitFiles {
			// Split the file into chunks
			var start, nextStart int64
			var end int64
			reminder := obj.Size
			for reminder > 0 {
				if start+shardSize-currentShardSize >= obj.Size-1 {
					end = obj.Size - 1
					nextStart = 0
					reminder = 0
				} else {
					end = start + shardSize - currentShardSize
					nextStart = end + 1
					reminder -= shardSize - currentShardSize
				}
				if start > 0 {
					start -= offset
				}
				shardRegistryRows = append(shardRegistryRows, []any{
					sessionId,
					obj.Key,
					obj.Size,
					start,
					end,
					currentShardId,
					chanPos,
				})
				currentShardId += 1
				currentShardSize = 0
				start = nextStart
			}
		} else {
			if currentShardSize > 0 && currentShardSize+obj.Size > maxShardSize {
				// put obj in next shard
				currentShardId += 1
				currentShardSize = 0
			}
			shardRegistryRows = append(shardRegistryRows, []any{
				sessionId,
				obj.Key,
				obj.Size,
				int64(0),
				int64(0),
				currentShardId,
				chanPos,
			})
			currentShardSize += obj.Size
			if currentShardSize > shardSize {
				currentShardId += 1
				currentShardSize = 0
			}
		}
	}
	if currentShardSize > 0 {
		// close the current shard
		currentShardId += 1
	}
	return shardRegistryRows, currentShardId
}

func selectClusterShardingTier(totalSizeMb int, inputFormat string, clusterConfig *ClusterSpec) *ClusterShardingSpec {
	if len(clusterConfig.ClusterShardingTiers) == 0 {
		log.Printf("selectClusterShardingTier: cluster sharding: totalSizeMb: %d, DefaultShardSizeMb: %.3f, DefaultShardSizeBy: %.3f",
			totalSizeMb, clusterConfig.DefaultShardSizeMb, clusterConfig.DefaultShardSizeBy)
		return &ClusterShardingSpec{
			MaxNbrPartitions: clusterConfig.MaxNbrPartitions,
			ShardSizeMb:      clusterConfig.DefaultShardSizeMb,
			ShardSizeBy:      clusterConfig.DefaultShardSizeBy,
			ShardMaxSizeMb:   clusterConfig.DefaultShardMaxSizeMb,
			ShardMaxSizeBy:   clusterConfig.DefaultShardMaxSizeBy,
			MaxConcurrency:   clusterConfig.DefaultMaxConcurrency,
		}
	}
	for _, spec := range clusterConfig.ClusterShardingTiers {
		if spec.AppliesToFormat != "" && spec.AppliesToFormat != inputFormat {
			continue
		}
		if totalSizeMb >= spec.WhenTotalSizeGe {
			if spec.ShardSizeMb == 0 && spec.ShardSizeBy == 0 {
				spec.ShardSizeMb = clusterConfig.DefaultShardSizeMb
				spec.ShardSizeBy = clusterConfig.DefaultShardSizeBy
			}
			if spec.ShardMaxSizeMb == 0 && spec.ShardMaxSizeBy == 0 {
				spec.ShardMaxSizeMb = clusterConfig.DefaultShardMaxSizeMb
				spec.ShardMaxSizeBy = clusterConfig.DefaultShardMaxSizeBy
			}
			if spec.MaxConcurrency == 0 {
				spec.MaxConcurrency = clusterConfig.DefaultMaxConcurrency
			}
			log.Printf("selectClusterShardingTier: totalSizeMb: %d, spec.WhenTotalSizeGe: %d, select MaxNbrPartions: %d, shard size: %v, MaxConcurrency: %d",
				totalSizeMb, spec.WhenTotalSizeGe, spec.MaxNbrPartitions, spec.ShardSizeMb, spec.MaxConcurrency)
			// Note, if spec.NbrPartitions == 0, spec.NbrPartitions will be set to the
			// number of sharding node and capped to clusterConfig.MaxNbrPartitions
			return &spec
		}
	}
	log.Printf("selectClusterShardingTier: Fallthrough to default cluster settings: totalSizeMb: %d, DefaultShardSizeMb: %.3f, DefaultShardSizeBy: %.3f",
		totalSizeMb, clusterConfig.DefaultShardSizeMb, clusterConfig.DefaultShardSizeBy)
	return &ClusterShardingSpec{
		MaxNbrPartitions: clusterConfig.MaxNbrPartitions,
		ShardSizeMb:      clusterConfig.DefaultShardSizeMb,
		ShardSizeBy:      clusterConfig.DefaultShardSizeBy,
		ShardMaxSizeMb:   clusterConfig.DefaultShardMaxSizeMb,
		ShardMaxSizeBy:   clusterConfig.DefaultShardMaxSizeBy,
		MaxConcurrency:   clusterConfig.DefaultMaxConcurrency,
	}
}

// pruneIgnoredFileKeys removes from s3Objects every object whose key ends with one of
// the path suffixes listed in ignore, which is the value of the schema provider's
// ${JETS_IGNORE_FILE} env var: a '|'-delimited list of path suffixes, extension
// included (e.g. "run_properties.txt|notes/readme.txt").
//
// The match is strings.HasSuffix against the whole object key, so an entry may carry a
// path portion. Each entry is trimmed of surrounding whitespace first, so a list
// written as "a.txt | b.txt" prunes both rather than matching nothing (a key does not
// end in "a.txt "). An empty or absent ignore prunes nothing, and so does an entry that
// is empty after trimming, which is logged and skipped - an empty suffix matches every
// key, and pruning the whole folder is never what an unset value means.
//
// Note there is deliberately no '/' path boundary on the match: a configured value of
// ".txt" prunes every text file in the folder, and "filters.txt" also prunes
// "monthly_filters.txt". This is accepted because the value is site-configured - it is
// set by the schema event the producing lambda builds, not by anything found in the
// input folder - so a bad value is a configuration defect rather than untrusted input.
// If ${JETS_IGNORE_FILE} ever becomes client-supplied, the match needs a '/' boundary.
func pruneIgnoredFileKeys(s3Objects []*awsi.S3Object, ignore string) []*awsi.S3Object {
	if len(ignore) == 0 {
		return s3Objects
	}
	ignoredSuffixes := make([]string, 0, 4)
	for i, entry := range strings.Split(ignore, "|") {
		suffix := strings.TrimSpace(entry)
		if len(suffix) == 0 {
			log.Printf("Skipping empty entry %d of ${JETS_IGNORE_FILE} %q", i+1, ignore)
			continue
		}
		ignoredSuffixes = append(ignoredSuffixes, suffix)
	}
	if len(ignoredSuffixes) == 0 {
		return s3Objects
	}
	keptObjects := make([]*awsi.S3Object, 0, len(s3Objects))
	for _, obj := range s3Objects {
		if obj != nil && slices.ContainsFunc(ignoredSuffixes, func(suffix string) bool {
			return strings.HasSuffix(obj.Key, suffix)
		}) {
			log.Printf("Ignoring input file key %s, matching ${JETS_IGNORE_FILE}", obj.Key)
			continue
		}
		keptObjects = append(keptObjects, obj)
	}
	return keptObjects
}

// shardingFileSettingsOf is the format and compression the sharding step's nodes
// read their input channel ic with, which decide the cluster tier and how its
// files are split (selectClusterShardingTier, splitsFilesOf): the channel's own,
// else those of its schema provider (shardingSchemaProviderOf), else a stage
// channel's defaults, as ValidatePipeSpecConfig applies them. mainSp is the main
// input's schema provider.
//
// For step 0 the start syncs the channel with the main input's schema provider
// (syncInputChannelWithSchemaProvider), so the two agree. They differ when step 0
// carries a when that does not hold and a later step is the sharding step, whose
// channel is not synced with it, and on a stage channel with no format anywhere,
// which its nodes read as headerless_csv. Until 2026-11-29 the format was the
// main input schema provider's in every case.
func shardingFileSettingsOf(ic *InputChannelConfig, cpConfig *ComputePipesConfig,
	mainSp *SchemaProviderSpec) (format, compression string) {
	sp := shardingSchemaProviderOf(ic, cpConfig, mainSp)
	return shardingFormatOf(ic, sp), shardingCompressionOf(ic, sp)
}

// shardingSchemaProviderOf is the schema provider ic is resolved with: the one it
// names (step 0's names the main input's, _main_input_), else, for an input
// channel, the main input's, whose settings come from the source configuration.
// A stage channel naming none is resolved with its own settings and the stage
// defaults only: nil.
func shardingSchemaProviderOf(ic *InputChannelConfig, cpConfig *ComputePipesConfig,
	mainSp *SchemaProviderSpec) *SchemaProviderSpec {
	switch {
	case ic.SchemaProvider != "":
		if cpConfig != nil {
			if sp := cpConfig.GetSchemaProviderSpec(ic.SchemaProvider); sp != nil {
				return sp
			}
		}
		return mainSp
	case ic.Type == "stage":
		return nil
	}
	return mainSp
}

// shardingFormatOf is the format the sharding step's nodes read ic with: the
// channel's, else its schema provider's, else a stage channel's default,
// headerless_csv, as ValidatePipeSpecConfig applies it.
func shardingFormatOf(ic *InputChannelConfig, sp *SchemaProviderSpec) string {
	switch {
	case ic.Format != "":
		return ic.Format
	case sp != nil && sp.Format != "":
		return sp.Format
	case ic.Type == "stage":
		return "headerless_csv"
	}
	return ""
}

// shardingCompressionOf is the compression the sharding step's nodes read ic
// with: the input channel's, else its schema provider's (the start syncs the
// two, the channel first), else a stage channel's default, snappy, as
// ValidatePipeSpecConfig applies it, else none.
func shardingCompressionOf(ic *InputChannelConfig, sp *SchemaProviderSpec) string {
	switch {
	case ic.Compression != "":
		return ic.Compression
	case sp != nil && sp.Compression != "":
		return sp.Compression
	case ic.Type == "stage":
		return "snappy"
	}
	return "none"
}
