package compute_pipes

import (
	"bufio"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// SourcePositionColumn is the input_row column a pipeline adds, among the
// columns its input_row channel spec names, to have each record of the main
// input carry its position in its source file:
//
//	"channels": [{"name": "input_row", "columns": ["jets:source_position"]}]
//
// The sharding step's reader fills it, for each record of the main input, with
// the byte offset of the record's first byte in its file, as a decimal string:
//
//   - in the file as stored, for an uncompressed csv, headerless_csv or
//     fixed_width file, whether the file is read whole or in byte ranges
//     (shards): each range knows where it starts in the file;
//   - in the decompressed content, for a compressed one (snappy, gzip, zip),
//     which is read whole;
//   - before decoding: the offset counts the file's bytes, not the characters
//     JetStore reads them as (encodings none, UTF-8, ISO-8859-1, ISO-8859-2).
//
// It is a position, not a row ordinal: the record is the one that starts at
// that byte, and reading the (decompressed) file from it gives the record
// first. It is the same whatever the shard size and on every run of the same
// file. The column is filled at the sharding step, where the file is read,
// and is data from then on, like any other input_row column, so a stage file
// carries it to the reducing steps.
//
// A pipeline that does not name the column is read as before: no column is
// added, and jets:key, a hash of the record, is unchanged. A parquet or xlsx
// main input, or a UTF-16 one, cannot have it: the start refuses a pipeline
// naming the column on such an input (checkSourcePositionInput), naming it.
// Added 2026-12-03, for lineage: a value derived from a record can cite the
// source row it came from, where jets:key is a hash of the record's content and
// a reader's row count is per shard.
const SourcePositionColumn = "jets:source_position"

// sourcePositionFormats are the formats of a main input whose records can carry
// their source position.
var sourcePositionFormats = []string{"csv", "headerless_csv", "fixed_width"}

// sourcePositionEncodings are the encodings of a main input whose records can
// carry their source position: those that decode a file one byte-oriented line
// at a time ("" reads the bytes as they are).
var sourcePositionEncodings = []string{"", "UTF-8", "ISO-8859-1", "ISO-8859-2"}

// asksForSourcePosition reports whether the input_row channel spec names
// SourcePositionColumn.
func asksForSourcePosition(cpConfig *ComputePipesConfig) bool {
	return slices.Contains(GetAdditionalInputColumns(cpConfig), SourcePositionColumn)
}

// validateSourcePosition is the document check of a pipeline naming
// SourcePositionColumn: the input_row channel spec names it once, and the
// sharding step's input channel, where it names a format or an encoding, names
// one whose records can carry it. The format and the encoding often come from
// the source configuration or the file, which the start checks
// (checkSourcePositionInput).
func validateSourcePosition(cpConfig *ComputePipesConfig) error {
	columns := GetAdditionalInputColumns(cpConfig)
	if n := countOf(columns, SourcePositionColumn); n == 0 {
		return nil
	} else if n > 1 {
		return fmt.Errorf("configuration error: channel 'input_row' names column '%s' %d times", SourcePositionColumn, n)
	}
	if len(cpConfig.PipesConfig) == 0 {
		return nil
	}
	ic := &cpConfig.PipesConfig[0].InputChannel
	return checkSourcePositionFormat(ic.Format, ic.Encoding, "input_channel '"+ic.Name+"'")
}

// checkSourcePositionInput refuses, at the sharding start, a pipeline naming
// SourcePositionColumn whose main input is read in a format or an encoding its
// records cannot carry their position in. format and encoding are the main
// input's as the start resolved them (the source configuration's, the file's).
func checkSourcePositionInput(cpConfig *ComputePipesConfig, format, encoding string) error {
	if !asksForSourcePosition(cpConfig) {
		return nil
	}
	return checkSourcePositionFormat(format, encoding, "the main input")
}

// checkSourcePositionFormat refuses a format or an encoding, when named, of
// which a record cannot carry its source position. what names the channel.
func checkSourcePositionFormat(format, encoding, what string) error {
	if format != "" && !slices.Contains(sourcePositionFormats, format) {
		return fmt.Errorf("configuration error: channel 'input_row' names column '%s', and %s is read as %s: "+
			"a record's source position is given for formats %s only", SourcePositionColumn, what, format,
			strings.Join(sourcePositionFormats, ", "))
	}
	if !slices.Contains(sourcePositionEncodings, strings.ToUpper(encoding)) {
		return fmt.Errorf("configuration error: channel 'input_row' names column '%s', and %s is read in encoding %s: "+
			"a record's source position is given for encodings none, %s only", SourcePositionColumn, what, encoding,
			strings.Join(sourcePositionEncodings[1:], ", "))
	}
	return nil
}

func countOf(values []string, v string) int {
	n := 0
	for _, s := range values {
		if s == v {
			n++
		}
	}
	return n
}

// sourcePositions gives the source position of a record from the offset, in
// the bytes a reader parses (decompressed and decoded), of its first byte.
type sourcePositions struct {
	// base is the source position of the first byte read: the start of the
	// byte range, and where the read was positioned in it.
	base int64
	// lines maps the bytes parsed to the bytes as stored; nil when they are the
	// same bytes (no encoding).
	lines *positionedLineReader
}

// of returns the source position of the record whose first byte is at offset
// parsed in the bytes parsed. parsed is the start of a line.
func (sp *sourcePositions) of(parsed int64) (int64, error) {
	if sp.lines == nil {
		return sp.base + parsed, nil
	}
	raw, err := sp.lines.rawOffsetOf(parsed)
	if err != nil {
		return 0, err
	}
	return sp.base + raw, nil
}

// newSourcePositionReader is WrapReaderWithDecoder for a read that gives each
// record its source position: it returns the reader to parse and the positions
// of what it parses. r is the file's bytes (decompressed) from source position
// base. eol is the byte a line ends with. A file in an encoding is decoded one
// line at a time, as WrapReaderWithDecoder's decoder decodes it (each of these
// encodings decodes a line, which ends with an ASCII byte, as it decodes the
// stream holding it), so where each line starts in the file is known.
func newSourcePositionReader(r io.Reader, encoding string, eol byte, base int64) (io.Reader, *sourcePositions, error) {
	var decode func([]byte) ([]byte, error)
	switch strings.ToUpper(encoding) {
	case "":
		return r, &sourcePositions{base: base}, nil
	case "UTF-8":
		decoder := unicode.UTF8.NewDecoder()
		decode = func(line []byte) ([]byte, error) {
			if utf8.Valid(line) {
				return line, nil // the decoder leaves valid UTF-8, a byte order mark included, as it is
			}
			return decoder.Bytes(line)
		}
	case "ISO-8859-1", "ISO-8859-2":
		decoder := charmap.ISO8859_1.NewDecoder()
		if strings.ToUpper(encoding) == "ISO-8859-2" {
			decoder = charmap.ISO8859_2.NewDecoder()
		}
		decode = func(line []byte) ([]byte, error) {
			if isASCII(line) {
				return line, nil
			}
			return decoder.Bytes(line)
		}
	default:
		return nil, nil, fmt.Errorf("error: a record's source position (column '%s') is not given in encoding %s: "+
			"expecting none, %s", SourcePositionColumn, encoding, strings.Join(sourcePositionEncodings[1:], ", "))
	}
	lines := &positionedLineReader{src: bufio.NewReader(r), eol: eol, decode: decode}
	return lines, &sourcePositions{base: base, lines: lines}, nil
}

func isASCII(b []byte) bool {
	for _, c := range b {
		if c >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// positionedLineReader reads a file one line at a time, decodes each line, and
// keeps where each line it returned ends, in the bytes returned and in the
// bytes as stored, until a lookup passes it. The parser reading it reads ahead
// (a buffer's worth), so the lines kept are those it has read and not yet
// looked up.
type positionedLineReader struct {
	src     *bufio.Reader
	eol     byte
	decode  func(line []byte) ([]byte, error)
	lineBuf []byte     // a line longer than src's buffer
	out     []byte     // the decoded bytes of the current line not yet returned
	parsed  int64      // decoded bytes returned or pending, up to the current line's end
	raw     int64      // stored bytes read, up to the current line's end
	marks   []lineMark // line ends from head on, not yet looked up
	head    int
	err     error
}

type lineMark struct{ parsed, raw int64 }

func (r *positionedLineReader) Read(p []byte) (int, error) {
	for len(r.out) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		line, err := r.src.ReadSlice(r.eol)
		if err == bufio.ErrBufferFull {
			r.lineBuf = append(r.lineBuf[:0], line...)
			for err == bufio.ErrBufferFull {
				line, err = r.src.ReadSlice(r.eol)
				r.lineBuf = append(r.lineBuf, line...)
			}
			line = r.lineBuf
		}
		if err != nil {
			r.err = err // returned once the line is
		}
		if len(line) == 0 {
			continue
		}
		decoded := line
		if r.decode != nil {
			var derr error
			if decoded, derr = r.decode(line); derr != nil {
				r.err = fmt.Errorf("while decoding a line at source byte %d: %v", r.raw, derr)
				return 0, r.err
			}
		}
		r.raw += int64(len(line))
		r.parsed += int64(len(decoded))
		if r.head > 1024 && r.head*2 > len(r.marks) {
			r.marks = append(r.marks[:0], r.marks[r.head:]...)
			r.head = 0
		}
		r.marks = append(r.marks, lineMark{parsed: r.parsed, raw: r.raw})
		r.out = decoded
	}
	n := copy(p, r.out)
	r.out = r.out[n:]
	return n, nil
}

// rawOffsetOf returns the offset in the bytes as stored of the line starting at
// offset parsed in the bytes returned. Lookups are in increasing order: the
// lines ending before parsed are passed.
func (r *positionedLineReader) rawOffsetOf(parsed int64) (int64, error) {
	if parsed == 0 {
		return 0, nil
	}
	for r.head < len(r.marks) && r.marks[r.head].parsed < parsed {
		r.head++
	}
	if r.head < len(r.marks) && r.marks[r.head].parsed == parsed {
		r.head++
		return r.marks[r.head-1].raw, nil
	}
	return 0, fmt.Errorf("error: no line starts at byte %d of the decoded input, cannot give the record its source position",
		parsed)
}

// lineStartSplitter is bufio.ScanLines that keeps where, in the bytes scanned,
// the line it returned last starts.
type lineStartSplitter struct {
	next  int64 // where the next line starts
	start int64 // where the line returned last starts
}

func (s *lineStartSplitter) split(data []byte, atEOF bool) (int, []byte, error) {
	advance, token, err := bufio.ScanLines(data, atEOF)
	if token != nil {
		s.start = s.next
		s.next += int64(advance)
	}
	return advance, token, err
}
