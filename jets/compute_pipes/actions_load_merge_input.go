package compute_pipes

import (
	"errors"
	"fmt"
	"log"
	"os"
	"runtime/debug"
	"strings"
)

func (cpCtx *ComputePipesContext) loadMergeInput(computePipesInputCh chan []any,
	inputChannelConfig *InputChannelConfig, fileNamesCh chan FileName) (err error) {

	defer func() {
		if r := recover(); r != nil {
			var buf strings.Builder
			fmt.Fprintf(&buf, "loadMergeInput: recovered error: %v\n", r)
			buf.WriteString(string(debug.Stack()))
			err = errors.New(buf.String())
			log.Println(err)
		}
		close(computePipesInputCh)
	}()

	// Load the merge input files
	if inputChannelConfig == nil || inputChannelConfig.Type != "stage" {
		err = fmt.Errorf("unexpected error: invalid input channel config for loadMergeInput, must be type 'stage', got: %+v", inputChannelConfig)
		log.Println(err)
		cpCtx.ChResults.LoadFromS3FilesResultCh <- LoadFromS3FilesResult{LoadRowCount: 0, BadRowCount: 0, Err: err}
		return
	}
	channelInfo := cpCtx.CpConfig.GetChannelSpec(inputChannelConfig.Name)
	if channelInfo == nil {
		err = fmt.Errorf("unexpected error: Channel info not found for channel '%s'", inputChannelConfig.Name)
		log.Println(err)
		cpCtx.ChResults.LoadFromS3FilesResultCh <- LoadFromS3FilesResult{LoadRowCount: 0, BadRowCount: 0, Err: err}
		return
	}
	inputDomainClass := channelInfo.ClassName
	stageColumns := stageColumnsToCheck(inputChannelConfig, channelInfo)

	var castToRdfTxtTypeFncs []*CastToRdfTxtFnc
	if len(inputDomainClass) > 0 {
		castToRdfTxtTypeFncs, err = BuildCastToRdfTxtFunctions(inputDomainClass, channelInfo.Columns)
		if err != nil {
			cpCtx.ChResults.LoadFromS3FilesResultCh <- LoadFromS3FilesResult{LoadRowCount: 0, BadRowCount: 0, Err: err}
			return
		}
	}

	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Printf("%s node %d Load MERGE input channel '%s', domain class '%s'", cpCtx.SessionId, cpCtx.NodeId, inputChannelConfig.Name, inputDomainClass)
		if castToRdfTxtTypeFncs == nil {
			log.Printf("%s node %d No cast to rdf type functions for MERGE input", cpCtx.SessionId, cpCtx.NodeId)
		} else {
			buf := strings.Builder{}
			for i, fnc := range castToRdfTxtTypeFncs {
				if i > 0 {
					buf.WriteString(", ")
				}
				if fnc != nil {
					fmt.Fprintf(&buf, "%s", fnc.String())
				} else {
					fmt.Fprintf(&buf, "<nil>")
				}
			}
			log.Printf("%s node %d Cast to rdf type for MERGE input: %s", cpCtx.SessionId, cpCtx.NodeId, buf.String())
		}
	}

	// The start resolved the channel (resolveMergeChannels); a config written by
	// an earlier release did not, and the defaults are the same either way.
	applyMergeChannelDefaults(inputChannelConfig)

	samplingMaxCount := int64(inputChannelConfig.SamplingMaxCount)
	var count, totalRowCount, badRowCount, totalBadRowCount int64
	inputFormat := inputChannelConfig.Format
	gotMaxRecordCount := false

	// A merge channel is read as csv only. The start refuses one it can see in
	// another format (validateMergeChannelFormats); a format a schema provider
	// supplies only at run time is refused here, before any file is read.
	if !isMergeChannelFormat(inputFormat) {
		err = fmt.Errorf("error: merge channel '%s' has format '%s' (as resolved for the run): a merge channel is "+
			"read as %s only; write the stage it reads in one of them, or read it as the step's input_channel",
			inputChannelConfig.Name, inputFormat, strings.Join(mergeChannelFormats, " or "))
		log.Println(cpCtx.SessionId, "node", cpCtx.NodeId, err)
		cpCtx.ChResults.LoadFromS3FilesResultCh <- LoadFromS3FilesResult{Err: err}
		return
	}

	for localInFile := range fileNamesCh {
		count, badRowCount = 0, 0 // this file's, not the previous file's when this one fails to open
		localInFile.StageColumns, localInFile.StageChannel = stageColumns, inputChannelConfig.Name
		// Read with the merge channel's own settings, not the main input's
		localInFile.ReadChannel = inputChannelConfig
		if gotMaxRecordCount {
			// Don't read more records
			os.Remove(localInFile.LocalFileName)
			continue
		}
		if samplingMaxCount > 0 {
			// The channel's count caps the node's rows from it, not each file's:
			// the read keeps at most what is left of it.
			localInFile.RowsLeft = samplingMaxCount - totalRowCount
		}
		if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
			log.Printf("%s node %d Loading merge file '%s'", cpCtx.SessionId, cpCtx.NodeId, localInFile.InFileKeyInfo.key)
		}
		// Encapsulte the switch so to factor out file handling
		err = func() error {
			var err error
			var fileHd *os.File
			fileHd, err = os.Open(localInFile.LocalFileName)
			if err != nil {
				// Reported to the node once, below
				return fmt.Errorf("while opening temp file '%s' (LoadFiles): %v", localInFile.LocalFileName, err)
			}
			defer func() {
				fileHd.Close()
				os.Remove(localInFile.LocalFileName)
			}()

			// A stage the start could not see written as parquet (its format given
			// only at run time, or the stage written by another run) is refused
			// before a row of it is parsed (refuseParquetMergeFile).
			if err = refuseParquetMergeFile(fileHd, &localInFile, inputChannelConfig); err != nil {
				return err
			}
			switch inputFormat {
			case "csv", "headerless_csv":
				count, badRowCount, err = cpCtx.ReadCsvFile(
					&localInFile, fileHd, castToRdfTxtTypeFncs, nil, computePipesInputCh, nil)

			default:
				err = fmt.Errorf("%s node %d, error: unsupported file format: %s", cpCtx.SessionId, cpCtx.NodeId, inputFormat)
			}
			// The reader's error, ErrKillSwitch included, is the node's: until
			// 2026-11-28 this returned nil, so a merge channel that failed to
			// read stopped feeding the node and the node went on as if complete.
			return err
		}()

		totalRowCount += count
		totalBadRowCount += badRowCount
		if err != nil {
			log.Println(cpCtx.SessionId, "node", cpCtx.NodeId, "LoadMergeFile returned error", err)
			cpCtx.ChResults.LoadFromS3FilesResultCh <- LoadFromS3FilesResult{LoadRowCount: totalRowCount, BadRowCount: totalBadRowCount, Err: err}
			return
		}
		if samplingMaxCount > 0 && totalRowCount >= samplingMaxCount {
			gotMaxRecordCount = true
		}
	}
	cpCtx.ChResults.LoadFromS3FilesResultCh <- LoadFromS3FilesResult{LoadRowCount: totalRowCount, BadRowCount: totalBadRowCount}
	return
}

