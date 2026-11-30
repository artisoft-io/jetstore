package compute_pipes

import (
	"bytes"
	"testing"
)

// scratchReader returns the bytes of a file and, as the io.Reader contract
// allows, uses the rest of the caller's buffer as scratch space, leaving it
// filled with scratch. A detection that reads past the bytes returned reads the
// scratch.
type scratchReader struct {
	*bytes.Reader
	scratch byte
}

func (r *scratchReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	for i := n; i < len(p); i++ {
		p[i] = r.scratch
	}
	return n, err
}

// The delimiter of a file shorter than the sample is detected on the bytes the
// file has. Until 2026-11-29 the whole 2,048-byte buffer was passed, the bytes
// past the end of the file included.
func TestTheDelimiterIsDetectedOnTheBytesRead(t *testing.T) {
	r := &scratchReader{Reader: bytes.NewReader([]byte("a,b,c\n1,2,3\n")), scratch: '|'}
	d, err := DetectCsvDelimitor(r, "none")
	if err != nil || d != ',' {
		t.Errorf("got %q, %v, want ','", rune(d), err)
	}
}

// A carriage return as the end of line is detected on the bytes read. Until
// 2026-11-29 the whole 50,000-byte buffer was scanned.
func TestCrAsEolIsDetectedOnTheBytesRead(t *testing.T) {
	r := &scratchReader{Reader: bytes.NewReader([]byte("a,b\r1,2\r3,4\r")), scratch: '\n'}
	b, err := DetectCrAsEol(r, "none")
	if err != nil || !b {
		t.Errorf("got %v, %v, want true", b, err)
	}
}
