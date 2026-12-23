package compute_pipes

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"time"

	"github.com/apache/arrow/go/v17/arrow"
	"github.com/apache/arrow/go/v17/arrow/memory"
	"github.com/apache/arrow/go/v17/parquet"
	"github.com/apache/arrow/go/v17/parquet/file"
	"github.com/apache/arrow/go/v17/parquet/pqarrow"
	pqschema "github.com/apache/arrow/go/v17/parquet/schema"
	jschema "github.com/artisoft-io/jetstore/jets/schema"
)

func (cpCtx *ComputePipesContext) ReadParquetFileV2(filePath *FileName,
	fileReader parquet.ReaderAtSeeker, readBatchSize int64,
	castToRdfTxtTypeFncs []*CastToRdfTxtFnc, reorderColumnsOnRead []int,
	computePipesInputCh chan<- []any) (int64, error) {

	var inputColumns []string
	var err error
	// The main input's file, read with the main input channel's settings. A
	// merge channel's file is read by the csv reader only (loadMergeInput), and
	// a merge channel in another format is refused at the start
	// (validateMergeChannelFormats): until 2026-12-13 this reader carried a
	// merge channel's branch that nothing reached.
	inputChannelConfig := &cpCtx.CpConfig.PipesConfig[0].InputChannel
	if filePath.ReadChannel != nil {
		return 0, fmt.Errorf("error: merge channel '%s' reads '%s' as parquet: a merge channel is read as csv only",
			filePath.ReadChannel.Name, filePath.InFileKeyInfo.key)
	}
	samplingRate := int64(inputChannelConfig.SamplingRate)
	samplingMaxCount := filePath.samplingMaxCountOf(inputChannelConfig.SamplingMaxCount)

	// Here nbrColumns is the nbr of columns in the parquet file (excluding the extra columns added by the process).
	// With no columns declared, the main input's first file is read whole, and
	// the columns are taken from its schema (parquetInputColumns). Until
	// 2026-12-13 the count was then the negative number of the added columns,
	// and the read panicked on its first row.
	var nbrColumns int
	nbrAddedColumns := len(cpCtx.AddionalInputHeaders)
	if n := len(cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput.InputColumns); n > 0 {
		nbrColumns = n - len(cpCtx.PartFileKeyComponents) - len(cpCtx.AddionalInputHeaders)
		if nbrColumns < 0 {
			// Fewer than the columns added to the file's: a panic until 2026-12-13
			return 0, fmt.Errorf("error: the main input has %d columns, fewer than its %d partfile_key_component "+
				"and input_row columns, reading the parquet file '%s'", n,
				len(cpCtx.PartFileKeyComponents)+len(cpCtx.AddionalInputHeaders), filePath.InFileKeyInfo.key)
		}
	}
	if nbrColumns > 0 {
		// Read specified columns
		inputColumns = cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput.InputColumns[:nbrColumns]
		// The record reader reads each field once, so a column named twice would
		// drop its second mention and move every later column's value one place
		// left: refused, before any row is read. Until 2026-12-13 it was read so.
		if err = refuseColumnReadTwice(inputColumns, filePath.InFileKeyInfo.key); err != nil {
			return 0, err
		}
	}
	// The file's columns are read by name, in the channel's order: a reorder of
	// their positions in the file does not apply (reorder_columns_on_read.go).
	logIgnoredReorderColumnsOnRead(reorderColumnsOnRead, "ReadParquetFileV2",
		"a parquet file's columns are read by name, in the channel's order")

	// Setup the parquet reader and get the arrow schema
	pqFileReader, err := file.NewParquetReader(fileReader)
	if err != nil {
		return 0, fmt.Errorf("while opening the parquet file reader for '%s' (LoadFiles): %v", filePath.LocalFileName, err)
	}
	defer pqFileReader.Close()

	if readBatchSize == 0 {
		readBatchSize = 1024
	}
	reader, err := pqarrow.NewFileReader(pqFileReader, pqarrow.ArrowReadProperties{BatchSize: readBatchSize}, memory.NewGoAllocator())
	if err != nil {
		return 0, fmt.Errorf("while opening the pqarrow file reader for '%s' (LoadFiles): %v", filePath.LocalFileName, err)
	}

	schema, err := reader.Schema()
	if err != nil || schema == nil {
		return 0, fmt.Errorf("while getting the arrow schema for '%s' (LoadFiles): %v", filePath.LocalFileName, err)
	}

	// Check if we read only some rows
	var firstRowToRead, nbrRowsToRead int64
	if filePath.InFileKeyInfo.end > 1 {
		nbrRowsToRead = reader.ParquetReader().NumRows() / int64(filePath.InFileKeyInfo.end)
		firstRowToRead = int64(filePath.InFileKeyInfo.start) * nbrRowsToRead
	}
	if filePath.InFileKeyInfo.start == filePath.InFileKeyInfo.end-1 {
		// reading the last shard, make sure to read all the remaining rows
		nbrRowsToRead = reader.ParquetReader().NumRows() - firstRowToRead
	}
	if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
		log.Println("*** The parquet file contains", reader.ParquetReader().NumRows(), "rows, reading from row", firstRowToRead, "reading", nbrRowsToRead, "rows",
			"start", filePath.InFileKeyInfo.start, "end", filePath.InFileKeyInfo.end)
	}

	// The main input's columns of a sharding step were resolved from the node's
	// first file before it was read (resolveParquetMainInput), which handed its
	// schema to StartComputePipes: this read reads them only.
	parquetSchemaInfo := NewParquetSchemaInfo(schema)
	// With no columns declared, a file with other columns than the node's
	// first (main_input_file_columns.go)
	if err = checkParquetFileColumns(filePath.InFileKeyInfo.key, parquetSchemaInfo.Columns(),
		cpCtx.parquetFirstFile); err != nil {
		return 0, err
	}
	// Make the list of column idx to read, and the field info of each column
	// read, in the channel's order: the column at channel position j is the
	// file's field at columnIndices[j], and is converted with that field's info.
	// Until 2026-12-11 it was converted with the file's field at position j, so
	// a file whose columns were in another order than the channel's had a
	// decimal written with another field's scale, and an error name another
	// column.
	//
	// The record reader selects by the file's leaf columns, not by its
	// top-level fields: a struct or a list is one field holding a leaf per
	// primitive inside it. So each column read is given as the leaves of its
	// field, all of them for a nested one, which is then read whole, as a read
	// of the whole file reads it. Until 2026-12-13 the field's position was
	// given as a leaf's, and a nested column before a selected one shifted the
	// read onto another column.
	var columnIndices []int
	fieldsRead := parquetSchemaInfo.Fields
	if nbrColumns > 0 {
		leavesOf := leafColumnsByField(reader.ParquetReader().MetaData().Schema)
		uniqueNames := jschema.NewHeadersUniquefied(fieldNames(schema)).UniqueHeaders
		columnIndices = make([]int, 0, nbrColumns)
		fieldsRead = make([]*FieldInfo, 0, nbrColumns)
		for _, c := range inputColumns {
			if field := parquetFieldOf(schema, uniqueNames, c); field >= 0 {
				columnIndices = append(columnIndices, leavesOf[field]...)
				fieldsRead = append(fieldsRead, parquetSchemaInfo.Fields[field])
			} else {
				si, _ := json.Marshal(parquetSchemaInfo)
				log.Printf("error: column %s is not found in parquet schema of part file (ReadParquetFileV2), schema of part file:\n %s", c, string(si))
				return 0, fmt.Errorf("error: column %s is not found in the parquet schema of '%s' (ReadParquetFileV2)", c,
					filePath.InFileKeyInfo.key)
			}
		}
	}
	// Get a Record Reader
	recordReader, err := reader.GetRecordReader(context.TODO(), columnIndices, nil)
	if err != nil {
		return 0, fmt.Errorf("while creating parquet record reader: %v", err)
	}
	defer recordReader.Release()

	if nbrColumns == 0 {
		// Get the columns from the schema
		for _, fi := range schema.Fields() {
			inputColumns = append(inputColumns, fi.Name)
		}
		nbrColumns = len(inputColumns)
	}

	// Prepare the extended columns from partfile_key_component
	var extColumns []string
	if len(cpCtx.PartFileKeyComponents) > 0 {
		extColumns = make([]string, len(cpCtx.PartFileKeyComponents))
		for i := range cpCtx.PartFileKeyComponents {
			result := cpCtx.PartFileKeyComponents[i].Regex.FindStringSubmatch(filePath.InFileKeyInfo.key)
			if len(result) > 0 {
				extColumns[i] = result[1]
			}
		}
	}

	// Determine if trim the columns
	trimColumns := false
	if cpCtx.CpConfig.CommonRuntimeArgs.CpipesMode == "sharding" {
		trimColumns = inputChannelConfig.TrimColumns
	}

	var inputRowCount int64
	var currentRow int64
	var done bool
	// This file's sample count, carried from batch to batch: the sample restarts
	// at each file, as the csv, fixed-width and xlsx readers' does. Until
	// 2026-11-29 it was the node's, carried from one file to the next.
	var samplingCount int64
	var rowsRead int64
	for !done && recordReader.Next() {
		rowsRead += recordReader.Record().NumRows()
		// read and put the rows into computePipesInputCh
		currentRow, inputRowCount, done, err = cpCtx.processRecord(computePipesInputCh,
			recordReader.Record(), fieldsRead,
			nbrColumns, extColumns, nbrAddedColumns, trimColumns, castToRdfTxtTypeFncs,
			firstRowToRead, nbrRowsToRead, samplingRate, samplingMaxCount, &samplingCount, currentRow, inputRowCount)
		if err != nil {
			return inputRowCount, err
		}
	}
	if done {
		// The shard or the sample is complete, before the end of the file
		return inputRowCount, nil
	}
	return inputRowCount, checkParquetReadWhole(filePath.InFileKeyInfo.key, rowsRead, pqFileReader.NumRows(), recordReader.Err())
}

