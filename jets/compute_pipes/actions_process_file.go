package compute_pipes

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// From loader's processFileAndReportStatus

func (cpCtx *ComputePipesContext) ProcessFilesAndReportStatus(ctx context.Context, dbpool *pgxpool.Pool) error {

	cpCtx.ChResults = &ChannelResults{
		// Channels created by the entity responsible to close them
		InputSpan:    &InputSpan{},
		RetainWindow: &RetainWindowDrops{},
		RowErrors:    &RowErrorCounts{},
	}

	key, err := cpCtx.InsertPipelineExecutionStatus(dbpool)
	if err != nil {
		return fmt.Errorf("error while inserting the initial entry in pipeline_execution_details (start node): %v", err)
	}

	// read the file(s) or merge them depending on the main pipe
	// --------------------
	processingErrors := make([]string, 0)
	// mergeResult is the merge's synthetic DAG edge, held across the branch so
	// it can join the writer results below. A merge reports through none of the
	// result channels — it runs in this thread — so without this the worker
	// writes no child row at all.
	var mergeResult *ComputePipesResult
	if cpCtx.ComputePipesArgs.MergeFiles {
		// Last step, merging all the part files into a single output file
		// Special case, we're not calling StartComputePipes
		mergeResult, err = cpCtx.StartMergeFiles(dbpool)
	} else {
		err = cpCtx.LoadFiles(ctx, dbpool)
	}
	if err != nil {
		processingErrors = append(processingErrors, err.Error())
	}

	// // Collect the results of each pipes and save it to database
	// saveResultsCtx := NewSaveResultsContext(dbpool)
	// saveResultsCtx.JetsPartition = cpCtx.JetsPartitionLabel
	// saveResultsCtx.NodeId = cpCtx.NodeId
	// saveResultsCtx.SessionId = cpCtx.SessionId

	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println(cpCtx.SessionId, "**!@@ CP RESULT = Downloaded from s3:")
	}
	var totalInputFileSize int64
	var totalInputFileCount int
	for downloadResult := range cpCtx.DownloadS3ResultCh {
		if downloadResult.Err != nil {
			log.Println(cpCtx.SessionId, "node", cpCtx.NodeId, "Downloaded", downloadResult.InputFilesCount,
				"files from s3, total size:", float64(downloadResult.TotalFilesSize)/1024/1024, "MB, err:", downloadResult.Err)
		}
		totalInputFileSize += downloadResult.TotalFilesSize
		totalInputFileCount += downloadResult.InputFilesCount
		// var r *ComputePipesResult
		// r = &ComputePipesResult{
		// 	TableName:    "Downloaded files from s3",
		// 	CopyRowCount: int64(downloadResult.InputFilesCount),
		// 	Err:          downloadResult.Err,
		// }
		// saveResultsCtx.Save("S3 Download", r)
		if downloadResult.Err != nil {
			err = downloadResult.Err
			processingErrors = append(processingErrors, downloadResult.Err.Error())
		}
	}
	if cpCtx.ComputePipesArgs.MergeFiles && totalInputFileCount == 0 && len(cpCtx.InputFileKeys) > 0 {
		// The s3 multipart-copy merge path never downloads the input files, so
		// DownloadS3ResultCh closes without sending and both file counts stay
		// 0. The values are in hand here — the merge reads the same slice — and
		// they are the only volume a copy-path merge can report, since it moves
		// bytes and never parses a record.
		for _, fk := range cpCtx.InputFileKeys[0] {
			if fk != nil {
				totalInputFileSize += int64(fk.size)
				totalInputFileCount += 1
			}
		}
	}

	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println("**@= CP RESULT = Loaded from s3:")
	}
	var loadedRowCount int64
	var badRowCount int64
	// unknownRecordTypeCount: the bad rows that are fixed-width lines of a record
	// type with no columns (LoadFromS3FilesResult.UnknownRecordTypeCount)
	var unknownRecordTypeCount int64
	if cpCtx.ChResults.LoadFromS3FilesResultCh != nil {
		for loadFromS3FilesResult := range cpCtx.ChResults.LoadFromS3FilesResultCh {
			if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
				log.Println(cpCtx.SessionId, "node", cpCtx.NodeId, "Loaded", loadFromS3FilesResult.LoadRowCount,
					"rows from s3 files with", loadFromS3FilesResult.BadRowCount, "bad rows", loadFromS3FilesResult.Err)
			}
			// r = &ComputePipesResult{
			// 	TableName:    "Loaded rows from s3 files",
			// 	CopyRowCount: loadFromS3FilesResult.LoadRowCount,
			// 	Err:          loadFromS3FilesResult.Err,
			// }
			// saveResultsCtx.Save("S3 Readers", r)
			loadedRowCount += loadFromS3FilesResult.LoadRowCount
			badRowCount += loadFromS3FilesResult.BadRowCount
			unknownRecordTypeCount += loadFromS3FilesResult.UnknownRecordTypeCount
			if loadFromS3FilesResult.Err != nil {
				processingErrors = append(processingErrors, loadFromS3FilesResult.Err.Error())
				if err == nil {
					err = loadFromS3FilesResult.Err
				}
			}
		}
	}
	if loadErr := onlyBadRowsError(cpCtx.NodeId, loadedRowCount, badRowCount, unknownRecordTypeCount); loadErr != nil {
		processingErrors = append(processingErrors, loadErr.Error())
		if err == nil {
			err = loadErr
		}
	}
	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println("**@= CHECKING jetrules results from JetrulesWorkerResultCh:")
	}
	// get jetrules results from JetrulesWorkerResultCh
	var reteSessionCount int64
	var reteSessionErrors int64
	if cpCtx.ChResults.JetrulesWorkerResultCh != nil {
		for workerResultCh := range cpCtx.ChResults.JetrulesWorkerResultCh {
			for jrResults := range workerResultCh {
				reteSessionCount += jrResults.ReteSessionCount
				reteSessionErrors += jrResults.ErrorsCount
				if jrResults.Err != nil {
					processingErrors = append(processingErrors, jrResults.Err.Error())
					if err == nil {
						err = jrResults.Err
					}
				}
			}
		}
	}
	if reteSessionErrors > 0 {
		log.Printf("WARNING: rete session got %d data errors\n", reteSessionErrors)
	}

	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println("**@= CHECKING clustering results from ClusteringResultCh:")
	}
	// get clustering results from ClusteringResultCh
	if cpCtx.ChResults.ClusteringResultCh != nil {
		for clusteringResultCh := range cpCtx.ChResults.ClusteringResultCh {
			for clusteringResult := range clusteringResultCh {
				if clusteringResult.Err != nil {
					processingErrors = append(processingErrors, clusteringResult.Err.Error())
					if err == nil {
						err = clusteringResult.Err
					}
				}
			}
		}
	}
	// log.Println("** CHECKING clustering results DONE :: err?", err)

	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println("**@= CP RESULT = Copy2DbResultCh:")
	}
	var outputRowCount int64
	// channelResults collects the writer results that outputRowCount sums away,
	// so the per-channel detail can be recorded alongside the worker's total.
	// The identity was always in hand here; only the += discarded it.
	channelResults := make([]ComputePipesResult, 0)
	if mergeResult != nil {
		// Not summed into outputRowCount: the merge has no row count, and
		// RowCountUnknown is what carries that into the child row.
		channelResults = append(channelResults, *mergeResult)
	}
	if cpCtx.ChResults.Copy2DbResultCh != nil {
		for table := range cpCtx.ChResults.Copy2DbResultCh {
			// log.Println("**@= Write DB table results:")
			for copy2DbResult := range table {
				outputRowCount += copy2DbResult.CopyRowCount
				channelResults = append(channelResults, copy2DbResult)
				// saveResultsCtx.Save("DB Inserts", &copy2DbResult)
				// log.Println("**@= Inserted", copy2DbResult.CopyRowCount, "rows in table", copy2DbResult.TableName, "::", copy2DbResult.Err)
				if copy2DbResult.Err != nil {
					processingErrors = append(processingErrors, copy2DbResult.Err.Error())
					if err == nil {
						err = copy2DbResult.Err
					}
				}
			}
		}
	}
	// log.Println("**@= CP RESULT = Copy2DbResultCh: DONE")

	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println("**@= CP RESULT = WritePartitionsResultCh:")
	}
	if cpCtx.ChResults.WritePartitionsResultCh != nil {
		for splitter := range cpCtx.ChResults.WritePartitionsResultCh {
			// log.Println("**@= Read SPLITTER ComputePipesResult from writePartitionsResultCh:")
			for partitionWriterResult := range splitter {
				// saveResultsCtx.Save("Jets Partition Writer", &partitionWriterResult)
				outputRowCount += partitionWriterResult.CopyRowCount
				channelResults = append(channelResults, partitionWriterResult)
				// log.Println("**@= Wrote", partitionWriterResult.CopyRowCount, "rows in", partitionWriterResult.PartsCount, "partfiles for", partitionWriterResult.TableName, "::", partitionWriterResult.Err)
				if partitionWriterResult.Err != nil {
					processingErrors = append(processingErrors, partitionWriterResult.Err.Error())
					if err == nil {
						err = partitionWriterResult.Err
					}
				}
			}
		}
	}
	// log.Println("**@= CP RESULT = WritePartitionsResultCh: DONE")

	// Get the result from S3DeviceManager
	// cpCtx.S3DeviceMgr == nil when cpCtx.ComputePipesArgs.MergeFiles == true
	if cpCtx.S3DeviceMgr != nil {
		if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
			log.Println("**@= Waiting on S3DeviceMgr.ClientsWg.Wait")
		}
		cpCtx.S3DeviceMgr.ClientsWg.Wait()
		close(cpCtx.S3DeviceMgr.WorkersTaskCh)
		if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
			log.Println("**@= Waiting on S3DeviceMgr.ClientsWg.Wait DONE")
		}
	}
	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println("**@= CP RESULT = S3PutObjectResultCh:")
	}
	if cpCtx.ChResults.S3PutObjectResultCh != nil {
		for s3DeviceManagerResult := range cpCtx.ChResults.S3PutObjectResultCh {
			if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
				log.Printf("%s node %d Put %d part files to s3", cpCtx.SessionId, cpCtx.NodeId, s3DeviceManagerResult.PartsCount)
			}
			if s3DeviceManagerResult.Err != nil {
				processingErrors = append(processingErrors, s3DeviceManagerResult.Err.Error())
				if err == nil {
					err = s3DeviceManagerResult.Err
				}
			}
		}
	}
	// log.Println("**@= CP RESULT = S3PutObjectResultCh DONE")

	// Check for error from compute pipes
	close(cpCtx.ErrCh)
	for cpErr := range cpCtx.ErrCh {
		// got an error during compute pipes processing
		log.Printf("%s node %d got error from Compute Pipes processing: %v", cpCtx.SessionId, cpCtx.NodeId, cpErr)
		if err == nil {
			err = cpErr
		}
		// r = &ComputePipesResult{
		// 	CopyRowCount: loadFromS3FilesResult.LoadRowCount,
		// 	Err:          cpErr,
		// }
		// saveResultsCtx.Save("CP Errors", r)
		processingErrors = append(processingErrors, fmt.Sprintf("got error from Compute Pipes processing: %v", cpErr))
	}

	// registering the load
	// ---------------------------------------
	// A node the kill switch stopped is "interrupted" here and returns
	// ErrKillSwitch below, as every other error, so its worker fails and the
	// run is failed (StatusUpdate.CoordinateWork).
	var status string
	switch err {
	case nil:
		status = "completed"
	case ErrKillSwitch:
		status = "interrupted"
	default:
		status = "failed"
	}
	var errMessage string
	if len(processingErrors) > 0 {
		errMessage = strings.Join(processingErrors, ",")
		log.Println(cpCtx.SessionId, "node", cpCtx.NodeId, errMessage)
	}

	// Register the result of this shard with pipeline_execution_details
	err2 := cpCtx.UpdatePipelineExecutionStatus(dbpool, key,
		int(loadedRowCount), int(badRowCount), int(totalInputFileSize/1024/1024), totalInputFileCount,
		int(reteSessionCount), int(outputRowCount), cpCtx.recordedStepId(), status, errMessage)
	if err2 != nil {
		return fmt.Errorf("error while registering the load (cpipesSM): %v", err2)
	}
	// The node's input span, when a map_record step names a span column.
	// Additive, as the channel detail below: logged rather than returned.
	if err2 = RecordInputSpan(context.Background(), dbpool, key, cpCtx.ChResults.InputSpan); err2 != nil {
		log.Printf("%s node %d %v", cpCtx.SessionId, cpCtx.NodeId, err2)
	}
	// The records the node's retain window dropped, by reason, likewise.
	if err2 = RecordRetainWindow(context.Background(), dbpool, key, cpCtx.ChResults.RetainWindow); err2 != nil {
		log.Printf("%s node %d %v", cpCtx.SessionId, cpCtx.NodeId, err2)
	}

	// The errors the node's operators met, written to process_errors or not, likewise.
	if err2 = RecordRowErrorCounts(context.Background(), dbpool, key, cpCtx.ChResults.RowErrors); err2 != nil {
		log.Printf("%s node %d %v", cpCtx.SessionId, cpCtx.NodeId, err2)
	}

	// Those errors by error code, likewise.
	if err2 = RecordErrorCodeCounts(context.Background(), dbpool, key, cpCtx.ChResults.RowErrors); err2 != nil {
		log.Printf("%s node %d %v", cpCtx.SessionId, cpCtx.NodeId, err2)
	}

	// Register the per-channel detail of this shard with
	// pipeline_execution_details' child table. One row per DAG edge, so the
	// aggregate above can be read back as the flow it came from. Additive: the
	// worker row keeps its grain and the error is logged rather than returned,
	// see InsertChannelExecutionDetails.
	InsertChannelExecutionDetails(dbpool, key, cpCtx.SessionId,
		AggregateChannelResults(channelResults))

	return err
}

