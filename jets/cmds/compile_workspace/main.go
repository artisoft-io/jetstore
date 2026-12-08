package main

import (
	"flag"
	"log"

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
	_, err := workspace.CompileWorkspace(nil, *ws, *version, opts...)
	if err != nil {
		log.Panic(err)
	}
}