// checkParquetReadWhole is the error of a parquet file, key, read to its end:
// readErr, the record reader's, or that it gave rowsRead rows where the file's
// footer counts footerRows.
//
// The count is needed because the reader does not report every damaged file. A
// page header it cannot read ends the column's row group there, and the reader
// goes on with the next one and ends in io.EOF, as it ends a file read whole:
// until 2026-12-23 the rows were lost and the run completed.
func checkParquetReadWhole(key string, rowsRead, footerRows int64, readErr error) error {
	if readErr != nil && readErr != io.EOF {
		return fmt.Errorf("while reading the parquet file '%s': %v", key, readErr)
	}
	if rowsRead != footerRows {
		return fmt.Errorf("error: the parquet file '%s' is damaged: %d rows could be read and its footer counts %d",
			key, rowsRead, footerRows)
	}
	return nil
}

// parquetInputColumns returns the main input's columns when they are taken from
// its first parquet file, whose columns are fileColumns: the file's columns, then
// the partfile_key_component columns, then the columns added to input_row, which
// is the order ReadParquetFileV2 gives each record its values in.
func parquetInputColumns(fileColumns []string, cpCtx *ComputePipesContext) []string {
	columns := make([]string, 0, len(fileColumns)+len(cpCtx.PartFileKeyComponents)+len(cpCtx.AddionalInputHeaders))
	columns = append(columns, fileColumns...)
	for i := range cpCtx.PartFileKeyComponents {
		columns = append(columns, cpCtx.PartFileKeyComponents[i].ColumnName)
	}
	return append(columns, cpCtx.AddionalInputHeaders...)
}

