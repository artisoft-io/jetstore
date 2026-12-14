package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"github.com/artisoft-io/jetstore/jets/utils"

	"github.com/artisoft-io/jetstore/jets/workspace"
)

// Utility to invoke compute_pipes.CompileWorkspace to compile a workspace

// Command Line Arguments
// --------------------------------------------------------------------------------------
var ws = flag.String("w", "", "workspace prefix (eg: jets_ws, required)")
var version = flag.String("v", "", "workspace version (eg: 1768785867275, required)")

// The image build's (dockerfiles/Dockerfile.compile_ws): build the reference
// database there, from the reference tables the workspace declares
// ($database = "reference"; jets/workspace/reference_db.go). A workspace
// declaring none writes no file. Absent, the compile builds no reference
// database and reads none of those tables' files.
var referenceDb = flag.String("reference_db", "", "path of the reference database to build (eg: /jets_reference/reference.db, the image build's)")

// The image build's too: list the files whose rows only the reference database
// holds, one workspace-relative path a line, so that the compute-pipes images
// leave them out (dockerfiles/Dockerfile.cpipes_ws and
// Dockerfile.cpipes_native_lambda_ws). Written empty when no reference
// database is built.
var referenceSources = flag.String("reference_sources", "", "path of the list of the reference tables' source files to write (eg: /jets_build/reference_sources.txt, the image build's)")

// A local compile check only: compile the rules without validating the
// workspace's user_flows/ and table_configs/ (jets/workspace/asset_validation.go),
// for a workstation that has not built the validator. Off by default, and the
// image build never passes it: the image carries the validator, and a compile
// that skipped it says so in its log.
var skipAssetValidation = flag.Bool("skip_asset_validation", false,
	"compile without validating user_flows/ and table_configs/, for a local compile check only (never in an image build)")

const skipReason = "compile_workspace -skip_asset_validation: a local compile check"

func main() {
	utils.UseJetStoreLogger()
	flag.Parse()
	if *ws == "" {
		log.Panic("Must provide -w workspace")
	}
	if *version == "" {
		log.Panic("Must provide -v version")
	}
	// Call the compile workspace function
	var opts []workspace.CompileOption
	if *referenceDb != "" {
		opts = append(opts, workspace.BuildReferenceDb(*referenceDb))
	}
	if *referenceSources != "" {
		opts = append(opts, workspace.WriteReferenceSources(*referenceSources))
	}
	if *skipAssetValidation {
		opts = append(opts, workspace.SkipAssetValidation(skipReason))
	} else if exe, err := os.Executable(); err == nil {
		if err = validatorMissing(exe, os.Getenv(workspace.ValidatorScriptEnvVar)); err != nil {
			fail(err)
		}
	}
	_, err := workspace.CompileWorkspace(nil, *ws, *version, opts...)
	if err != nil {
		fail(err)
	}
}

// fail reports err on stderr and exits non-zero. A refused compile is an error
// to read, not a stack trace.
func fail(err error) {
	fmt.Fprintf(os.Stderr, "compile_workspace: %v\n", err)
	os.Exit(1)
}

// validatorMissing is the refusal of a compile that could not validate the
// workspace's documents because the validator is in neither place the compile
// looks for it: JETS_WORKSPACE_VALIDATOR, envScript here, is unset and
// jets_validate_workspace.mjs is not beside the executable exe. It is the case
// of locateValidatorScript (jets/workspace/asset_validation.go) that a
// workstation meets, said before the compile starts; a JETS_WORKSPACE_VALIDATOR
// naming a missing file is left to the compile, whose error names it.
func validatorMissing(exe, envScript string) error {
	if envScript != "" {
		return nil
	}
	beside := filepath.Join(filepath.Dir(exe), workspace.ValidatorScriptName)
	if _, err := os.Stat(beside); !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return fmt.Errorf("cannot validate the workspace's user_flows/ and table_configs/: %s is not beside %s and %s is not set; "+
		"build it with `npm run build:validator` in jetsclient_ide and set %s to its path, "+
		"or pass -skip_asset_validation for a local compile check",
		workspace.ValidatorScriptName, exe, workspace.ValidatorScriptEnvVar, workspace.ValidatorScriptEnvVar)
}