// RegisterNodeError records in pipeline_execution_details a node that failed before
// processing its files, i.e. before ProcessFilesAndReportStatus registers the node.
// cpConfig is the node's config, whose CommonRuntimeArgs must be set.
func (args *ComputePipesNodeArgs) RegisterNodeError(dbpool *pgxpool.Pool, cpConfig *ComputePipesConfig, nodeErr error) error {
	cpCtx := &ComputePipesContext{
		ComputePipesArgs: ComputePipesArgs{
			ComputePipesNodeArgs:   *args,
			ComputePipesCommonArgs: *cpConfig.CommonRuntimeArgs,
		},
		CpConfig: cpConfig,
	}
	key, err := cpCtx.InsertPipelineExecutionStatus(dbpool)
	if err != nil {
		return fmt.Errorf("while registering node error: %v", err)
	}
	err = cpCtx.UpdatePipelineExecutionStatus(dbpool, key, 0, 0, 0, 0, 0, 0,
		cpCtx.recordedStepId(), "failed", nodeErr.Error())
	if err != nil {
		return fmt.Errorf("while registering node error: %v", err)
	}
	return nil
}

// InsertPipelineExecutionStatus inserts the worker's row of
// pipeline_execution_details, 'in progress', and returns its key. The row
// names its step from the start, since release 4.1.26: cpipes_step_id
// (RecordedStepId) in the insert, and the step index with a statement of its
// own right after it (recordStepIndex), so that a database without the column
// loses only the index. Until then both were written when the worker's status
// was, so a worker that never reached its update had no step.
func (cpCtx *ComputePipesContext) InsertPipelineExecutionStatus(dbpool *pgxpool.Pool) (int, error) {
	// log.Printf("Inserting status 'in progress' to pipeline_execution_details table")
	stmt := `INSERT INTO jetsapi.pipeline_execution_details (
							status, pipeline_config_key, pipeline_execution_status_key, 
							client, process_name, main_input_session_id, session_id, source_period_key,
							shard_id, jets_partition, user_email, cpipes_step_id) 
							VALUES ('in progress', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) 
							RETURNING key`
	var key int
	err := dbpool.QueryRow(context.Background(), stmt,
		cpCtx.PipelineConfigKey, cpCtx.PipelineExecKey, cpCtx.Client, cpCtx.ProcessName,
		cpCtx.InputSessionId, cpCtx.SessionId, cpCtx.SourcePeriodKey,
		cpCtx.NodeId, cpCtx.JetsPartitionLabel, cpCtx.UserEmail, cpCtx.recordedStepId()).Scan(&key)
	if err != nil {
		return 0, fmt.Errorf("error inserting in jetsapi.pipeline_execution_details table: %v", err)
	}
	cpCtx.recordStepIndex(dbpool, key)
	return key, nil
}
func (cpCtx *ComputePipesContext) UpdatePipelineExecutionStatus(
	dbpool *pgxpool.Pool, key int,
	inputRowCount, badRowCount, totalFilesSizeMb, inputFilesCount, reteSessionCount, outputRowCount int,
	cpipesStepId, status, errMessage string) error {
	// log.Printf("Updating status '%s' to pipeline_execution_details table", status)
	stmt := `UPDATE jetsapi.pipeline_execution_details SET (
							cpipes_step_id, status, error_message, input_records_count, input_bad_records_count,
							input_files_size_mb, input_files_count, rete_sessions_count, output_records_count, last_update) 
							= ($1, $2, $3, $4, $5, $6, $7, $8, $9, DEFAULT) WHERE key = $10`
	_, err := dbpool.Exec(context.Background(), stmt,
		cpipesStepId, status, errMessage, inputRowCount, badRowCount, totalFilesSizeMb, inputFilesCount,
		reteSessionCount, outputRowCount, key)
	if err != nil {
		return fmt.Errorf("error updating in jetsapi.pipeline_execution_details table: %v", err)
	}
	return nil
}

// onlyBadRowsError is the error of a node that loaded no valid row and got bad
// rows, or nil. A node whose bad rows are all fixed-width lines of a record type
// with no columns (unknownRecordTypeCount, see readFixedWidthFile) read a file the
// layout leaves those lines out of (a header and a trailer, say), and is not
// failed for it: it loaded nothing, as it did before those lines were counted.
func onlyBadRowsError(nodeId int, loadedRowCount, badRowCount, unknownRecordTypeCount int64) error {
	if loadedRowCount == 0 && badRowCount-unknownRecordTypeCount > 0 {
		return fmt.Errorf("error: node %d loaded no valid rows and got %d bad rows", nodeId, badRowCount)
	}
	return nil
}
