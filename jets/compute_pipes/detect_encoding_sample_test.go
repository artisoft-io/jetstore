package compute_pipes

import (
	"bytes"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// The encoding is detected on the whole sample read, not on its first row only.
// Until 2026-11-29 a file whose header is plain ASCII was detected as UTF-8
// whatever its rows held, so the accented letters of an ISO-8859-1 file were
// read as replacement characters.
func TestTheEncodingIsDetectedOnTheWholeSample(t *testing.T) {
	latin1 := func(s string) string {
		t.Helper()
		l, err := charmap.ISO8859_1.NewEncoder().String(s)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	utf16 := func(s string) string {
		t.Helper()
		u, err := unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewEncoder().String(s)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	csvRows := "name,city,note\n" + strings.Repeat("Anna,Montréal,première ligne\nJosé,Québec,deuxième ligne\n", 3)
	// A fixed-width file of an even length: decoded as UTF-16 its bytes hold no
	// invalid code unit, and no line break either.
	fwRows := "NAME      CITY      \n" + strings.Repeat("Anna      Montréal  \nJosé      Québec    \n", 3)
	for _, c := range []struct {
		name    string
		data    string
		delimit rune
		want    string
	}{
		{"csv, ascii header, iso-8859-1 rows", latin1(csvRows), ',', "ISO-8859-1"},
		{"fixed width, ascii header, iso-8859-1 rows", latin1(fwRows), 0, "ISO-8859-1"},
		{"fixed width of an odd length", latin1(fwRows + "X"), 0, "ISO-8859-1"},
		{"csv, utf-8", csvRows, ',', "UTF-8"},
		{"fixed width, utf-8", fwRows, 0, "UTF-8"},
		{"csv, utf-16le with no bom", utf16(csvRows), ',', "UTF-16LE"},
	} {
		got, err := DetectFileEncoding(bytes.NewReader([]byte(c.data)), "none", c.delimit)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v, want %q", c.name, got, err, c.want)
		}
	}
}

// A sample the buffer cuts may end inside a character: that is not an error in
// the encoding.
func TestASampleCutInsideACharacterIsStillUtf8(t *testing.T) {
	rows := strings.Repeat("José,Montréal\n", 3000)
	// pad the header so that the last two-byte letter the sample starts is cut
	head := "name,city\n"
	i := bytes.LastIndexByte([]byte(head + rows)[:25000], "é"[0])
	data := []byte("name" + strings.Repeat("_", 24999-i) + ",city\n" + rows)
	if b := data[24999]; b != "é"[0] {
		t.Fatalf("the sample ends on %x, want the first byte of a two-byte letter", b)
	}
	got, err := DetectFileEncoding(bytes.NewReader(data), "none", ',')
	if err != nil || got != "UTF-8" {
		t.Errorf("got %q, %v, want UTF-8", got, err)
	}
}