// fieldNames returns the names of the schema's top-level fields, in order.
func fieldNames(sc *arrow.Schema) []string {
	names := make([]string, sc.NumFields())
	for i, f := range sc.Fields() {
		names[i] = f.Name
	}
	return names
}

// parquetFieldOf returns the position of the file's top-level field that the
// main input's column name reads, or -1 when none: the field of that name, the
// first when the file repeats it (arrow's FieldIndices); otherwise the field
// given that name when the file's names are made unique as the main input's
// columns are (uniqueNames, schema.NewHeadersUniquefied: the second field named
// a is a_2). The run's columns are made unique, from the declared columns or the
// first file's schema, so a file repeating a field name is read under the same
// names as the first file. Until 2026-12-13 only the field's own name was
// looked up, and every file after the first failed on a_2.
func parquetFieldOf(sc *arrow.Schema, uniqueNames []string, name string) int {
	if idx := sc.FieldIndices(name); len(idx) > 0 {
		return idx[0]
	}
	for i, u := range uniqueNames {
		if u == name {
			return i
		}
	}
	return -1
}

// refuseColumnReadTwice refuses the columns of a parquet read of the file key
// when they name one column twice, naming it and both its positions.
func refuseColumnReadTwice(columns []string, key string) error {
	seen := make(map[string]int, len(columns))
	for i, c := range columns {
		if j, ok := seen[c]; ok {
			return fmt.Errorf("error: the columns read from the parquet file '%s' name column '%s' twice, at "+
				"positions %d and %d: a parquet file's columns are read by name, each once, so every column after "+
				"the second would be read one place left; remove the duplicate from the channel's columns", key, c, j, i)
		}
		seen[c] = i
	}
	return nil
}

