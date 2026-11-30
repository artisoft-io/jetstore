package compute_pipes

import (
	"bytes"
	"strings"
	"testing"

	"golang.org/x/text/encoding/unicode"
)

// A UTF-16 file with no byte order mark whose text is plain ASCII is detected
// as UTF-16, little or big endian by where its NUL bytes fall. Every character
// of such a file has a NUL byte, which UTF-8 reads as a NUL character, so until
// 2026-11-29 it was detected as UTF-8, NULs and all.
func TestAnAsciiUtf16FileWithNoBomIsUtf16(t *testing.T) {
	encode := func(s string, endianness unicode.Endianness) []byte {
		t.Helper()
		u, err := unicode.UTF16(endianness, unicode.IgnoreBOM).NewEncoder().String(s)
		if err != nil {
			t.Fatal(err)
		}
		return []byte(u)
	}
	csvRows := "name,city,note\n" + strings.Repeat("Anna,Montreal,first row\nJose,Quebec,second row\n", 3)
	fwRows := "NAME      CITY      \n" + strings.Repeat("Anna      Montreal  \nJose      Quebec    \n", 3)
	for _, c := range []struct {
		name    string
		data    []byte
		delimit rune
		want    string
	}{
		{"csv, utf-16le", encode(csvRows, unicode.LittleEndian), ',', "UTF-16LE"},
		{"csv, utf-16be", encode(csvRows, unicode.BigEndian), ',', "UTF-16BE"},
		{"fixed width, utf-16le", encode(fwRows, unicode.LittleEndian), 0, "UTF-16LE"},
		{"fixed width, utf-16be", encode(fwRows, unicode.BigEndian), 0, "UTF-16BE"},
		{"one row, utf-16be", encode("NAME      CITY      ", unicode.BigEndian), 0, "UTF-16BE"},
	} {
		got, err := DetectFileEncoding(bytes.NewReader(c.data), "none", c.delimit)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v, want %q", c.name, got, err, c.want)
		}
	}
}

// A single-byte file padded with runs of NUL bytes is not read as UTF-16: its
// NULs do not fall on one byte of each pair.
func TestANulPaddedFileIsNotUtf16(t *testing.T) {
	pad := string(make([]byte, 6))
	data := []byte("NAME      CITY" + pad + "\n" + strings.Repeat("Anna      Montreal"+pad+"\nJose      Quebec  "+pad+"\n", 3))
	got, err := DetectFileEncoding(bytes.NewReader(data), "none", 0)
	if err != nil || got != "UTF-8" {
		t.Errorf("got %q, %v, want UTF-8", got, err)
	}
}