// resolveMergeChannels settles the file settings each merge channel of the
// step's input channel (pipeConfig[0]'s, the only one a node reads merge
// channels from) is read with, as the start does for a main input channel of
// type stage: what the merge channel sets, then what its schema_provider sets,
// then the stage defaults (applyMergeChannelDefaults). The node reads a merge
// channel's files with these and nothing of the main input channel's.
//
// The schema provider is read, not written: a main input channel's settings are
// also written back onto its schema provider (syncInputChannelWithSchemaProvider),
// and a merge channel's are not, so a setting authored on a merge channel does
// not reach the output channels that share its schema provider.
func resolveMergeChannels(cpConfig *ComputePipesConfig, pipeConfig []PipeSpec) error {
	if len(pipeConfig) == 0 {
		return nil
	}
	ic := &pipeConfig[0].InputChannel
	for i := range ic.MergeChannels {
		mc := &ic.MergeChannels[i]
		if len(mc.SchemaProvider) > 0 {
			sp := cpConfig.GetSchemaProviderSpec(mc.SchemaProvider)
			if sp == nil {
				return fmt.Errorf("configuration error: merge channel '%s' of input_channel '%s' has reference to "+
					"schema_provider %s, which does not exist", mc.Name, ic.Name, mc.SchemaProvider)
			}
			readOnly := *sp
			syncInputChannelWithSchemaProvider(mc, &readOnly)
		}
		applyMergeChannelDefaults(mc)
	}
	return nil
}

// applyMergeChannelDefaults gives a merge channel the defaults of a stage
// channel, which is what a merge channel reads: ',' delimited, headerless_csv,
// snappy compressed, as a stage output channel writes by default. Until
// 2026-11-28 a merge channel had no defaults of its own, and its files were
// read with the main input channel's settings whatever it set.
func applyMergeChannelDefaults(mc *InputChannelConfig) {
	if mc.Delimiter == 0 {
		mc.Delimiter = ','
	}
	if len(mc.Format) == 0 {
		mc.Format = "headerless_csv"
	}
	if len(mc.Compression) == 0 {
		mc.Compression = "snappy"
	}
}
