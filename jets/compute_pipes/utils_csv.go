package compute_pipes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"unicode/utf8"

	"github.com/artisoft-io/jetstore/jets/utils/jcsv"
	"github.com/golang/snappy"
	"github.com/saintfish/chardet"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// Utilities for CSV Files

func DetectCsvDelimitor(fileHd ReaderAtSeeker, compression string) (jcsv.Chartype, error) {
	// auto detect the separator based on the first 2048 bytes of the file
	buf := make([]byte, 2048)
	n, err := WrapReaderWithDecompressor(fileHd, compression).Read(buf)
	if n > 0 && err == io.EOF {
		err = nil
	}
	if err != nil {
		return 0, fmt.Errorf("error while ready first few bytes of file: %v", err)
	}
	// Only the bytes read: a reader may use the rest of buf as scratch space
	d, err := jcsv.DetectDelimiter(buf[:n])
	if err != nil {
		return d, fmt.Errorf("while calling jcsv.DetectDelimiter: %v", err)
	}
	_, err = fileHd.Seek(0, 0)
	if err != nil {
		return d, fmt.Errorf("error while returning to beginning of file: %v", err)
	}
	return d, nil
}

func DetectCrAsEol(fileHd ReaderAtSeeker, compression string) (bool, error) {
	// detect if the eol byte is '\r' based on the first 50K bytes of the file
	buf := make([]byte, 50000)
	n, err := WrapReaderWithDecompressor(fileHd, compression).Read(buf)
	if n > 0 && err == io.EOF {
		err = nil
	}
	if err != nil {
		return false, fmt.Errorf("error while ready first few bytes of file: %v", err)
	}
	nCr := 0
	nLf := 0
	// Only the bytes read: a reader may use the rest of buf as scratch space
	for _, c := range buf[:n] {
		switch c {
		case '\r':
			nCr++
		case '\n':
			nLf++
		}
	}
	var result bool
	if nLf == 0 && nCr > 1 {
		result = true
	}
	_, err = fileHd.Seek(0, 0)
	if err != nil {
		return false, fmt.Errorf("error while returning to beginning of file: %v", err)
	}
	return result, nil
}

// DetectFileEncoding detects the encoding of the file fileHd, of compression,
// from its first 25000 bytes once decompressed, as the readers read it
// (WrapReaderWithDecompressor), and returns to the beginning of the file. Until
// 2026-11-29 it read the bytes as stored, so the encoding of a compressed file
// was detected on its compressed bytes.
func DetectFileEncoding(fileHd ReaderAtSeeker, compression string, delimit rune) (encoding string, err error) {
	buf := make([]byte, 25000)
	// A decompressor returns a block at a time: read until the buffer is full
	// or the file ends.
	n, err2 := io.ReadFull(WrapReaderWithDecompressor(fileHd, compression), buf)
	if err2 == io.ErrUnexpectedEOF {
		err2 = nil
	}
	if err2 != nil {
		err = fmt.Errorf("error while reading first few bytes of file: %v", err2)
		return
	}
	// A full buffer is a sample the buffer may have cut inside a character
	truncated := n == len(buf)
	buf = buf[:n]
	defer func() {
		_, err2 := fileHd.Seek(0, 0)
		if err == nil && err2 != nil {
			err = err2
		}
	}()
	encoding, err = detectEncoding(buf, delimit, truncated)
	return
}

var by rune = []rune("þÿ")[0]
var yb rune = []rune("ÿþ")[0]
var ErrEOFTooEarly error = errors.New("error: cannot determine encoding, got EOF")
var ErrUnknownEncoding error = errors.New("encoding unknown, unable to detect the encoding")
var ErrUnknownEncodingOrWrongDelimit error = errors.New("unable to detect the file encoding or the specified delimiter is not the delimiter used in the file")
var ErrFileZipArchive error = errors.New("the file is a ZIP archive")
var testEncoding []string = []string{"UTF-8", "UTF-16LE", "UTF-16BE", "ISO-8859-1", "ISO-8859-2"}

// DetectEncoding detects the encoding of the sample data, a whole file or its
// first bytes, with the delimiter delimit (0 for none): see detectEncoding.
func DetectEncoding(data []byte, delimit rune) (string, error) {
	return detectEncoding(data, delimit, false)
}

