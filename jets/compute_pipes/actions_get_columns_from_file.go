package compute_pipes

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/csv"
	"github.com/artisoft-io/jetstore/jets/utils/jcsv"
)

// This file contains functions to fetch a file from s3 and read it's columns header.
// This is all done synchronously.

type FetchFileInfoResult struct {
	Headers      []string
	SepFlag      jcsv.Chartype
	Encoding     string
	EolByte      byte
	MultiColumns bool
}

// Main function
func FetchHeadersAndDelimiterFromFile(externalBucket, fileKey string, firstKeyFileSize int64, fileFormat, compression, encoding string, delimitor rune,
	multiColumnsInput, noQuotes, fetchHeaders, fetchDelimitor, fetchEncoding, detectCrAsEol, failOnEmptyColumnName bool, fileFormatDataJson string) (*FetchFileInfoResult, error) {
	var fileHd *os.File
	var err error
	var sepFlag jcsv.Chartype
	// log.Printf("*** FetchHeadersAndDelimiterFromFile called, fetchHeaders: %v, fetchDelimitor: %v,  \n", fetchHeaders, fetchDelimitor)
	if delimitor > 0 {
		// log.Printf("*** FetchHeadersAndDelimiterFromFile: provided delimiter %d is %s\n", delimitor, string([]rune{delimitor}))
		sepFlag = jcsv.Chartype(delimitor)
	}
	fileInfo := &FetchFileInfoResult{
		Encoding:     encoding,
		SepFlag:      sepFlag,
		MultiColumns: multiColumnsInput,
	}
	fileHd, err = os.CreateTemp("", "jetstore_headers")
	if err != nil {
		return nil, fmt.Errorf("failed to open temp file: %v", err)
	}
	defer func() {
		if fileHd != nil {
			fn := fileHd.Name()
			fileHd.Close()
			os.Remove(fn)
		}
	}()
	if awsi.IsJetStoreBucket(externalBucket) {
		externalBucket = bucketName
	}
	var byteRange *string
	switch fileFormat {
	case "csv", "headerless_csv", "fixed_width":
		if compression == "none" && firstKeyFileSize > 50000 {
			s := "bytes=0-50000"
			byteRange = &s
		}
	}
	retry := 0
do_retry:
	// Download the object
	fileSize, err := awsi.DownloadFromS3v2(downloader, externalBucket, fileKey, byteRange, fileHd)
	if err != nil {
		if retry < 6 {
			time.Sleep(500 * time.Millisecond)
			retry++
			goto do_retry
		}
		return nil, fmt.Errorf("failed to download s3 file %s: %v", fileKey, err)
	}
	log.Printf("Reading headers from file %s, size %.3f Kb", fileHd.Name(), float64(fileSize)/1024)
	if isTextFormat(fileFormat) && isCompressed(compression) {
		// The file is opened once as the nodes open it, so a compression it does
		// not read in, or a zip archive not holding exactly one file, is refused
		// here, naming the file key, before any node starts.
		_, closeDecompressor, err := newDecompressingReader(fileHd, compression, fileKey)
		if err != nil {
			return nil, err
		}
		closeDecompressor()
		if _, err = fileHd.Seek(0, io.SeekStart); err != nil {
			return nil, fmt.Errorf("error while returning to beginning of file: %v", err)
		}
	}

	switch {
	case strings.HasSuffix(fileFormat, "csv"):
		if fetchDelimitor {
			// determine the csv separator
			fileInfo.SepFlag, err = DetectCsvDelimitor(fileHd, compression)
			if err != nil {
				return nil, err
			}
			log.Println("Detected sep_flag:", fileInfo.SepFlag)
		}
		if fetchEncoding {
			fileInfo.Encoding, err = DetectFileEncoding(fileHd, compression, rune(fileInfo.SepFlag))
			if err != nil {
				return nil, err
			}
			log.Println("Detected encoding:", fileInfo.Encoding)
		}
		if detectCrAsEol {
			b, err := DetectCrAsEol(fileHd, compression)
			if err != nil {
				return nil, err
			}
			if b {
				log.Println("Warning: the file does not contains \\n, using \\r as eol")
				fileInfo.EolByte = '\r'
			}
		}
		if fetchHeaders {
			fileInfo.Headers, err = GetRawHeadersCsv(fileHd, fileKey, fileFormat,
				compression, fileInfo.SepFlag, fileInfo.Encoding, fileInfo.EolByte, fileInfo.MultiColumns, noQuotes, failOnEmptyColumnName)
		}
		return fileInfo, err

	case fileFormat == "parquet":
		if fetchHeaders {
			// Get the file headers from the parquet schema
			fileInfo.Headers, err = GetRawHeadersParquet(fileHd, fileKey)
			return fileInfo, err
		} else {
			return nil,
				fmt.Errorf("error: in FetchHeadersAndDelimiterFromFile for parquet file called, but fetchHeaders is false (bug), filekey: %s",
					fileKey)
		}

	case fileFormat == "fixed_width":
		if fetchEncoding {
			fileInfo.Encoding, err = DetectFileEncoding(fileHd, compression, 0)
			if err != nil {
				return nil, err
			}
			log.Println("Detected encoding:", fileInfo.Encoding)
			return fileInfo, err
		} else {
			return nil,
				fmt.Errorf("error: in FetchHeadersAndDelimiterFromFile for fixed_width file called, but fetchEncoding is false (bug), filekey: %s",
					fileKey)
		}
	case fileFormat == "xlsx":
		//*TODO detect encoding on xlxs?
		if fetchHeaders {
			fileName := fileHd.Name()
			fileHd.Close()
			fileHd = nil
			fileInfo.Headers, err = GetRawHeadersXlsx(failOnEmptyColumnName, fileName, fileFormatDataJson)
			os.Remove(fileName)
			return fileInfo, err
		} else {
			return nil,
				fmt.Errorf("error: in FetchHeadersAndDelimiterFromFile for xlxs file called, but fetchHeaders is false (bug), filekey: %s",
					fileKey)
		}
	default:
		return nil, fmt.Errorf("error: unknown file format: %s for getting headers or delimiter from file", fileFormat)
	}
}

