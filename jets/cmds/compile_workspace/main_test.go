package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/workspace"
)

// A compile whose validator is in neither place is refused before it starts,
// naming the script, the variable and the flag; one whose validator is beside
// the binary, or named by the variable, goes on.
func TestValidatorMissing(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "compile_workspace")

	err := validatorMissing(exe, "")
	if err == nil {
		t.Fatal("no validator, and no refusal")
	}
	for _, want := range []string{workspace.ValidatorScriptName, workspace.ValidatorScriptEnvVar, exe, "-skip_asset_validation"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %s: %v", want, err)
		}
	}
	if err := validatorMissing(exe, "/somewhere/"+workspace.ValidatorScriptName); err != nil {
		t.Errorf("the variable is set, and the compile was refused: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, workspace.ValidatorScriptName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validatorMissing(exe, ""); err != nil {
		t.Errorf("the validator is beside the binary, and the compile was refused: %v", err)
	}
}
