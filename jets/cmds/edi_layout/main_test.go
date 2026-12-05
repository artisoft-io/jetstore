package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fictional standard of jets/edi/segmented's tests.
const (
	layout = "../../edi/segmented/testdata/widget_notice.edilayout.json"
	sample = "../../edi/segmented/testdata/widget_notice.txt"
)

func runCmd(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestValidate(t *testing.T) {
	if code, out, _ := runCmd("validate", layout); code != 0 || !strings.Contains(out, "0 errors, 0 warnings") {
		t.Errorf("valid layout: %d\n%s", code, out)
	}
	b, err := os.ReadFile(layout)
	if err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(t.TempDir(), "bad.edilayout.json")
	broken := strings.Replace(string(b), `"name": "notice_number", "segment": "BEG", "element": 2`, `"name": "notice_number", "segment": "BEG", "element": 9`, 1)
	if err := os.WriteFile(bad, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCmd("validate", bad)
	if code != 1 || !strings.Contains(out, "error element_position /records/0/columns/3/element") {
		t.Errorf("invalid layout: %d\n%s", code, out)
	}
	if code, _, _ := runCmd("validate"); code != 2 {
		t.Errorf("no argument: %d", code)
	}
}

func TestParse(t *testing.T) {
	dir := t.TempDir()
	code, out, errOut := runCmd("parse", layout, sample, dir)
	if code != 0 {
		t.Fatalf("parse: %d\n%s%s", code, out, errOut)
	}
	for _, f := range []string{"notice.csv", "shipment.csv", "item.csv", "charge.csv", "control_report.json", "control_report.csv"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s not written", f)
		}
	}
	if !strings.Contains(out, "unmapped ZZZ in item: 1") || !strings.Contains(out, "record charge (WidgetCharge): 4") {
		t.Errorf("summary:\n%s", out)
	}

	// A rejected file writes the report only.
	b, _ := os.ReadFile(sample)
	bad := filepath.Join(t.TempDir(), "bad.txt")
	_ = os.WriteFile(bad, []byte(strings.Replace(string(b), "TXT|29|", "TXT|27|", 1)), 0o644)
	rejected := t.TempDir()
	code, out, _ = runCmd("parse", layout, bad, rejected)
	if code != 1 || !strings.Contains(out, "rejected") {
		t.Errorf("rejected file: %d\n%s", code, out)
	}
	entries, _ := os.ReadDir(rejected)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "control_report.csv,control_report.json" {
		t.Errorf("a rejected file wrote %v", names)
	}

	// A directory of layouts selects by version key.
	if code, out, _ := runCmd("parse", filepath.Dir(layout), sample, t.TempDir()); code != 0 {
		t.Errorf("parse with a directory: %d\n%s", code, out)
	}
}

// parse never mixes its output with what a directory already holds: a second
// run into the same directory is refused, and nothing in it changes.
func TestParseRefusesANonEmptyDirectory(t *testing.T) {
	dir := t.TempDir()
	if code, out, errOut := runCmd("parse", layout, sample, dir); code != 0 {
		t.Fatalf("first run: %d\n%s%s", code, out, errOut)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "control_report.json"))
	code, _, errOut := runCmd("parse", layout, sample, dir)
	if code != 2 || !strings.Contains(errOut, "is not empty") {
		t.Errorf("second run: %d\n%s", code, errOut)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "control_report.json")); !bytes.Equal(before, after) {
		t.Error("the refused run changed the control report")
	}
	// a directory holding anything else is refused too
	other := t.TempDir()
	_ = os.WriteFile(filepath.Join(other, "notes.txt"), []byte("x"), 0o644)
	if code, _, _ := runCmd("parse", layout, sample, other); code != 2 {
		t.Errorf("directory with another file: %d", code)
	}
	// and a new one is made
	if code, _, errOut := runCmd("parse", layout, sample, filepath.Join(t.TempDir(), "new")); code != 0 {
		t.Errorf("new directory: %d\n%s", code, errOut)
	}
}
