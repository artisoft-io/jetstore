package csv

import (
	"io"
	"strings"
	"testing"
)

// RecordOffset is where the record Read returned last starts: past the empty
// lines Read skips, on the first line of a record holding a quoted line break,
// with CRLF line ends counted as stored.
func TestRecordOffsetIsWhereTheRecordStarts(t *testing.T) {
	const input = "a,b\r\n\n\nc,\"d\ne\"\r\n\r\nf,g\nh,i"
	r := NewReader(strings.NewReader(input))
	var got []int64
	for {
		record, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		offset := r.RecordOffset()
		if !strings.HasPrefix(input[offset:], record[0]+",") {
			t.Errorf("record %q at %d, where the input reads %q", record, offset, input[offset:])
		}
		got = append(got, offset)
	}
	want := []int64{0, 7, 18, 22}
	if len(got) != len(want) {
		t.Fatalf("offsets %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("offsets %v, want %v", got, want)
		}
	}
}