// Get the raw headers from fileHd, put them in *ic
// Use *sepFlag as the csv delimiter
func GetRawHeadersCsv(fileHd *os.File, fileName, fileFormat, compression string, sepFlag jcsv.Chartype,
	encoding string, eolByte byte, multiColumns, noQuotes, failOnEmptyHeader bool) ([]string, error) {
	var err error
	decompressed, closeDecompressor, err := newDecompressingReader(fileHd, compression, fileName)
	if err != nil {
		return nil, err
	}
	defer closeDecompressor()
	utfReader, err := WrapReaderWithDecoder(decompressed, encoding)
	if err != nil {
		return nil, err
	}
	csvReader := csv.NewReader(utfReader)
	csvReader.KeepRawRecord = true
	if sepFlag != 0 {
		csvReader.Comma = rune(sepFlag)
	}
	if eolByte > 0 {
		csvReader.EolByte = eolByte
	}
	if noQuotes {
		csvReader.NoQuotes = true
	} else {
		csvReader.LazyQuotesSpecial = true
	}

	// Read the file headers
	ic, err := csvReader.Read()
	// log.Printf("*** GetRawHeadersCsv: got %d headers, err?: %v\n", len(ic), err)
	if err == io.EOF {
		return nil, errors.New("input csv file is empty (GetRawHeadersCsv)")
	} else if err != nil {
		err = fmt.Errorf("while reading csv headers (GetRawHeadersCsv): %v", err)
		b, _ := json.Marshal(string(csvReader.LastRawRecord()))
		log.Printf("%v: raw record as json string:\n%s", err, string(b))
		return nil, err
	}
	if multiColumns && len(ic) < 2 {
		err = fmt.Errorf("error: delimiter '%s' is not the delimiter used in the file, please verify the file and resubmit", sepFlag.String())
		b, _ := json.Marshal(string(csvReader.LastRawRecord()))
		log.Printf("%v: raw record as json string:\n%s", err, string(b))
		return nil, err
	}
	// Make sure we don't have empty names in rawHeaders
	err = AdjustFillers(failOnEmptyHeader, &ic)
	if err != nil {
		return nil, err
	}
	log.Printf("Got input columns (rawHeaders) from csv file: %d headers, first 3: %v", len(ic), ic[:min(3, len(ic))])
	return ic, nil
}

func AdjustFillers(failOnEmptyHeader bool, rawHeaders *[]string) error {
	for i := range *rawHeaders {
		if (*rawHeaders)[i] == "" {
			if failOnEmptyHeader {
				return fmt.Errorf("empty header found at position %d", i+1)
			}
			(*rawHeaders)[i] = "FILLER"
		}
	}
	return nil
}
