// Package allowed reads a spoke's list of the runbooks its hub may request:
// hub/allowed_requests.json in the active workspace.
//
//	{"runbooks": ["example_health_check", "weekly_counts"]}
//
// **The spoke decides.** A request for a runbook the list does not name is
// refused, as not_permitted, and so is every request when the workspace has no
// list: a stack runs nothing a hub asks for until its own workspace says it
// may. The list names runbooks of the workspace by their file name without
// .rb.json; what each step of one may do is still checked, as the hub control
// user, when it runs (jets/datatable/runbook_executor.go).
//
// The package imports nothing of JetStore but wsvalidate, so the workspace
// save path's validator table (jets/datatable/workspace_file_validators.go) can
// check the file with the decoder the poll uses (jets/hub/control).
package allowed

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

// FileName is the list's workspace-relative path.
const FileName = "hub/allowed_requests.json"

// maxBytes bounds the file the poll reads.
const maxBytes = 1 << 20

// namePattern is a runbook's name, as jets/runbook's validator requires it
// (namePattern, jets/runbook/validate.go).
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// List is the runbooks a hub may request.
type List struct {
	Runbooks []string `json:"runbooks"`
}

// Allows reports whether the list names the runbook.
func (l *List) Allows(runbook string) bool {
	if l == nil {
		return false
	}
	for _, r := range l.Runbooks {
		if r == runbook {
			return true
		}
	}
	return false
}

// Decode reads the list, refusing an unknown member, a name that is not a
// runbook's, and a name listed twice.
func Decode(content []byte) (*List, error) {
	d := json.NewDecoder(bytes.NewReader(content))
	d.DisallowUnknownFields()
	var l List
	if err := d.Decode(&l); err != nil {
		return nil, fmt.Errorf(`expected {"runbooks": ["<runbook name>", ...]}: %v`, err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New(`expected {"runbooks": ["<runbook name>", ...]}: text after the object`)
	}
	if l.Runbooks == nil {
		return nil, errors.New(`expected {"runbooks": ["<runbook name>", ...]}: runbooks is missing`)
	}
	seen := map[string]bool{}
	for i, r := range l.Runbooks {
		if !namePattern.MatchString(r) {
			return nil, fmt.Errorf("runbooks[%d], %q, is not a runbook name (lower-case letters, digits and underscores, starting with a letter)", i, r)
		}
		if seen[r] {
			return nil, fmt.Errorf("runbooks[%d], %q, is listed twice", i, r)
		}
		seen[r] = true
	}
	return &l, nil
}

// Validate is the save path's check of the file: what Decode refuses.
func Validate(content string) []wsvalidate.Finding {
	if _, err := Decode([]byte(content)); err != nil {
		return []wsvalidate.Finding{{Severity: wsvalidate.Error, Code: "hub_allowed_requests", Message: err.Error()}}
	}
	return nil
}

// Read reads the list from a workspace's root. A workspace with no list gives
// an empty one, which allows nothing; a list that does not decode is an error,
// and the poll refuses every request while it stands.
func Read(workspaceRoot string) (*List, error) {
	f, err := os.Open(filepath.Join(workspaceRoot, filepath.FromSlash(FileName)))
	if errors.Is(err, os.ErrNotExist) {
		return &List{Runbooks: []string{}}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxBytes {
		return nil, fmt.Errorf("%s is over %d bytes", FileName, maxBytes)
	}
	l, err := Decode(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", FileName, err)
	}
	return l, nil
}
