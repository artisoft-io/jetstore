package compute_pipes

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ReadFixedWidthFile reads a fixed-width file into computePipesInputCh and
// returns the records it sent and its bad records.
//
// A line whose record type has no columns in the encoding is not loaded. It is
// counted as a bad record, and the read logs how many lines of each such record
// type it did not load; see readFixedWidthFile.
func (cpCtx *ComputePipesContext) ReadFixedWidthFile(
	filePath *FileName, fileReader ReaderAtSeeker,
	fwEncodingInfo *FixedWidthEncodingInfo, castToRdfTxtTypeFncs []*CastToRdfTxtFnc,
	reorderColumnsOnRead []int,
	computePipesInputCh chan<- []any, badRowChannel *BadRowsChannel) (int64, int64, error) {
	return cpCtx.readFixedWidthFile(filePath, fileReader, fwEncodingInfo, castToRdfTxtTypeFncs,
		reorderColumnsOnRead, computePipesInputCh, badRowChannel, nil)
}

// readFixedWidthFile is ReadFixedWidthFile, adding to unknownRecordTypes, when
// it is not nil, the lines of each record type it did not load.
//
// A line whose record type has no columns (a type the encoding does not name, or
// a line too short to hold the record-type field, counted under "") was skipped,
// and only a debug-mode run said so: a sender adding a record type lost its lines
// with no count anywhere. Since 2026-12-04 each such line is a bad record, so the
// node's bad records count shows it, and the read logs the count of each record
// type, whatever the mode. It is not an error, and it is not written to the bad
// rows channel: a layout may leave a record type out on purpose (a header or
// trailer record), and that file must still load. loadMainInput reports these
// lines apart (LoadFromS3FilesResult.UnknownRecordTypeCount), so that a node that
// read nothing else is not failed for having no valid rows.
func (cpCtx *ComputePipesContext) readFixedWidthFile(
	filePath *FileName, fileReader ReaderAtSeeker,
	fwEncodingInfo *FixedWidthEncodingInfo, castToRdfTxtTypeFncs []*CastToRdfTxtFnc,
	reorderColumnsOnRead []int,
	computePipesInputCh chan<- []any, badRowChannel *BadRowsChannel,
	unknownRecordTypes map[string]int64) (int64, int64, error) {

	var fwScanner *bufio.Scanner
	var err error
	// The lines of each record type with no columns this read did not load.
	skipped := make(map[string]int64)
	defer func() {
		if len(skipped) == 0 {
			return
		}
		types := make([]string, 0, len(skipped))
		for recordType := range skipped {
			types = append(types, recordType)
		}
		slices.Sort(types)
		var b strings.Builder
		var total int64
		for i, recordType := range types {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "'%s': %d", recordType, skipped[recordType])
			total += skipped[recordType]
			if unknownRecordTypes != nil {
				unknownRecordTypes[recordType] += skipped[recordType]
			}
		}
		log.Printf("%s node %d WARNING fixed_width file %s: %d line(s) not loaded, of a record type with no columns "+
			"(counted as bad records), by record type: %s", cpCtx.SessionId, cpCtx.NodeId, filePath.InFileKeyInfo.key,
			total, b.String())
	}()
	// The main input's file is read with the main input channel's settings, a
	// merge channel's with its own (FileName.ReadChannel), as the csv reader
	// reads them. Until 2026-11-29 every file was read with the main input
	// channel's.
	inputChannelConfig := &cpCtx.CpConfig.PipesConfig[0].InputChannel
	mainInput := filePath.ReadChannel == nil
	if !mainInput {
		inputChannelConfig = filePath.ReadChannel
	}
	samplingRate, samplingCount := inputChannelConfig.SamplingRate, 0 // this read's own count
	samplingMaxCount := filePath.samplingMaxCountOf(inputChannelConfig.SamplingMaxCount)
	encoding := inputChannelConfig.Encoding
	nbrColumns := len(cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput.InputColumns)
	shardOffset := cpCtx.CpConfig.ClusterConfig.ShardOffset
	var inputColumns []string
	var extColumns []string
	var enforceRowMinLength, enforceRowMaxLength bool
	// sourcePositionIdx is the index of SourcePositionColumn among the columns
	// added to the main input's records, or -1, as the csv reader has it.
	sourcePositionIdx := -1
	switch cpCtx.CpConfig.CommonRuntimeArgs.CpipesMode {
	case "sharding":
		if !mainInput {
			// The row length checks and the added columns are the main input's
			break
		}
		// SourcesConfig.MainInput.InputColumns include the partfile_key_component and the add'l ones from input channel
		inputColumns =
			cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput.InputColumns[:nbrColumns-len(cpCtx.PartFileKeyComponents)-
				len(cpCtx.AddionalInputHeaders)]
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
		// Check if we enforce the row length
		enforceRowMinLength = inputChannelConfig.EnforceRowMinLength
		enforceRowMaxLength = inputChannelConfig.EnforceRowMaxLength
		sourcePositionIdx = slices.Index(cpCtx.AddionalInputHeaders, SourcePositionColumn)
		if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
			if enforceRowMinLength {
				log.Println("Enforcing row min length for fixed_width file")
			}
			if enforceRowMaxLength {
				log.Println("Enforcing row max length for fixed_width file")
			}
		}
	case "reducing":
		inputColumns = cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput.InputColumns
	default:
		return 0, 0, fmt.Errorf("error: unknown cpipes mode in ReadFixedWidthFile: %s", cpCtx.CpConfig.CommonRuntimeArgs.CpipesMode)
	}

	if fwEncodingInfo == nil {
		return 0, 0, fmt.Errorf("error: loading fixed_width file, no encodeding info available")
	}
	// The record's columns are the encoding's, which are the channel's, in its
	// order: a reorder does not apply (reorder_columns_on_read.go).
	logIgnoredReorderColumnsOnRead(reorderColumnsOnRead, "ReadFixedWidthFile",
		"a fixed_width file's columns are its encoding's, in the channel's order")
	if !mainInput {
		// Another channel's file: its rows hold the columns of its encoding only
		nbrColumns = fixedWidthRecordLength(fwEncodingInfo)
	}
	// Setup a fixed-width reader, of the compressions the csv reader reads. Until
	// 2026-11-29 the compression was ignored and a snappy file was read raw;
	// gzip and zip are read since 2026-12-03.
	var utfReader io.Reader = fileReader
	compression := inputChannelConfig.Compression
	if !isInputCompression(compression) {
		return 0, 0, fmt.Errorf("error: unknown compression in ReadFixedWidthFile: %s (expecting one of %s)",
			compression, strings.Join(inputCompressions, ", "))
	}
	if isCompressed(compression) {
		// A compressed file is read whole, as the csv reader reads one
		// (splitsFilesOf does not cut it into byte ranges).
		if err := refuseByteRangeOfCompressedFile(filePath, compression, "ReadFixedWidthFile"); err != nil {
			return 0, 0, err
		}
		decompressed, closeDecompressor, err := newDecompressingReader(fileReader, compression, filePath.InFileKeyInfo.key)
		if err != nil {
			return 0, 0, err
		}
		defer closeDecompressor()
		utfReader = decompressed
	}

	// The source position of the first byte read: the range's start (0 for a
	// compressed file, read whole, whose positions are in its decompressed
	// content), then where the read is positioned in the range.
	base := int64(filePath.InFileKeyInfo.start)
	// CHECK FOR OFFSET POSITIONING (an uncompressed file only: a compressed one is read whole)
	// log.Println("*** InFileKeyInfo",filePath.InFileKeyInfo,"shard offset",shardOffset)
	if filePath.InFileKeyInfo.start > 0 && shardOffset > 0 {
		beOffset := 0
		if strings.Contains(encoding, "BE") {
			beOffset = -1
		}
		buf := make([]byte, shardOffset)
		n, err := utfReader.Read(buf)
		if n == 0 || err != nil {
			return 0, 0, fmt.Errorf("error while reading shard offset bytes in ReadFixedWidthFile: %v", err)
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
			return 0, 0, fmt.Errorf("error: could not find end of previous record in ReadFixedWidthFile: key %s", filePath.InFileKeyInfo.key)
		}
		// seek to first character after the last '\n'
		// log.Printf("*** OFFSET POSITIONING SEEKING to pos %d\n", l+beOffset+1)
		_, err = fileReader.Seek(int64(l+beOffset+1), 0)
		if err != nil {
			return 0, 0, fmt.Errorf("error while seeking to start of shard in ReadFixedWidthFile: %v", err)
		}
		base += int64(l + beOffset + 1)
	}
	// With the records' source positions, each line's start is kept as it is
	// scanned (lineStarts) and mapped to the file's bytes (positions).
	var positions *sourcePositions
	var lineStarts *lineStartSplitter
	if sourcePositionIdx >= 0 {
		utfReader, positions, err = newSourcePositionReader(utfReader, encoding, '\n', base)
		if err != nil {
			return 0, 0, err
		}
	} else {
		utfReader, err = WrapReaderWithDecoder(utfReader, encoding)
		if err != nil {
			return 0, 0, fmt.Errorf("while4 WrapReaderWithDecoder for encoding '%s': %v", encoding, err)
		}
	}
	fwScanner = bufio.NewScanner(utfReader)
	if positions != nil {
		lineStarts = &lineStartSplitter{}
		fwScanner.Split(lineStarts.split)
	}
	// positionOf is the source position of the line scanned last
	positionOf := func() (int64, error) {
		if positions == nil {
			return 0, nil
		}
		return positions.of(lineStarts.start)
	}

	var inputRowCount, badRowCount int64
	var record []any
	// line is the line sampled and parsed. Reading a range, pending is the line
	// read last, held until the next read shows it is not the range's partial
	// last record.
	var line, pending string
	var position, pendingPosition int64
	var recordTypeOffset int
	// CHECK FOR OFFSET POSITIONING -- check if we drop the last record
	dropLastRow := false
	if filePath.InFileKeyInfo.endsBeforeFileEnd() {
		dropLastRow = true
		// Read first record
		ok := fwScanner.Scan()
		if !ok {
			err = fwScanner.Err()
			if err == nil {
				err = io.EOF
			}
			switch {
			case err == io.EOF: // empty file
				return 0, 0, nil
			case err != nil:
				return 0, 0, fmt.Errorf("error while reading first input record (ReadFixedWidthFile): %v", err)
			}
		}
		pending = fwScanner.Text()
		if pendingPosition, err = positionOf(); err != nil {
			return 0, 0, err
		}
	}
