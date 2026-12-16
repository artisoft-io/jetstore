package compute_pipes

import (
	"encoding/json"
	"fmt"
	"log"

	"github.com/apache/arrow/go/v17/arrow/memory"
	"github.com/apache/arrow/go/v17/parquet"
	"github.com/apache/arrow/go/v17/parquet/file"
	"github.com/apache/arrow/go/v17/parquet/pqarrow"
	"github.com/artisoft-io/jetstore/jets/awsi"
	jschema "github.com/artisoft-io/jetstore/jets/schema"
)

// The main input's columns of a parquet sharding step, on a node. Added
// 2026-12-13.
//
// The node's main input read (loadMainInput) and StartComputePipes run on two
// goroutines, and the columns of a parquet main input with none declared are
// known only from the node's first file. The read resolves them, once, from that
// file's schema, before it reads a row of it (resolveParquetMainInput): the
// declared columns, or the file's columns, the partfile_key_component columns and
// the columns added to input_row, made unique (a second a is a_2), the originals
// kept. It then builds the casts to the domain class from them, reads every file
// under them, and hands the schema over to StartComputePipes, which reads the
// columns once it has received it (inputRowColumnsOfSchema) and writes nothing.
//
// Until 2026-12-13 StartComputePipes wrote the columns from the schema while the
// read went on to the node's next file and read them there, a data race; and the
// casts were built before the first file was read, from no columns when none
// were declared, so a run with a domain class panicked on its first value.

// resolveParquetMainInput resolves the main input's columns from the schema of
// the node's first parquet file, read through fileReader, then hands the schema
// to StartComputePipes on inputSchemaCh and, on node 0, saves it to s3.
func (cpCtx *ComputePipesContext) resolveParquetMainInput(filePath *FileName, fileReader parquet.ReaderAtSeeker,
	inputSchemaCh chan<- *ParquetSchemaInfo) error {
	// The file is read again by ReadParquetFileV2: the parquet reader is given it
	// without its Close, which closing the reader would call.
	pqFileReader, err := file.NewParquetReader(struct{ parquet.ReaderAtSeeker }{fileReader})
	if err != nil {
		return fmt.Errorf("while opening the parquet file reader for '%s' (LoadFiles): %v", filePath.LocalFileName, err)
	}
	defer pqFileReader.Close()
	reader, err := pqarrow.NewFileReader(pqFileReader, pqarrow.ArrowReadProperties{}, memory.NewGoAllocator())
	if err != nil {
		return fmt.Errorf("while opening the pqarrow file reader for '%s' (LoadFiles): %v", filePath.LocalFileName, err)
	}
	schema, err := reader.Schema()
	if err != nil || schema == nil {
		return fmt.Errorf("while getting the arrow schema for '%s' (LoadFiles): %v", filePath.LocalFileName, err)
	}
	parquetSchemaInfo := NewParquetSchemaInfo(schema)
	fileColumns := parquetSchemaInfo.Columns()
	if len(fileColumns) == 0 {
		return fmt.Errorf("error: input_parquet_schema has no columns (the parquet file '%s')", filePath.InFileKeyInfo.key)
	}
	mainInput := cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput
	if len(mainInput.InputColumns) == 0 {
		// The columns of the run's first file, which the sharding start read, else
		// of the node's first: every file must have them, this one included, and
		// the node takes them in their order (main_input_file_columns.go)
		first := &parquetFirstFile{key: filePath.InFileKeyInfo.key, columns: fileColumns}
		if len(mainInput.FileHeader) > 0 {
			first = &parquetFirstFile{key: mainInput.FileHeaderKey, columns: mainInput.FileHeader}
			if err = checkParquetFileColumns(filePath.InFileKeyInfo.key, fileColumns, first); err != nil {
				return err
			}
			parquetSchemaInfo = parquetSchemaInfo.inColumnOrder(first.columns)
		}
		mainInput.InputColumns = parquetInputColumns(first.columns, cpCtx)
		cpCtx.parquetFirstFile = first
	}
	unique := jschema.NewHeadersUniquefied(mainInput.InputColumns)
	mainInput.InputColumns = unique.UniqueHeaders
	cpCtx.parquetInputRowColumns = InputRowColumns{MainInput: mainInput.InputColumns}
	if unique.Modified {
		cpCtx.parquetInputRowColumns.OriginalHeaders = unique.OriginalHeaders
		mainInput.OriginalInputColumns = unique.OriginalHeaders
	}

	// Hand the schema over: StartComputePipes reads the columns from here on
	inputSchemaCh <- parquetSchemaInfo

	if cpCtx.ComputePipesArgs.NodeId == 0 {
		// save schema info to s3
		schemaInfo, err := json.Marshal(parquetSchemaInfo)
		if err != nil {
			return fmt.Errorf("while making json from parquet schema info: %v", err)
		}
		fileKey := fmt.Sprintf("%s/process_name=%s/session_id=%s/input_parquet_schema.json",
			awsi.JetStoreStagePrefix(), cpCtx.ProcessName, cpCtx.SessionId)
		log.Printf("Saving parquet schema to: %s", fileKey)
		if err = awsi.UploadBufToS3("", fileKey, schemaInfo); err != nil {
			return fmt.Errorf("while uploading parquet schema info to s3: %v", err)
		}
	}
	return nil
}

// inputRowColumnsOfSchema returns the main input's row columns of a parquet
// sharding step, which the read resolved from the schema it handed over
// (resolveParquetMainInput): StartComputePipes calls it once it has received the
// schema, and it only reads them. The original headers are given when the node
// made the columns unique.
func (cpCtx *ComputePipesContext) inputRowColumnsOfSchema(inputParquetSchema *ParquetSchemaInfo) (InputRowColumns, error) {
	irc := cpCtx.parquetInputRowColumns
	if len(irc.MainInput) == 0 || len(inputParquetSchema.Columns()) == 0 {
		return irc, fmt.Errorf("error: input_parquet_schema has no columns")
	}
	return irc, nil
}
