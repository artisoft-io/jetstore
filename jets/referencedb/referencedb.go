// Package referencedb says where a deployment's reference database is and how
// it is opened. It imports nothing of JetStore, so the compile that builds the
// file (jets/workspace), the pipelines that read it (sqlite_lookup,
// jets/compute_pipes) and the rule engine (jets/rete, which reads the same
// environment variable and default in C++) agree on one path.
//
// **The reference database is a file of the image, not of the workspace.** It
// holds the rows of the lookup tables a workspace declares with
// `$database = "reference"`: tables too large to package into lookup.db, which
// every compile rebuilds and which is synchronised through the JetStore
// database to every node, and which each node would otherwise load whole
// (a large licensed code set, such as a table of procedure-pair edits).
// It is built once, at the image build (`compile_workspace -reference_db`,
// called by dockerfiles/Dockerfile.compile_ws), at DefaultPath, outside the
// workspace tree, so it is never copied to a node's working directory, never
// archived into workspace.tgz and never uploaded to the database. Every reader
// opens it in place, read-only and immutable (URI).
package referencedb

import (
	"os"
	"strings"
)

// EnvVar overrides DefaultPath, for a workstation or a test. A deployed image
// sets nothing: its file is at DefaultPath.
const EnvVar = "JETS_REFERENCE_DB"

// DefaultPath is where Dockerfile.compile_ws builds the file and where the
// runtime images (Dockerfile.cpipes_ws, Dockerfile.cpipes_native_lambda_ws,
// Dockerfile.ui_service_ws) copy it. The C++ engine's default is the same
// literal (jets/rete/lookup_sql_helper.h, reference_db_path).
const DefaultPath = "/jets_reference/reference.db"

// Path is the reference database's path: EnvVar when set, else DefaultPath.
func Path() string {
	if p := os.Getenv(EnvVar); p != "" {
		return p
	}
	return DefaultPath
}

// URI is the SQLite URI opening path read-only and immutable: SQLite then
// takes no lock and never looks for a journal, which is right for a file on a
// read-only image layer that nothing writes while it is read. The path is
// percent-encoded where URI syntax would otherwise read it ('%', '?', '#').
func URI(path string) string {
	r := strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23")
	return "file:" + r.Replace(path) + "?mode=ro&immutable=1"
}
