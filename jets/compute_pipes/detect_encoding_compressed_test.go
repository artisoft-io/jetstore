package compute_pipes

import (
	"bytes"
	"testing"

	"github.com/golang/snappy"
	"golang.org/x/text/encoding/unicode"
)

// snappyOf is data as a snappy stream, as the writers write it.
func snappyOf(t *testing.T, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := snappy.NewBufferedWriter(&b)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// The encoding of a compressed file is detected on its decompressed bytes, as
// its delimiter and its headers are. Until 2026-11-29 it was detected on the
// compressed bytes.
func TestTheEncodingOfACompressedFileIsDetected(t *testing.T) {
	rows := "nom,ville,crédit\nAnna,Montréal,première ligne\nJosé,Québec,deuxième ligne\n"
	utf16, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String(rows)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, data, want string
	}{
		{"utf-8", rows, "UTF-8"},
		{"utf-16le", utf16, "UTF-16LE"},
	} {
		for _, compression := range []string{"none", "snappy"} {
			data := []byte(c.data)
			if compression == "snappy" {
				data = snappyOf(t, data)
			}
			r := bytes.NewReader(data)
			got, err := DetectFileEncoding(r, compression, ',')
			if err != nil || got != c.want {
				t.Errorf("%s, %s: got %q, %v, want %q", c.name, compression, got, err, c.want)
			}
			if pos, _ := r.Seek(0, 1); pos != 0 {
				t.Errorf("%s, %s: left the file at %d, want 0", c.name, compression, pos)
			}
		}
	}
}