// leafColumnsByField returns the parquet leaf column indices of each of the
// file's top-level fields, by field index: a primitive field's own, a struct's,
// a list's or a map's members'. It is the mapping the record reader applies to
// the leaves it is given (pqarrow's SchemaManifest.GetFieldIndices).
func leafColumnsByField(sc *pqschema.Schema) map[int][]int {
	leaves := make(map[int][]int)
	for col := range sc.NumColumns() {
		if field := sc.Root().FieldIndexByField(sc.ColumnRoot(col)); field >= 0 {
			leaves[field] = append(leaves[field], col)
		}
	}
	return leaves
}

func (cpCtx *ComputePipesContext) processRecord(computePipesInputCh chan<- []any, arrowRecord arrow.Record,
	fieldsRead []*FieldInfo, nbrColumns int, extColumns []string, nbrAddedColumns int,
	trimColumns bool, castToRdfTxtTypeFncs []*CastToRdfTxtFnc,
	firstRowToRead, nbrRowsToRead, samplingRate, samplingMaxCount int64, samplingCount *int64,
	currentRow, inputRowCount int64) (int64, int64, bool, error) {
	defer arrowRecord.Release()
	var castFnc *CastToRdfTxtFnc
	var errCol error
	if nbrRowsToRead > 0 && firstRowToRead > currentRow+arrowRecord.NumRows() {
		// skip this record
		// log.Println("*** SKIP Record of",arrowRecord.NumRows(),"rows")
		currentRow += arrowRecord.NumRows()
		return currentRow, inputRowCount, false, nil
	}
	// log.Println("*** The Arrow Record contains", arrowRecord.NumRows(), "rows")
	nbrPartFileKeyColumns := len(extColumns)
	for irow := range int(arrowRecord.NumRows()) {
		if nbrRowsToRead > 0 {
			switch {
			case firstRowToRead > currentRow:
				currentRow++
				continue
			case currentRow > firstRowToRead+nbrRowsToRead-1:
				// we're done
				return currentRow, inputRowCount, true, nil
			}
		}
		currentRow++
		// Build a record and send it to computePipesInputCh. The sample keeps the
		// read's first row and then every samplingRate-th, as the csv, fixed-width
		// and xlsx readers do; until 2026-11-29 it skipped the first row and kept
		// rows samplingRate-1, 2*samplingRate-1 and so on.
		if samplingRate > 0 && inputRowCount > 0 {
			*samplingCount += 1
			if *samplingCount < samplingRate {
				continue
			}
		}
		if samplingMaxCount > 0 && inputRowCount >= samplingMaxCount {
			// The sample is complete: the read is done, as the csv reader's is.
			// Until 2026-11-29 this reported it not done, and every later batch
			// of the file was read for its rows to be dropped here.
			return currentRow, inputRowCount, true, nil
		}
		*samplingCount = 0
		record := make([]any, nbrColumns+nbrPartFileKeyColumns, nbrColumns+nbrPartFileKeyColumns+nbrAddedColumns)
		for jcol, col := range arrowRecord.Columns() {
			if col.IsValid(irow) {
				if castToRdfTxtTypeFncs != nil {
					castFnc = castToRdfTxtTypeFncs[jcol]
				}
				record[jcol], errCol = ConvertWithSchemaV1(irow, col, trimColumns, fieldsRead[jcol], castFnc)
				if errCol != nil {
					return currentRow, inputRowCount, false, fmt.Errorf(
						"while reading input records (ReadParquetFile) for column %d (%s) with value %v: %v",
						jcol, fieldsRead[jcol].Name, col.ValueStr(irow), errCol)
				}
			}
		}
		// Add the columns from the partfile_key_component
		if len(extColumns) > 0 {
			// log.Println("**!@@",cpCtx.SessionId,"partfile_key_component GOT[0]",cpCtx.PartFileKeyComponents[0].ColumnName,"offset",offset,"InputColumn",cpCtx.InputColumns[offset])
			for i := range extColumns {
				record[nbrColumns+i] = extColumns[i]
			}
		}
		// Add placeholders for the additional input headers/columns
		for range nbrAddedColumns {
			record = append(record, nil)
		}

		// Kill Switch - prevent lambda timeout
		if cpCtx.killSwitch.reached(time.Now()) {
			return currentRow, inputRowCount, false, ErrKillSwitch
		}

		// Send out the record
		// log.Println(cpCtx.SessionId,"node",cpCtx.NodeId, "push record to computePipesInputCh with",len(record),"columns")
		// log.Println("*** INPUT RECORD:",record)
		select {
		case computePipesInputCh <- record:
		case <-cpCtx.Done:
			log.Println(cpCtx.SessionId, "node", cpCtx.NodeId, "loading input row from file interrupted")
			return currentRow, inputRowCount, true, nil
		}
		inputRowCount += 1
	}
	return currentRow, inputRowCount, false, nil
}
