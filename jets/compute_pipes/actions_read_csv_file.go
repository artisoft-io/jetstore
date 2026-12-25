package compute_pipes

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/csv"
)

func (cpCtx *ComputePipesContext) ReadCsvFile(
	filePath *FileName, fileReader ReaderAtSeeker, castToRdfTxtTypeFncs []*CastToRdfTxtFnc,
	reorderColumnsOnRead []int,
	computePipesInputCh chan<- []any, badRowChannel *BadRowsChannel) (int64, int64, error) {

	var csvReader *csv.Reader
	var err error
	// The main input's file is read with the main input channel's settings, a
	// merge channel's with its own (FileName.ReadChannel). Until 2026-11-28 every
	// file was read with the main input channel's.
	inputChannelConfig := &cpCtx.CpConfig.PipesConfig[0].InputChannel
	mainInput := filePath.ReadChannel == nil
	if !mainInput {
		inputChannelConfig = filePath.ReadChannel
	}
	samplingRate, samplingCount := inputChannelConfig.SamplingRate, 0 // this read's own count
	samplingMaxCount := filePath.samplingMaxCountOf(inputChannelConfig.SamplingMaxCount)
	inputFormat := inputChannelConfig.Format
	shardOffset := cpCtx.CpConfig.ClusterConfig.ShardOffset
	multiColumns := inputChannelConfig.MultiColumnsInput

	var extColumns []string
	var enforceRowMinLength, enforceRowMaxLength bool
	var expectedNbrColumnsInFile int
	var dropExcedentHeaders bool
	// A stage file checked against its channel's columns (stage_columns_check.go)
	// is read as a record of exactly those columns, whatever its header carries:
	// the file's missing trailing columns are null and its extra trailing ones are
	// dropped. A stage file read through file_key is read by a reducing step,
	// where no partfile key component nor added input column is appended, so the
	// record is the channel's record. Until 2026-12-11 the record had the file's
	// length: a file missing trailing columns gave records too short for the
	// channel (a column read past the record failed, or a strict filter dropped
	// the row), and one with extra columns gave records too long, which a strict
	// filter dropped too.
	stageNbrColumns := len(filePath.StageColumns)
	// Get the encoding and csv delimiter (from the schema provider), if delimiter is not specified assume it's ',' for reducing
	encoding := inputChannelConfig.Encoding
	noQuote := inputChannelConfig.NoQuotes
	delimiter := inputChannelConfig.Delimiter
	var eolByte byte
	compression := inputChannelConfig.Compression
	// sourcePositionIdx is the index of SourcePositionColumn among the columns
	// added to the main input's records, or -1: the sharding step gives each
	// record of the main input its source position when input_row names it.
	sourcePositionIdx := -1
	var positions *sourcePositions
	log.Printf("ReadCsvFile: got delimiter '%v' or '%s', encoding '%s', noQuote '%v', multiColumns? %v\n", delimiter, string(delimiter), encoding, noQuote, multiColumns)

	switch cpCtx.CpConfig.CommonRuntimeArgs.CpipesMode {
	case "sharding":
		eolByte = inputChannelConfig.EolByte
		if !mainInput {
			// The row length checks and the added columns are the main input's
			break
		}
		// Prepare the extended columns from partfile_key_component
		if len(cpCtx.PartFileKeyComponents) > 0 {
			extColumns = make([]string, len(cpCtx.PartFileKeyComponents))
			for i := range cpCtx.PartFileKeyComponents {
				result := cpCtx.PartFileKeyComponents[i].Regex.FindStringSubmatch(filePath.InFileKeyInfo.key)
				if len(result) > 1 {
					extColumns[i] = result[1]
				}
			}
		}
		// Check if we enforce the row length - done only at sharding step
		enforceRowMinLength = inputChannelConfig.EnforceRowMinLength
		enforceRowMaxLength = inputChannelConfig.EnforceRowMaxLength
		// Determine the expected row length comming from file (i.e. excluding part file key component and added
		// columns on input_row channel)
		expectedNbrColumnsInFile = len(cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput.InputColumns) -
			len(cpCtx.AddionalInputHeaders) - len(cpCtx.PartFileKeyComponents)
		dropExcedentHeaders = inputChannelConfig.DropExcedentHeaders
		sourcePositionIdx = slices.Index(cpCtx.AddionalInputHeaders, SourcePositionColumn)
	case "reducing":
		// Bad Rows are identified during the sharding phase only
		badRowChannel = nil
	}
	// The reorder gives a position in the file to each of the channel's file
	// columns (reorder_columns_on_read.go): the main input's columns less the
	// partfile key components and the added input columns, or a stage file's
	// channel columns. A reorder of another length is refused.
	if len(reorderColumnsOnRead) > 0 {
		nbrFileColumns := expectedNbrColumnsInFile
		if stageNbrColumns > 0 {
			nbrFileColumns = stageNbrColumns
		}
		if err = checkReorderColumnsOnRead(reorderColumnsOnRead, nbrFileColumns, "ReadCsvFile"); err != nil {
			return 0, 0, err
		}
	}
	// enforce_row_min_length and enforce_row_max_length compare the row as the
	// file gives it, before a reorder, so with one a row must reach the highest
	// position it reads; and with drop_excedent_headers a row longer than the
	// channel's file columns is what the setting accepts, so it is not refused
	// as too long. Until 2026-12-14 both compared the row with the channel's file
	// columns, so a file with more columns than the layout, which a registration
	// reads with a reorder and drop_excedent_headers, had every row refused.
	minRowLength, maxRowLength := expectedNbrColumnsInFile, expectedNbrColumnsInFile
	if len(reorderColumnsOnRead) > 0 && stageNbrColumns == 0 {
		minRowLength = slices.Max(reorderColumnsOnRead) + 1
	}
	if dropExcedentHeaders {
		enforceRowMaxLength = false
	}
	// log.Printf("*** ReadCsvFile: read file from %d to %d of file size %d\n", filePath.InFileKeyInfo.start, filePath.InFileKeyInfo.end, filePath.InFileKeyInfo.size)

	// decode wraps the bytes read from source position base with the encoding's
	// decoder, keeping where each record is in them when the records are given
	// their source position.
	decode := func(r io.Reader, base int64) (io.Reader, error) {
		if sourcePositionIdx < 0 {
			return WrapReaderWithDecoder(r, encoding)
		}
		eol := byte('\n')
		if eolByte > 0 {
			eol = eolByte
		}
		utfReader, p, err := newSourcePositionReader(r, encoding, eol, base)
		positions = p
		return utfReader, err
	}

	switch compression {

	case "none", "":
		// The source position of the first byte read: the range's start, then
		// where the read is positioned in the range.
		base := int64(filePath.InFileKeyInfo.start)
		// CHECK FOR OFFSET POSITIONING
		if filePath.InFileKeyInfo.start > 0 && shardOffset > 0 {
			beOffset := 0
			if strings.Contains(encoding, "BE") {
				beOffset = -1
			}
			buf := make([]byte, shardOffset)
			n, err := fileReader.Read(buf)
			if n == 0 || err != nil {
				return 0, 0, fmt.Errorf("error while reading shard offset bytes in ReadCsvFile, got %d bytes, expecting %d: %v",
					n, shardOffset, err)
			}
			if buf[n-1] == '\n' {
				// log.Printf("*** removed the last \\n!!")
				buf = buf[:n-1]
			} else {
				buf = buf[:n]
			}
			// log.Printf("*** OFFSET POSITIONING buf resized to %d\n", len(buf))
			// Get to the last \n
			l := LastIndexByte(buf, '\n')
			if l < 0 {
				return 0, 0, fmt.Errorf("error: could not find end of previous record in ReadCsvFile: key %s", filePath.InFileKeyInfo.key)
			}
			// seek to first character after the last '\n'
			// log.Printf("*** OFFSET POSITIONING SEEKING to pos %d\n", l+beOffset)
			_, err = fileReader.Seek(int64(l+beOffset), 0)
			if err != nil {
				return 0, 0, fmt.Errorf("error while seeking to start of shard in ReadCsvFile: %v", err)
			}
			base += int64(l + beOffset)
		}

		utfReader, err := decode(fileReader, base)
		if err != nil {
			return 0, 0, fmt.Errorf("while2 WrapReaderWithDecoder for encoding '%s': %v", encoding, err)
		}
		csvReader = csv.NewReader(utfReader)

	default:
		// A compressed file (snappy, gzip, zip) is read whole: the sharding start
		// does not cut one into byte ranges (splitsFilesOf), and a range of a
		// compressed stream is not a stream, so a range is refused rather than
		// read as a fragment.
		if !isInputCompression(compression) {
			return 0, 0, fmt.Errorf("error: unknown compression in ReadCsvFile: %s (expecting one of %s)",
				compression, strings.Join(inputCompressions, ", "))
		}
		if err := refuseByteRangeOfCompressedFile(filePath, compression, "ReadCsvFile"); err != nil {
			return 0, 0, err
		}
		decompressed, closeDecompressor, err := newDecompressingReader(fileReader, compression, filePath.InFileKeyInfo.key)
		if err != nil {
			return 0, 0, err
		}
		defer closeDecompressor()
		// A compressed file is read whole: a position is in its decompressed content
		utfReader, err := decode(decompressed, 0)
		if err != nil {
			return 0, 0, fmt.Errorf("while3 WrapReaderWithDecoder for encoding '%s': %v", encoding, err)
		}
		csvReader = csv.NewReader(utfReader)
	}
	csvReader.Comma = delimiter
	csvReader.NoQuotes = noQuote
	if eolByte > 0 {
		csvReader.EolByte = eolByte
	}
	// Defaults for LazyQuotes and VariableFieldsPerRecord is false, from inputChannelConfig
	csvReader.LazyQuotes = inputChannelConfig.UseLazyQuotes
	csvReader.LazyQuotesSpecial = inputChannelConfig.UseLazyQuotesSpecial
	if inputChannelConfig.VariableFieldsPerRecord {
		csvReader.FieldsPerRecord = -1
	}
	if badRowChannel != nil {
		// Keeps the raw records, this is used when having a bad row
		csvReader.KeepRawRecord = true
	}
	var headers []string
	if inputFormat == "csv" && filePath.InFileKeyInfo.start == 0 {
		// skip header row (first row)
		headers, err = csvReader.Read()
		// log.Printf("*** ReadCsvFile: skip header row using delimiter %d: %v (%d headers), err?: %v\n", csvReader.Comma, headers, len(headers), err)
		// b, _ := json.Marshal(string(csvReader.LastRawRecord()))
		// log.Printf("*** ReadCsvFile: header from LastRawRecord as json: %v\n", string(b))
		switch {
		case err == io.EOF: // empty file
			return 0, 0, nil
		case err != nil:
			err = fmt.Errorf("while reading input record header line (ReadCsvFile): %v", err)
			b, _ := json.Marshal(string(csvReader.LastRawRecord()))
			log.Printf("%v: raw record as json string:\n%s", err, string(b))
			return 0, 0, err
		}
		if len(filePath.StageColumns) > 0 {
			if err = checkStageFileColumns(filePath.InFileKeyInfo.key, filePath.StageChannel, headers,
				filePath.StageColumns); err != nil {
				return 0, 0, err
			}
		}
		// Another file of the main input than the run's first, whose header gave
		// the run its columns (main_input_file_columns.go)
		if err = cpCtx.checkFileHeader(filePath, mainInput, headers); err != nil {
			return 0, 0, err
		}
	}

	var inputRowCount, badRowCount, singleColumnCount int64
	var value any
	var record []any
	var reordered []string // the fields in the channel's order, with a reorder

	// Determine if trim the columns
	trimColumns := false
	if cpCtx.CpConfig.CommonRuntimeArgs.CpipesMode == "sharding" {
		trimColumns = inputChannelConfig.TrimColumns
	}
	// isBadRow is a read error that makes the record a bad row, not the read's end
	isBadRow := func(err error) bool {
		return errors.Is(err, csv.ErrFieldCount) || errors.Is(err, csv.ErrQuote) || errors.Is(err, csv.ErrBareQuote)
	}

	// CHECK FOR OFFSET POSITIONING -- check if we drop the last record.
	// Reading a byte range of the file, the record read last is held pending
	// until the next read shows it is not the range's last record (the partial
	// record the next range reads whole). It is then read as a whole read reads
	// it: checked, sampled and sent, or reported as a bad row. Until 2026-11-29
	// the length checks were made on the record just read, and a short or long
	// record was reported from a stale raw record, the pending record before it
	// was lost, and the short or long record was sent as data.
	dropLastRow := false
	var pendingRow []string
	var pendingRaw, spareRaw []byte // the pending record's raw bytes, with a bad-rows channel
	var pendingErr error
	var pendingPosition int64
	// positionOf is the source position of the record read last
	positionOf := func() (int64, error) {
		if positions == nil {
			return 0, nil
		}
		return positions.of(csvReader.RecordOffset())
	}
	if filePath.InFileKeyInfo.endsBeforeFileEnd() {
		dropLastRow = true
		// Read first record
		pendingRow, pendingErr = csvReader.Read()
		switch {
		case pendingErr == io.EOF: // empty file
			return 0, 0, nil
		case isBadRow(pendingErr) && filePath.InFileKeyInfo.start == 0:
			// The file's first data row is bad: reported as a whole read reports it
		case pendingErr != nil:
			// Past the file's start, a first record that does not read means the
			// range was positioned inside a record: a quoted line break near the
			// cut (quoted_line_break_at_cut.go).
			var hint string
			if isBadRow(pendingErr) {
				hint = cutInsideRecordHint(filePath, inputChannelConfig, shardOffset)
			}
			return 0, 0, fmt.Errorf("error while reading first input record (ReadCsvFile), got %d fields in records with %d headers: %v%s",
				len(pendingRow), len(headers), pendingErr, hint)
		}
		if badRowChannel != nil {
			pendingRaw = slices.Clone(csvReader.LastRawRecord())
		}
		if pendingPosition, err = positionOf(); err != nil {
			return 0, 0, err
		}
	}
	for {
		// The record read now: the one just read, or reading a range, the pending
		// one, the record just read taking its place.
		var fields []string
		var raw []byte
		var rowErr error
		var position int64
		if dropLastRow {
			nextRow, err := csvReader.Read()
			switch {
			case err == io.EOF:
				// The pending record is the range's last: dropped
				err = checkIncorrectDelimiter(singleColumnCount, inputRowCount, delimiter)
				return inputRowCount, badRowCount, err
			case err != nil && !isBadRow(err):
				// Got unexpected error - err out
				return inputRowCount, badRowCount,
					fmt.Errorf("unexpected error while reading input records (ReadCsvFile): %v", err)
			}
			fields, raw, rowErr, position = pendingRow, pendingRaw, pendingErr, pendingPosition
			pendingRow, pendingErr = nextRow, err
			if pendingPosition, err = positionOf(); err != nil {
				return inputRowCount, badRowCount, err
			}
			if badRowChannel != nil {
				// The two raw buffers alternate, the one read now is reused by the next read
				pendingRaw, spareRaw = append(spareRaw[:0], csvReader.LastRawRecord()...), pendingRaw
			}
		} else {
			fields, rowErr = csvReader.Read()
			if rowErr == io.EOF {
				// expected exit route when not droping the last row
				err = checkIncorrectDelimiter(singleColumnCount, inputRowCount, delimiter)
				return inputRowCount, badRowCount, err
			}
			if badRowChannel != nil {
				raw = csvReader.LastRawRecord()
			}
			if position, err = positionOf(); err != nil {
				return inputRowCount, badRowCount, err
			}
		}
		if multiColumns && len(fields) < 2 {
			singleColumnCount++
		}
		switch {
		case isBadRow(rowErr) ||
			(enforceRowMinLength && len(fields) < minRowLength) ||
			(enforceRowMaxLength && len(fields) > maxRowLength):
			// Got a bad row or row is not of expected length and length is enforced
			if badRowChannel != nil {
				select {
				case badRowChannel.OutputCh <- slices.Clone(raw):
				case <-cpCtx.Done:
					log.Println("Sending bad input row interrupted (ReadCsvFile)")
					return inputRowCount, badRowCount, nil
				}
				badRowCount += 1
				continue
			}
			if rowErr == nil {
				if len(fields) < minRowLength {
					rowErr = fmt.Errorf("error: row length is %d, expected is at least %d, length is enforced",
						len(fields), minRowLength)
				} else {
					rowErr = fmt.Errorf("error: row length is %d, expected is at most %d, length is enforced",
						len(fields), maxRowLength)
				}
			}
			var hint string
			if inputRowCount == 0 || errors.Is(rowErr, csv.ErrQuote) || errors.Is(rowErr, csv.ErrBareQuote) {
				hint = cutInsideRecordHint(filePath, inputChannelConfig, shardOffset)
			}
			return inputRowCount, badRowCount + 1,
				fmt.Errorf("while reading input records (ReadCsvFile): %v%s", rowErr, hint)

		case rowErr != nil:
			// Got unexpected error - err out
			return inputRowCount, badRowCount,
				fmt.Errorf("unexpected error while reading input records (ReadCsvFile): %v", rowErr)
		}
		// The record is sampled, and sent if kept. Reading a range, the record just
		// read is pending whether this one is kept or not, so the range keeps the
		// sample a whole read of its rows keeps. Until 2026-11-29 a record the
		// sample skipped left the pending record in place, and a range kept rows
		// 0, 1, 4, 7 at sampling_rate 3 where a whole read keeps 0, 3, 6, 9.
		if inputRowCount > 0 {
			if samplingRate > 0 {
				samplingCount += 1
				if samplingCount < samplingRate {
					continue
				}
			}
			if samplingMaxCount > 0 && inputRowCount >= samplingMaxCount {
				// No need to continue, reach max sampling count
				err = checkIncorrectDelimiter(singleColumnCount, inputRowCount, delimiter)
				return inputRowCount, badRowCount, err
			}
		}
		samplingCount = 0
		var errCol error
		if len(reorderColumnsOnRead) > 0 {
			// The file's fields in the channel's order, before the cut and the
			// casts, which are by channel column (reorder_columns_on_read.go). The
			// raw record of a bad row, above, is the file's.
			reordered = reorderFields(reordered, fields, reorderColumnsOnRead)
			fields = reordered
		}
		// The channel's file columns: the row's fields, cut to the layout's with
		// drop_excedent_headers, padded with null when the row is short.
		rowLen := len(fields)
		nCol := rowLen
		if dropExcedentHeaders || nCol < expectedNbrColumnsInFile {
			nCol = expectedNbrColumnsInFile
		}
		if stageNbrColumns > 0 {
			// The channel's columns, padded with null or cut, as described above
			nCol = stageNbrColumns
		}
		record = make([]any, 0, nCol+len(extColumns)+len(cpCtx.AddionalInputHeaders))
		for i := range nCol {
			value = nil
			if i < rowLen {
				if trimColumns {
					fields[i] = strings.TrimSpace(fields[i])
				}
				if len(fields[i]) > 0 {
					value = fields[i]
					if i < len(castToRdfTxtTypeFncs) && castToRdfTxtTypeFncs[i] != nil {
						value, errCol = castToRdfTxtTypeFncs[i].Cast(fields[i])
						if errCol != nil {
							// Got a bad conversion, make it a bad row? - need to capture the error message...
							// This is not expected since the cast function are based on the expected data type
							return 0, 0, fmt.Errorf("error while applying castToRdfTxtTypeFncs (ReadCsvFile): %v", errCol)
						}
					}
				}
			}
			record = append(record, value)
		}
		// Add the columns from the partfile_key_component
		if len(extColumns) > 0 {
			// log.Println("**!@@",cpCtx.SessionId,"partfile_key_component GOT[0]",cpCtx.PartFileKeyComponents[0].ColumnName,"offset",offset,"InputColumn",cpCtx.InputColumns[offset])
			for i := range extColumns {
				record = append(record, extColumns[i])
			}
		}
		// log.Println("*** Casted to RDF TYPE:", record)
		// Add placeholders for the additional input headers/columns
		if mainInput && len(cpCtx.AddionalInputHeaders) > 0 {
			for range cpCtx.AddionalInputHeaders {
				record = append(record, nil)
			}
			if sourcePositionIdx >= 0 {
				record[len(record)-len(cpCtx.AddionalInputHeaders)+sourcePositionIdx] = strconv.FormatInt(position, 10)
			}
		}

		// Kill Switch - prevent lambda timeout
		if cpCtx.killSwitch.reached(time.Now()) {
			return inputRowCount, badRowCount, ErrKillSwitch
		}

		// // Remove invalid utf-8 sequence from input record
		// for i := range record {
		// 	record[i] = strings.ToValidUTF8(record[i], "")
		// }
		// log.Println(cpCtx.SessionId,"node",cpCtx.NodeId, "push record to computePipesInputCh with",len(record),"columns")
		// log.Println("*Sending Record:",record)
		if cpCtx.MainMergeDone == nil {
			select {
			case computePipesInputCh <- record:

			case <-cpCtx.Done:
				log.Println("loading input row from file interrupted")
				return inputRowCount, badRowCount, nil
			}
		} else {
			select {
			case computePipesInputCh <- record:

			case <-*cpCtx.MainMergeDone:
				log.Println("loading input row from file interrupted by main merge operator")
				return inputRowCount, badRowCount, nil

			case <-cpCtx.Done:
				log.Println("loading input row from file interrupted")
				return inputRowCount, badRowCount, nil
			}
		}
		inputRowCount += 1
	}
}
