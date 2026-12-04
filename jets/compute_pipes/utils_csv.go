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
	"github.com/saintfish/chardet"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// Utilities for CSV Files

func DetectCsvDelimitor(fileHd ReaderAtSeeker, compression string) (jcsv.Chartype, error) {
	// auto detect the separator based on the first 2048 bytes of the file
	buf := make([]byte, 2048)
	n, err := readDecompressedPrefix(fileHd, compression, buf)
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
	n, err := readDecompressedPrefix(fileHd, compression, buf)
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
// (newDecompressingReader), and returns to the beginning of the file. Until
// 2026-11-29 it read the bytes as stored, so the encoding of a compressed file
// was detected on its compressed bytes.
func DetectFileEncoding(fileHd ReaderAtSeeker, compression string, delimit rune) (encoding string, err error) {
	buf := make([]byte, 25000)
	n, err2 := readDecompressedPrefix(fileHd, compression, buf)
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
// Before all of these, a sample whose NUL bytes fall on one byte of each pair
// (utf16ByNulBytes) is tried as UTF-16 of that byte order: UTF-8 reads such a
// file without an invalid character, its NULs as NUL characters. A sample with
// no NUL byte is detected as it was.
//
// Until 2026-11-29 only the first row was decoded, so a file whose header is
// plain ASCII was detected as UTF-8 whatever its rows held, and a UTF-16 file
// with no byte order mark whose text is plain ASCII was detected as UTF-8.
func detectEncoding(data []byte, delimit rune, truncated bool) (string, error) {
	log.Println("Detect Encoding called")
	dataHasLf := bytes.IndexByte(data, '\n') >= 0
	if encoding := utf16ByNulBytes(data); encoding != "" {
		ok, err := decodesAs(data, encoding, delimit, truncated, dataHasLf)
		if err != nil {
			return "", err
		}
		if ok {
			return encoding, nil
		}
	}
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
	for _, encoding := range testEncoding {
		ok, err := decodesAs(data, encoding, delimit, truncated, dataHasLf)
		if err != nil {
			return "", err
		}
		if ok {
			return encoding, nil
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

// decodesAs reports whether encoding decodes the sample data without an invalid
// character, with a line break when the bytes hold one, and, when delimit is
// not 0, with delimit in its first row (see detectEncoding). It fails with
// ErrEOFTooEarly on a sample that decodes to nothing and ErrFileZipArchive on a
// ZIP archive.
func decodesAs(data []byte, encoding string, delimit rune, truncated, dataHasLf bool) (bool, error) {
	r, _ := WrapReaderWithDecoder(bytes.NewReader(data), encoding)
	decoded, err := io.ReadAll(r)
	if len(decoded) == 0 {
		return false, ErrEOFTooEarly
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
	if ec > 0 {
		return false, nil
	}
	if strings.HasPrefix(firstRow, "PK\u0003\u0004") {
		log.Println(ErrFileZipArchive.Error())
		return false, ErrFileZipArchive
	}
	return delimit == 0 || delimitCount > 0, nil
}

// utf16ByNulBytes is the UTF-16 byte order the NUL bytes of the sample data
// point to, or "" when they point to none. Text in UTF-16 whose characters are
// mostly below U+0100, as Latin text is, has a NUL as the high byte of most code
// units: the second byte of each pair in little endian, the first in big
// endian. So at least half the pairs must hold a NUL on one side, and the other
// side at most a tenth as many: a single-byte file padded with runs of NULs has
// them on both sides alike.
func utf16ByNulBytes(data []byte) string {
	var even, odd int
	units := len(data) / 2
	for i := 0; i+1 < len(data); i += 2 {
		if data[i] == 0 {
			even++
		}
		if data[i+1] == 0 {
			odd++
		}
	}
	switch {
	case units == 0:
		return ""
	case 2*odd >= units && 10*even <= odd:
		return "UTF-16LE"
	case 2*even >= units && 10*odd <= even:
		return "UTF-16BE"
	}
	return ""
}

// readDecompressedPrefix reads the first len(buf) bytes of fileHd once
// decompressed (newDecompressingReader), or all of them when the file is
// shorter, and returns how many it read. A decompressor returns a block at a
// time, so it reads until the buffer is full or the file ends: until 2026-12-03
// the delimiter and end-of-line detections read once, and were handed whatever
// the first block held.
func readDecompressedPrefix(fileHd ReaderAtSeeker, compression string, buf []byte) (int, error) {
	r, closeDecompressor, err := newDecompressingReader(fileHd, compression, "the input's first file")
	if err != nil {
		return 0, err
	}
	defer closeDecompressor()
	n, err := io.ReadFull(r, buf)
	if err == io.ErrUnexpectedEOF || (err == io.EOF && n > 0) {
		err = nil
	}
	return n, err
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
