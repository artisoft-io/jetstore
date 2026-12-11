package segmented

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Separators are the characters a file uses, as its interchange header
// declares them. Component and Repetition are 0 when the layout locates none.
type Separators struct {
	Element    byte
	Component  byte
	Repetition byte
	Segment    byte
}

// MaxSegmentLength bounds one segment. A longer one is refused rather than
// read, since no conforming segment is near it and an unbounded token is how a
// file with the wrong terminator would exhaust memory.
const MaxSegmentLength = 1 << 20

// headerPeek is how much of a file is read to find the separators: an offset
// in a layout is at most 1023, and a header is shorter than this.
const headerPeek = 4096

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// skipPreamble discards a UTF-8 byte order mark and whitespace before the
// interchange header, so that a header's offsets count from its first
// character.
func skipPreamble(r *bufio.Reader) error {
	if b, err := r.Peek(3); err == nil && bytes.Equal(b, utf8BOM) {
		if _, err := r.Discard(3); err != nil {
			return err
		}
	}
	for {
		b, err := r.Peek(1)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !isSpace(b[0]) {
			return nil
		}
		if _, err := r.Discard(1); err != nil {
			return err
		}
	}
}

func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\r' || b == '\n' }

// detectSeparators reads the separators from the start of the interchange
// header, prefix, as the layout's syntax section locates them.
func detectSeparators(l *Layout, prefix []byte) (Separators, error) {
	var seps Separators
	header := l.Envelope.Interchange.Header
	if !bytes.HasPrefix(prefix, []byte(header)) {
		got := prefix[:min(len(prefix), len(header)+8)]
		return seps, fmt.Errorf("the file does not begin with the interchange header %q (it begins %q)", header, got)
	}
	fixed := func(name string, loc Locator) (byte, error) {
		if loc.Offset != nil {
			if *loc.Offset >= len(prefix) {
				return 0, fmt.Errorf("the %s is at offset %d, past the end of the file", name, *loc.Offset)
			}
			return prefix[*loc.Offset], nil
		}
		return loc.Value[0], nil
	}
	var err error
	if seps.Element, err = fixed("element separator", l.Syntax.ElementSeparator); err != nil {
		return seps, err
	}
	if seps.Segment, err = fixed("segment terminator", l.Syntax.SegmentTerminator); err != nil {
		return seps, err
	}
	if len(prefix) <= len(header) || prefix[len(header)] != seps.Element {
		return seps, fmt.Errorf("the interchange header %q is not followed by the element separator %q", header, seps.Element)
	}
	end := bytes.IndexByte(prefix, seps.Segment)
	if end < 0 {
		return seps, fmt.Errorf("no segment terminator %q in the first %d bytes", seps.Segment, len(prefix))
	}
	fields := strings.Split(string(prefix[:end]), string(seps.Element))
	located := func(name string, loc *Locator) (byte, error) {
		switch {
		case loc == nil:
			return 0, nil
		case loc.Element > 0:
			if loc.Element >= len(fields) {
				return 0, fmt.Errorf("the %s is element %d of the header, which has %d", name, loc.Element, len(fields)-1)
			}
			v := strings.TrimRight(fields[loc.Element], "\r\n")
			if len(v) != 1 {
				return 0, fmt.Errorf("the %s, element %d of the header, is %q, not one character", name, loc.Element, v)
			}
			return v[0], nil
		default:
			return fixed(name, *loc)
		}
	}
	if seps.Component, err = located("component separator", l.Syntax.ComponentSeparator); err != nil {
		return seps, err
	}
	if seps.Repetition, err = located("repetition separator", l.Syntax.RepetitionSeparator); err != nil {
		return seps, err
	}
	all := map[byte]string{}
	for _, s := range []struct {
		name string
		b    byte
	}{{"element separator", seps.Element}, {"component separator", seps.Component},
		{"repetition separator", seps.Repetition}, {"segment terminator", seps.Segment}} {
		if s.b == 0 {
			continue
		}
		if isAlnum(s.b) {
			return seps, fmt.Errorf("the %s is %q, a letter or digit", s.name, s.b)
		}
		if other, dup := all[s.b]; dup {
			return seps, fmt.Errorf("the %s and the %s are both %q", s.name, other, s.b)
		}
		all[s.b] = s.name
	}
	return seps, nil
}

func isAlnum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// segmentScanner splits a file into segments at the terminator.
func segmentScanner(r io.Reader, terminator byte) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 64*1024), MaxSegmentLength)
	s.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.IndexByte(data, terminator); i >= 0 {
			return i + 1, data[:i], nil
		}
		if atEOF && len(data) > 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	})
	return s
}

// String renders the separators for the report.
func (s Separators) String() string {
	parts := []string{fmt.Sprintf("element %q", s.Element)}
	if s.Component != 0 {
		parts = append(parts, fmt.Sprintf("component %q", s.Component))
	}
	if s.Repetition != 0 {
		parts = append(parts, fmt.Sprintf("repetition %q", s.Repetition))
	}
	return strings.Join(append(parts, fmt.Sprintf("segment %q", s.Segment)), ", ")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
