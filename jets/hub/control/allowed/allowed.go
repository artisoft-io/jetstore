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
// The package imports nothing of JetStore but wsvalidate and jets/runbook, so
// the workspace save path's validator table
// (jets/datatable/workspace_file_validators.go) can check the file with the
// decoder the poll uses (jets/hub/control).
//
// # Saved against the workspace
//
// The save also reads the runbooks the list names (InWorkspace). A name with no
// runbooks/<name>.rb.json is refused: a hub's request for it would be refused
// as unknown_runbook. And each step that needs more than the hub control role
// holds (BeyondRole) and does not wait for a person's confirmation is a
// warning: today the role does not hold what it needs, so the step is refused
// when it runs and the run pauses for a person, but it would run unattended,
// with nobody to accept it, if the role were given more.
package allowed

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/artisoft-io/jetstore/jets/runbook"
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

// BeyondRole is, for each step type that needs a capability the hub control
// role (runbook_execute and jetstore_read, jets/hub/control's
// serviceCapabilities) does not hold, the capability it needs when it runs: the
// executor's runbookStepCapability (jets/datatable/runbook_executor.go), which
// a test there holds this map to.
var BeyondRole = map[runbook.StepType]string{
	runbook.StepDDL:            "workspace_ide",
	runbook.StepCompile:        "workspace_ide",
	runbook.StepStartPending:   "run_pipelines",
	runbook.StepStartPipeline:  "run_pipelines",
	runbook.StepPutSchemaEvent: "run_pipelines",
}

// InWorkspace is the save path's check of the list against the workspace it is
// saved into, whose root is workspace: a named runbook that does not exist is
// refused, and each of a named runbook's steps that would run unattended if the
// hub control role were widened is a warning. A runbook file that does not
// decode is its own row's to refuse, and is passed over here.
func InWorkspace(_, content string, workspace fs.FS) []wsvalidate.Finding {
	l, err := Decode([]byte(content))
	if err != nil {
		return nil
	}
	var findings []wsvalidate.Finding
	for i, name := range l.Runbooks {
		ptr := fmt.Sprintf("/runbooks/%d", i)
		file := path.Join(runbook.Dir, name+runbook.FileSuffix)
		b, err := fs.ReadFile(workspace, file)
		if errors.Is(err, fs.ErrNotExist) {
			findings = append(findings, wsvalidate.Finding{Severity: wsvalidate.Error, Code: "hub_allowed_requests",
				Path: ptr, Message: fmt.Sprintf("%q names no runbook of this workspace: %s does not exist", name, file)})
			continue
		}
		if err != nil {
			findings = append(findings, wsvalidate.Finding{Severity: wsvalidate.Error, Code: "hub_allowed_requests",
				Path: ptr, Message: fmt.Sprintf("%q: %s cannot be read: %v", name, file, err)})
			continue
		}
		rb, _ := runbook.Decode(b)
		if rb == nil {
			continue
		}
		rb.Walk(func(s, _ *runbook.Step) bool {
			if c, ok := BeyondRole[s.Type]; ok && !s.ConfirmRequired() {
				findings = append(findings, wsvalidate.Finding{Severity: wsvalidate.Warning, Code: "hub_allowed_requests",
					Path: ptr, Message: unattended(name, s, c)})
			}
			return true
		})
	}
	return findings
}

func unattended(name string, s *runbook.Step, capability string) string {
	kind := string(s.Type)
	if s.Confirm != nil && !*s.Confirm {
		kind += ", confirm: false"
	}
	return strings.Join([]string{
		fmt.Sprintf("runbook %s, step %s (%s), does not wait for a person's confirmation.", name, s.ID, kind),
		fmt.Sprintf("A hub's request runs it as the hub control user, whose role does not hold %s, so it is refused and the run pauses for a person;", capability),
		fmt.Sprintf("it would run unattended if the hub_control role were given %s.", capability),
	}, " ")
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
