package segmented

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strings"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

// Library is a set of layouts, which selects one for a file by the file's
// transaction and version.
type Library struct {
	parsers []*Parser
	names   []string
}

// LoadLibrary reads every file ending LayoutSuffix under the root of fsys,
// validates them as a set (ValidateLayoutSet) and compiles them. The error
// lists every error finding, by file; findings holds the warnings too.
func LoadLibrary(fsys fs.FS) (*Library, map[string][]wsvalidate.Finding, error) {
	files := map[string][]byte{}
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(name), LayoutSuffix) {
			return nil
		}
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		files[name] = b
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("reading layouts: %w", err)
	}
	findings := ValidateLayoutSet(files)
	var msgs []string
	for _, name := range sortedKeys(findings) {
		for _, f := range wsvalidate.ErrorsOnly(findings[name]) {
			msgs = append(msgs, fmt.Sprintf("%s%s: %s", name, f.Path, f.Message))
		}
	}
	if len(msgs) > 0 {
		return nil, findings, errors.New("invalid layouts:\n  " + strings.Join(msgs, "\n  "))
	}
	lib := &Library{}
	for _, name := range sortedKeys(files) {
		p, _ := NewParser(files[name])
		lib.parsers = append(lib.parsers, p)
		lib.names = append(lib.names, name)
	}
	return lib, findings, nil
}

// Layouts returns the version keys of the library's layouts, sorted.
func (lib *Library) Layouts() []string {
	keys := make([]string, len(lib.parsers))
	for i, p := range lib.parsers {
		keys[i] = p.layout.Key()
	}
	sort.Strings(keys)
	return keys
}

// selectLayout returns the one layout whose envelope and identity the start
// of a file matches.
func (lib *Library) selectLayout(prefix []byte) (*Parser, error) {
	var found []*Parser
	for _, p := range lib.parsers {
		seps, err := detectSeparators(p.layout, prefix)
		if err != nil {
			continue
		}
		if p.identifies(prefix, seps) {
			found = append(found, p)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return nil, fmt.Errorf("no layout of %v matches the file's envelope, transaction and version", lib.Layouts())
	}
	keys := make([]string, len(found))
	for i, p := range found {
		keys[i] = p.layout.Key()
	}
	return nil, fmt.Errorf("layouts %v all match the file", keys)
}

// identifies reports whether the first transaction and version the prefix
// carries are the layout's.
func (p *Parser) identifies(prefix []byte, seps Separators) bool {
	id := p.layout.Identity
	got := map[string]string{}
	for _, seg := range bytes.Split(prefix, []byte{seps.Segment}) {
		fields := strings.Split(strings.Trim(string(seg), "\r\n"), string(seps.Element))
		for _, at := range []struct {
			what string
			ref  ElementRef
		}{{"transaction", id.TransactionAt}, {"version", id.VersionAt}} {
			if _, done := got[at.what]; !done && fields[0] == at.ref.Segment && at.ref.Element < len(fields) {
				got[at.what] = strings.TrimSpace(fields[at.ref.Element])
			}
		}
	}
	return got["transaction"] == id.Transaction && got["version"] == id.Version
}

// selectPeek is how much of a file is read to select its layout.
const selectPeek = 64 * 1024

// Parse selects the file's layout and parses it with that layout. A file no
// layout matches is rejected, with a report saying so.
func (lib *Library) Parse(in io.Reader, sink Sink) (*Report, error) {
	return lib.parseWith(in, func(*Parser) Sink { return sink }, sink)
}

// ParseInto is Parse writing the records into dir, with a DirSink for the
// selected layout.
func (lib *Library) ParseInto(in io.Reader, dir string) (*Report, error) {
	return lib.parseWith(in, func(p *Parser) Sink { return NewDirSink(dir, p) }, nil)
}

// parseWith selects the layout, then makes the sink for it. fixed, when set,
// is the sink, discarded when no layout is selected.
func (lib *Library) parseWith(in io.Reader, sinkFor func(*Parser) Sink, fixed Sink) (*Report, error) {
	discard := func() error {
		if fixed != nil {
			return fixed.Discard()
		}
		return nil
	}
	br := bufio.NewReaderSize(in, selectPeek)
	if err := skipPreamble(br); err != nil {
		_ = discard()
		return nil, err
	}
	prefix, err := br.Peek(selectPeek)
	if err != nil && err != io.EOF && err != bufio.ErrBufferFull {
		_ = discard()
		return nil, err
	}
	p, serr := lib.selectLayout(prefix)
	if serr != nil {
		rep := &Report{FaultCount: 1, Faults: []Fault{{Kind: FaultLayout, Message: serr.Error()}}}
		newTally().fill(rep, nil)
		return rep, discard()
	}
	return p.Parse(br, sinkFor(p))
}

// ValidateInWorkspace is the save-time table's row for LayoutSuffix in
// jets/datatable: it refuses the file, because a layout is a file of the
// deployment and never of a workspace. The pre-processor reads its layouts
// from the directory the deployment installs them in, so a layout saved into
// a workspace would be read by nothing, and the save would look like a change
// that was made. It runs ValidateLayout as well, so the answer also says what
// the layout's own checks find.
func ValidateInWorkspace(content string) []wsvalidate.Finding {
	return append([]wsvalidate.Finding{{
		Severity: wsvalidate.Error,
		Code:     "layout_in_workspace",
		Message: "a segmented EDI layout is installed with the deployment, in the layouts directory the " +
			"pre-processor reads, and is never saved into a workspace; check it with the edi_layout command",
	}}, ValidateLayout([]byte(content))...)
}