loop_record:
	for {
		// read and put the rows into computePipesInputCh
		ok := fwScanner.Scan()
		if ok {
			// Reading a range, the line sampled is the pending one, and the line
			// just read is pending whether that one is kept or not: the range keeps
			// the sample a whole read of its lines keeps. Until 2026-11-29 a line
			// the sample skipped left the pending line in place, and a range kept
			// lines 0, 1, 4, 7 at sampling_rate 3 where a whole read keeps 0, 3, 6, 9.
			if dropLastRow {
				line, pending = pending, fwScanner.Text()
				position = pendingPosition
				if pendingPosition, err = positionOf(); err != nil {
					return inputRowCount, badRowCount, err
				}
			} else {
				line = fwScanner.Text()
				if position, err = positionOf(); err != nil {
					return inputRowCount, badRowCount, err
				}
			}
			samplingCount += 1
			if inputRowCount > 0 && samplingRate > 0 && samplingCount < samplingRate {
				continue
			}
			if samplingMaxCount > 0 && inputRowCount >= samplingMaxCount {
				// The sample is complete, as the csv reader's is. Until 2026-11-29
				// the rest of the file was read for its lines to be dropped here.
				return inputRowCount, badRowCount, nil
			}
			samplingCount = 0
			record = make([]any, nbrColumns)
			// log.Println("***CURRENT LINE:", line[:int(math.Min(40, float64(len(line))))],"size:",len(line))
			ll := len(line)
			// split the line into the record according to the record type
			var recordType string
			if fwEncodingInfo.RecordTypeColumn != nil {
				s := fwEncodingInfo.RecordTypeColumn.Start
				e := fwEncodingInfo.RecordTypeColumn.End
				if s < ll && e <= ll {
					recordType = strings.TrimSpace(line[s:e])
				}
			}
			columnsInfo, ok := fwEncodingInfo.ColumnsMap[recordType]
			if !ok || columnsInfo == nil {
				// Not loaded, and counted: see readFixedWidthFile.
				if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
					log.Printf("%s node %d No record info for record type '%s' in read fixed_width record, skipping record.",
						cpCtx.SessionId, cpCtx.NodeId, recordType)
				}
				skipped[recordType]++
				badRowCount++
				continue loop_record
			} else {
				recordTypeOffset, ok = fwEncodingInfo.ColumnsOffsetMap[recordType]
				if !ok {
					return 0, 0, fmt.Errorf("error: bad fixed-width record: unknown record type '%s'", recordType)
				}
				var errCol error
				var maxEnd int
				for i := range *columnsInfo {
					columnInfo := (*columnsInfo)[i]
					if columnInfo.End > maxEnd {
						maxEnd = columnInfo.End
					}
					switch {
					case columnInfo.Start < ll && (columnInfo.End <= ll || !enforceRowMinLength):
						// A field the line's end cuts short is read up to the end
						// of the line, as a sender that trims trailing spaces
						// writes a value shorter than its field: until 2026-12-10
						// it read as null. Under enforce_row_min_length the line
						// is a bad row, as it was.
						// The value is cast by its own channel column, at the record
						// type's offset: until 2026-12-11 it was cast by the column at
						// i, the first record type's, so every later record type was
						// cast by the first one's columns.
						s := strings.TrimSpace(line[columnInfo.Start:min(columnInfo.End, ll)])
						pos := recordTypeOffset + i
						switch {
						case len(s) == 0:
							record[pos] = nil
						case pos < len(castToRdfTxtTypeFncs) && castToRdfTxtTypeFncs[pos] != nil:
							record[pos], errCol = castToRdfTxtTypeFncs[pos].Cast(s)
							if errCol != nil {
								err = errCol
							}
						default:
							record[pos] = s
						}
					case enforceRowMinLength:
						// Input line is too short - got a bad row
						// log.Printf("***TOO SHORT %d/%d **%s\n", len(line), maxEnd, line[:int(math.Min(40, float64(len(line))))])
						if badRowChannel != nil {
							select {
							case badRowChannel.OutputCh <- []byte(line + "\n"):
							case <-cpCtx.Done:
								log.Println("Sending bad input row interrupted (ReadFixedWidthFile-1)")
								return inputRowCount, badRowCount, nil
							}
							badRowCount += 1
							continue loop_record
						} else {
							return inputRowCount, badRowCount + 1,
								fmt.Errorf("while reading input records (ReadFixedWidthFile): Line too short")
						}
					}
					// if cpCtx.CpConfig.ClusterConfig.IsDebugMode {
					// 	log.Printf("*** record[%d] = %s, idx %d:%d, record type: %s, offset: %d\n",
					// 		recordTypeOffset+i, record[recordTypeOffset+i], columnInfo.Start, columnInfo.End, recordType, recordTypeOffset)
					// }
				}
				if maxEnd < ll && enforceRowMaxLength {
					// Input line is too long, did not used all the input characters
					// Got a bad row
					// log.Printf("***TOO LONG %d/%d **%s\n", len(line), maxEnd, line[:int(math.Min(40, float64(len(line))))])
					if badRowChannel != nil {
						select {
						case badRowChannel.OutputCh <- []byte(line + "\n"):
						case <-cpCtx.Done:
							log.Println("Sending bad input row interrupted (ReadFixedWidthFile-2)")
							return inputRowCount, badRowCount, nil
						}
						badRowCount += 1
						continue loop_record
					} else {
						return inputRowCount, badRowCount + 1,
							fmt.Errorf("while reading input records (ReadFixedWidthFile): Line too long")
					}
				}
			}
		} else {
			// The read's end. Reading a range, the pending line is the range's
			// last, read whole by the next range: dropped.
			err = fwScanner.Err()
			switch {
			case err == nil:
				return inputRowCount, badRowCount, nil
			case strings.Contains(err.Error(), "token too long"):
				return 0, 0, fmt.Errorf(
					"error while reading input fixed_width records: %v, is this Base64 encoded data? Individual lines exceed 64KB without any line breaks, this is not a proper fixed-width file",
					err)
			}
			return 0, 0, fmt.Errorf("error while reading input fixed_width records: %v", err)
		}
		if err != nil {
			// A value that does not cast to its column's type
			return 0, 0, fmt.Errorf("error while reading input fixed_width records: %v", err)
		}

		// Add the columns from the partfile_key_component, to this record before
		// it is sent. Until 2026-11-29 they were added after the read's last
		// record was sent, into that record, or into none, a panic, when the read
		// sent no record.
		if len(extColumns) > 0 {
			offset := len(inputColumns)
			for i := range extColumns {
				record[offset+i] = extColumns[i]
			}
		}
		// And the record's source position, among the columns added after them
		if sourcePositionIdx >= 0 {
			record[nbrColumns-len(cpCtx.AddionalInputHeaders)+sourcePositionIdx] = strconv.FormatInt(position, 10)
		}

		// Kill Switch - prevent lambda timeout
		if cpCtx.killSwitch.reached(time.Now()) {
			return inputRowCount, badRowCount, ErrKillSwitch
		}

		select {
		case computePipesInputCh <- record:
		case <-cpCtx.Done:
			log.Println("loading input fixed_width row from file interrupted")
			return inputRowCount, badRowCount, nil
		}
		inputRowCount += 1
	}
}

// fixedWidthRecordLength is the length of a record read with the encoding: the
// columns of every record type, each type's at its own offset in the record.
func fixedWidthRecordLength(info *FixedWidthEncodingInfo) int {
	n := 0
	for recordType, columns := range info.ColumnsMap {
		if columns != nil {
			n = max(n, info.ColumnsOffsetMap[recordType]+len(*columns))
		}
	}
	return n
}