// detectEncoding detects the encoding of the sample data: chardet's when it is
// confident, else the first of testEncoding that decodes the whole sample
// without an invalid character and, when delimit is not 0, finds delimit in its
// first row. A decoding that finds no line break in a sample whose bytes hold
// one reads the bytes in units of the wrong size, as UTF-16 reads a single-byte
// file, and is refused too. When truncated, the sample is the first bytes of a
// longer file and its last character may be cut: an invalid character there is
// not counted.
//
// Until 2026-11-29 only the first row was decoded, so a file whose header is
// plain ASCII was detected as UTF-8 whatever its rows held.
func detectEncoding(data []byte, delimit rune, truncated bool) (string, error) {
	log.Println("Detect Encoding called")
	// Check if chardet gets a high confidence match
	detector := chardet.NewTextDetector()
	dresult, err := detector.DetectBest(data)
	if err == nil && dresult.Confidence > 75 {
		switch dresult.Charset {
		case "UTF-8":
			return "UTF-8", nil
		case "UTF-16", "UTF-16LE":
			return "UTF-16LE", nil
		case "UTF-16BE":
			return "UTF-16BE", nil
		case "ISO-8859-1":
			return "ISO-8859-1", nil
		case "ISO-8859-2":
			return "ISO-8859-2", nil
		default:
			// continue to homemade detection
		}
	}
	dataHasLf := bytes.IndexByte(data, '\n') >= 0
	for _, encoding := range testEncoding {
		r, _ := WrapReaderWithDecoder(bytes.NewReader(data), encoding)
		decoded, err := io.ReadAll(r)
		if len(decoded) == 0 {
			return "", ErrEOFTooEarly
		}
		txt := string(decoded)
		// the first row, as bufio.ScanLines reads it
		firstRow, _, _ := strings.Cut(txt, "\n")
		firstRow = strings.TrimSuffix(firstRow, "\r")
		delimitCount := 0
		if delimit > 0 {
			delimitCount = strings.Count(firstRow, string(delimit))
		}
		// count the nbr of rune error
		ec := 0
		zc := 0
		if err != nil {
			ec++
		}
		for i, r := range txt {
			switch {
			case r == utf8.RuneError:
				if !truncated || i+utf8.RuneLen(r) < len(txt) {
					ec++
				}
			case i == 0 && (r == by || r == yb):
				ec++
			case r == 0:
				zc++
			}
		}
		if dataHasLf && !strings.Contains(txt, "\n") {
			ec++
		}
		if delimit > 0 {
			log.Printf("Detect Encoding: %s has %d errors, %d zeros, delimit count: %d", encoding, ec, zc, delimitCount)
		} else {
			log.Printf("Detect Encoding: %s has %d errors and %d zeros", encoding, ec, zc)
		}
		if ec == 0 {
			switch {

			case strings.HasPrefix(firstRow, "PK\u0003\u0004"):
				log.Println(ErrFileZipArchive.Error())
				return "", ErrFileZipArchive

			case delimit == 0 || delimitCount > 0:
				return encoding, nil
			}
		}
	}
	s, _ := json.Marshal(string(data))
	if len(s) > 500 {
		s = s[:500]
	}
	log.Println("Unable to detect encoding, raw data as json string:", string(s))
	if delimit > 0 {
		return "", ErrUnknownEncodingOrWrongDelimit
	}
	return "", ErrUnknownEncoding
}

func WrapReaderWithDecompressor(r io.Reader, compression string) io.Reader {
	switch compression {
	case "snappy":
		return snappy.NewReader(r)
	default:
		return r
	}
}

func WrapReaderWithDecoder(r io.Reader, encoding string) (utfReader io.Reader, err error) {
	// log.Printf("WrapReaderWithDecoder for encoding '%s'", encoding)
	switch strings.ToUpper(encoding) {
	case "":
		// passthrough
		utfReader = r
	case "UTF-8":
		// Make a transformer that assumes UTF-8 but abides by the BOM.
		utfReader = unicode.UTF8.NewDecoder().Reader(r)

	case "UTF-16", "UTF-16LE":
		// Make an tranformer that decodes MS-Windows (16LE) UTF files:
		// Make a transformer that abides by BOM if found:
		utfReader = unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder().Reader(r)

	case "UTF-16BE":
		// Make an tranformer that decodes UTF-16BE files:
		// Make a transformer that abides by BOM if found:
		utfReader = unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder().Reader(r)

	case "ISO-8859-1":
		// 	decoder := charmap.ISO8859_1.NewDecoder()
		utfReader = charmap.ISO8859_1.NewDecoder().Reader(r)

	case "ISO-8859-2":
		// decoder := charmap.ISO8859_2.NewDecoder()
		utfReader = charmap.ISO8859_2.NewDecoder().Reader(r)

	default:
		err = fmt.Errorf("error: unsupported encoding: %s (WrapReaderWithDecoder)", encoding)
	}
	return
}

func WrapWriterWithEncoder(w io.Writer, encoding string) (utfWriter io.Writer, err error) {
	// log.Printf("WrapWriterWithEncoder for encoding '%s'", encoding)
	switch strings.ToUpper(encoding) {
	case "":
		// passthrough
		utfWriter = w
	case "UTF-8":
		// Make a transformer that assumes UTF-8 but abides by the BOM.
		utfWriter = unicode.UTF8.NewEncoder().Writer(w)

	case "UTF-16", "UTF-16LE":
		// Make an tranformer that decodes MS-Windows (16LE) UTF files:
		utfWriter = unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Writer(w)

	case "UTF-16BE":
		// Make an tranformer that decodes UTF-16BE files:
		utfWriter = unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewEncoder().Writer(w)

	case "ISO-8859-1":
		utfWriter = charmap.ISO8859_1.NewEncoder().Writer(w)

	case "ISO-8859-2":
		utfWriter = charmap.ISO8859_2.NewEncoder().Writer(w)

	default:
		err = fmt.Errorf("error: unsupported encoding: %s (WrapWriterWithEncoder)", encoding)
	}
	return
}
