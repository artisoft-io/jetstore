package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"strings"
	"testing"
)

// The half of the write-path sweep that cannot live in jets/datatable.
//
// jets/datatable/write_capability_test.go asserts that every write *method* on
// the /dataTable dispatch gates before it acts. It cannot see two things:
//
//  1. **arms handled inline in DoDataTableAction**, which are not methods on
//     DataTableContext and so are in no watched map — resubmit_pipeline writes
//     to jetsapi.pipeline_execution_status and starts pipelines, and
//     fetch_file_from_stage reads an object out of the S3 stage;
//  2. **a new arm added to the switch**, which a watched map of function names
//     cannot notice at all. That is the failure mode named at the time: "a per-function
//     fix leaves the next one uncovered".
//
// So this file is organised around the *switch* rather than around a list of
// functions. Every case literal must be classified, and a case that is in none
// of the three maps fails the test.
//
// **Source-level, for the reason the two tests it joins are**: there is no
// reachable database here, so nothing can prove a 401 is returned. What is
// provable is that a check is written and that nothing acts ahead of it.

// delegatedActions are the arms whose whole body is a call to a method that
// carries its own gate. The value names the method, and the assertion is that
// the arm calls it; whether *that* method gates is
// jets/datatable/write_capability_test.go's and read_capability_test.go's.
var delegatedActions = map[string]string{
	"raw_query":                    "ExecRawQuery",
	"raw_query_tool":               "ExecRawQuery",
	"exec_ddl":                     "ExecDataManagementStatement",
	"raw_query_map":                "ExecRawQueryMap",
	"insert_raw_rows":              "InsertRawRows",
	"insert_rows":                  "InsertRows",
	"workspace_insert_rows":        "WorkspaceInsertRows",
	"workspace_query_structure":    "WorkspaceQueryStructure",
	"add_workspace_file":           "AddWorkspaceFile",
	"delete_workspace_files":       "DeleteWorkspaceFile",
	"get_workspace_document":       "GetWorkspaceDocument",
	"get_workspace_file_content":   "GetWorkspaceFileContent",
	"save_workspace_file_content":  "SaveWorkspaceFileContent",
	"check_workspace_files":        "CheckWorkspaceFiles",
	"add_workspace_files":          "AddWorkspaceFiles",
	"delete_workspace_changes":     "DeleteWorkspaceChanges",
	"delete_all_workspace_changes": "DeleteAllWorkspaceChanges",
	"workspace_read":               "DoWorkspaceReadAction",
	"save_workspace_client_config": "SaveWorkspaceClientConfig",
	"read":                         "DoReadAction",
	"preview_file":                 "DoPreviewFileAction",
	"drop_table":                   "DropTable",
}

// inlineGatedActions are the arms that do the work here rather than delegating,
// and so must ask for a capability here. The value is a substring the gate
// statement's source (sourceOf) has to contain.
var inlineGatedActions = map[string]string{
	// Reads an arbitrary path under JETS_s3_STAGE_PREFIX out of S3. The same
	// authority preview_file needs, and DoPreviewFileAction is the nearest
	// neighbour that already requires it.
	"fetch_file_from_stage": "CapabilityReadData",
	// Inserts a row into jetsapi.pipeline_execution_status and starts the pending
	// task. insert_rows on the same table resolves sqlInsertStmts, which requires
	// run_pipelines; this arm hand-writes the statement and resolves nothing, so
	// it has to name the capability. The two are tied by
	// TestResubmitPipelineUsesTheSameCapabilityAsItsInsert in jets/datatable.
	"resubmit_pipeline": "CapabilityRunPipelines",
	// Starts the pipeline executions already in 'pending' -- rows inserted by SQL,
	// which would otherwise wait for the next status update or the hourly sweep.
	// It starts pipelines exactly as
	// resubmit_pipeline does after its insert, so it asks for the same authority
	// (2026-11-05, the Pipeline Status screen's Check Pending button).
	"start_pending_tasks": "CapabilityRunPipelines",
	// Copies the selected sessions' runs into pending ones and starts nothing
	// (2026-11-12). It inserts what resubmit_pipeline inserts, so it asks
	// for the same authority; the work is a DataTableContext method, gated here.
	"resubmit_sessions_as_pending": "CapabilityRunPipelines",
	// Read the closure of the selected sessions, and queue it for deletion and
	// start the executor (added 2026-11-08). The work is a
	// method on DataTableContext that does not gate itself: the arm does, so the
	// capability and the runner's trigger are in one place.
	"preview_session_deletion": "CapabilityDeleteSession",
	"delete_sessions":          "CapabilityDeleteSession",
	// The Clients screen's Purge Client (2026-12-04): its preview, and the purge,
	// which queues the client's sessions, deletes its configuration and starts
	// the executor. The gate is client_config; that delete_session is read after
	// it, for a purge that deletes sessions, is
	// TestPurgeClientGatesTwiceAndStartsTheRunnerAfterIt's.
	"preview_client_purge": "CapabilityClientConfig",
	"purge_client":         "CapabilityClientConfig",
	// Purge Organization, the same two for one org of the client (2026-12-04).
	"preview_org_purge": "CapabilityClientConfig",
	"purge_org":         "CapabilityClientConfig",
	// And for one source configuration, the source configuration screen's Purge.
	"preview_source_config_purge": "CapabilityClientConfig",
	"purge_source_config":         "CapabilityClientConfig",
	// The scheduled purge's dry run, run in this process (2026-11-30, Session
	// Registry's Preview Purge). It writes nothing, but it reads every session
	// due for deletion and holds the dry run's row locks while it runs, so it
	// asks for the capability Delete asks for.
	"preview_purge": "CapabilityDeleteSession",
}

// ungatedActions are the arms that ask for nothing, with the reason. **A reason
// here is a claim somebody made, not a proof** — the point of the map is that
// adding an arm to it is a deliberate act with a sentence attached, rather than
// the default that ungated arms used to enjoy.
var ungatedActions = map[string]string{
	"refresh_token": "returns an empty result; the token round trip is authh's and " +
		"addToken's, and nothing is read or written",
	"get_workspace_uri": "returns four environment variables naming the deployed " +
		"workspace, touching no database and reading no request field; both UIs need " +
		"them to render, for every authenticated user",
}

// dataTableActionCount is how many actions the /dataTable dispatch has, measured
// rather than remembered:
//
//	python3 -c 'import re,sys; src=open("jets/apiserver/api_tables.go").read();
//	  start=src.index("switch dataTableAction.Action {");
//	  end=src.index("\n\tdefault:", start);
//	  print(len(re.findall(r"^\tcase \"[a-z_]+\":", src[start:end], re.M)))'
//
// It is pinned here because a document wanted to cite it and cited 21, from
// counting a grep output by eye. A number a test can hold should not be a number
// prose asserts.
const dataTableActionCount = 37

// apiserverEffectMarkers are the tells that an inline arm has reached the
// database or S3. Deliberately short and deliberately a lower bound; see the
// same note in jets/datatable/write_capability_test.go.
//
// They are matched against a statement's *source*, printed by go/printer
// (sourceOf), so a selector is written as it is in the code. **Until a later fix they
// were matched against ast.Fprint's dump**, which renders server.dbpool as two
// Ident nodes on separate lines: "server.dbpool" and "awsi." could never match,
// and the effect-order check was vacuous for the database and S3 halves of what
// it claims to check. A bare "dbpool" was no remedy either, because ast.Fprint
// follows an identifier's Obj.Decl into its declaration and so finds it in
// statements that do not use it. TestEveryEffectMarkerMatchesTheDispatch now
// fails if a marker matches nothing.
//
// The method markers are written as calls, so that ".DeleteSessions(" does not
// match datatable.CapabilityDeleteSession.
//
// "server.dbpool" and ".ReserveSessionId(" were markers here until 2026-12-20,
// when resubmit_pipeline's copy, the last inline arm to reach either, moved into
// datatable.ResubmitPipeline; that call is the marker now. They are
// apiserverWatchedEffectMarkers since.
var apiserverEffectMarkers = []string{
	"awsi.",
	".ResubmitPipeline(",
	".StartPendingTasks(",
	".PreviewSessionDeletion(",
	".DeleteSessions(",
	".runUserDeletions(",
	".previewPurge(",
}

// apiserverWatchedEffectMarkers are the effects no inline arm has today, watched
// for the arm that reaches one again: the database pool, as the server's or a
// DataTableContext's, and a session id reserved here. armOrder reads them as it
// reads apiserverEffectMarkers, so an arm that reaches the pool ahead of its gate
// fails TestInlineArmsGateBeforeTheyAct. They are exempt from
// TestEveryEffectMarkerMatchesTheDispatch, which would refuse a marker that
// matches nothing, and TestArmOrderSeesAnEffectAheadOfTheGate is what shows each
// is written as sourceOf prints it.
//
// When 2026-12-20 removed "server.dbpool" from apiserverEffectMarkers, because
// it matched nothing and that test refuses such a marker, an inline arm reaching
// the pool ahead of its gate went unseen; this list is what restores the check.
var apiserverWatchedEffectMarkers = []string{
	"server.dbpool",
	"ctx.Dbpool",
	".ReserveSessionId(",
}

// sourceOf prints node as Go source. The files are parsed without comments, so
// a comment naming a method is not mistaken for a call to it.
func sourceOf(t *testing.T, fset *token.FileSet, node any) string {
	t.Helper()
	var buf strings.Builder
	if err := printer.Fprint(&buf, fset, node); err != nil {
		t.Fatalf("printing a statement: %v", err)
	}
	return buf.String()
}

// armOrder returns the index of the first statement in body that checks a
// capability, the index of the first that reaches the database or S3, and the
// source of the gate statement. Either index is -1 when there is none.
func armOrder(t *testing.T, fset *token.FileSet, body []ast.Stmt) (gateAt, effectAt int, gateStmt string) {
	t.Helper()
	gateAt, effectAt = -1, -1
	for i, stmt := range body {
		src := sourceOf(t, fset, stmt)
		if gateAt < 0 && strings.Contains(src, "RequireCapability") {
			gateAt, gateStmt = i, src
		}
		if effectAt < 0 && effectMarkerIn(src) != "" {
			effectAt = i
		}
	}
	return gateAt, effectAt, gateStmt
}

// effectMarkerIn returns the first effect marker src contains, watched ones
// included, or "".
func effectMarkerIn(src string) string {
	for _, marker := range allEffectMarkers() {
		if strings.Contains(src, marker) {
			return marker
		}
	}
	return ""
}

// allEffectMarkers is apiserverEffectMarkers then apiserverWatchedEffectMarkers.
func allEffectMarkers() []string {
	return append(append([]string{}, apiserverEffectMarkers...), apiserverWatchedEffectMarkers...)
}

// dispatchClauses returns the case clauses of the switch inside
// DoDataTableAction, keyed by the action literal each names.
func dispatchClauses(t *testing.T) (map[string]*ast.CaseClause, *token.FileSet) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "api_tables.go", nil, 0)
	if err != nil {
		t.Fatalf("parsing api_tables.go: %v", err)
	}
	clauses := map[string]*ast.CaseClause{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "DoDataTableAction" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			clause, ok := n.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, expr := range clause.List {
				lit, ok := expr.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				clauses[strings.Trim(lit.Value, `"`)] = clause
			}
			return true
		})
	}
	if len(clauses) == 0 {
		t.Fatal("no case clauses found in DoDataTableAction; this test is stale")
	}
	return clauses, fset
}

// dispatchArms returns each arm of the switch inside DoDataTableAction as
// ast.Fprint renders its statements, keyed by the action literal each names.
func dispatchArms(t *testing.T) (map[string]string, *token.FileSet) {
	t.Helper()
	clauses, fset := dispatchClauses(t)
	arms := map[string]string{}
	for action, clause := range clauses {
		var buf strings.Builder
		for _, stmt := range clause.Body {
			ast.Fprint(&buf, fset, stmt, nil)
		}
		arms[action] = buf.String()
	}
	return arms, fset
}

// TestEveryDataTableActionIsClassified is the assertion asked for in place
// of a per-function fix. An action added to the dispatch and left out of all
// three maps fails here, whether it writes or not — deciding which map it goes
// in is the work, and this test is what makes somebody do it.
func TestEveryDataTableActionIsClassified(t *testing.T) {
	arms, _ := dispatchArms(t)

	for action := range arms {
		var in []string
		if _, ok := delegatedActions[action]; ok {
			in = append(in, "delegated")
		}
		if _, ok := inlineGatedActions[action]; ok {
			in = append(in, "inline-gated")
		}
		if _, ok := ungatedActions[action]; ok {
			in = append(in, "ungated")
		}
		switch len(in) {
		case 0:
			t.Errorf("the /dataTable dispatch has a %q action and nothing in this test "+
				"classifies it; say whether it delegates to a gated method, gates here, or "+
				"needs no capability and why", action)
		case 1:
		default:
			t.Errorf("%q is classified %v; it can be only one", action, in)
		}
	}

	for _, m := range []map[string]string{delegatedActions, inlineGatedActions, ungatedActions} {
		for action := range m {
			if _, ok := arms[action]; !ok {
				t.Errorf("%q is no longer an action of the /dataTable dispatch; this list is stale", action)
			}
		}
	}

	if len(arms) != dataTableActionCount {
		t.Errorf("the /dataTable dispatch has %d actions and dataTableActionCount says %d; "+
			"correct the constant, and any document citing it", len(arms), dataTableActionCount)
	}
}

// TestDelegatedActionsCallTheMethodTheyClaimTo keeps delegatedActions from
// becoming a list of assertions about code that has moved. It does not check the
// gate — that is the callee's package's job — it checks that the callee named
// here is the callee the arm actually has.
func TestDelegatedActionsCallTheMethodTheyClaimTo(t *testing.T) {
	arms, _ := dispatchArms(t)
	for action, method := range delegatedActions {
		body, ok := arms[action]
		if !ok {
			continue // reported by TestEveryDataTableActionIsClassified
		}
		if !strings.Contains(body, method) {
			t.Errorf("the %q arm no longer calls %s; whatever it calls now may not be gated",
				action, method)
		}
	}
}

// TestInlineArmsGateBeforeTheyAct is the finding this file was written for.
// resubmit_pipeline and fetch_file_from_stage are handled here rather than by a
// method, so no watched map of function names could see them, and neither asked
// for anything.
func TestInlineArmsGateBeforeTheyAct(t *testing.T) {
	clauses, fset := dispatchClauses(t)
	for action, want := range inlineGatedActions {
		clause, ok := clauses[action]
		if !ok {
			t.Errorf("no %q arm in DoDataTableAction; this list is stale", action)
			continue
		}
		gateAt, effectAt, gateStmt := armOrder(t, fset, clause.Body)
		if gateAt < 0 {
			t.Errorf("the %q arm checks no capability at all; every authenticated "+
				"caller of any role can reach what it does", action)
			continue
		}
		if effectAt >= 0 && effectAt < gateAt {
			t.Errorf("the %q arm reaches the database or S3 at statement %d and only "+
				"checks a capability at statement %d", action, effectAt, gateAt)
		}
		if !strings.Contains(gateStmt, want) {
			t.Errorf("the %q arm gates on something other than %s", action, want)
		}
	}
}

// TestEveryEffectMarkerMatchesTheDispatch is the guard against the check
// above going vacuous again: a marker that matches no statement of any
// inline-gated arm is either misspelt for the renderer, which is what
// "server.dbpool" and "awsi." were under ast.Fprint, or names an effect no arm
// has any more.
func TestEveryEffectMarkerMatchesTheDispatch(t *testing.T) {
	clauses, fset := dispatchClauses(t)
	for _, marker := range apiserverEffectMarkers {
		found := false
		for action := range inlineGatedActions {
			clause, ok := clauses[action]
			if !ok {
				continue // reported by TestInlineArmsGateBeforeTheyAct
			}
			for _, stmt := range clause.Body {
				if strings.Contains(sourceOf(t, fset, stmt), marker) {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("the effect marker %q matches no statement of an inline-gated arm; "+
				"the order check is vacuous for it", marker)
		}
	}
}

// TestArmOrderSeesAnEffectAheadOfTheGate mis-orders an arm on purpose, once per
// marker, and asserts armOrder reports the effect first. It is the evidence that
// TestInlineArmsGateBeforeTheyAct can fail.
func TestArmOrderSeesAnEffectAheadOfTheGate(t *testing.T) {
	effects := map[string]string{
		"awsi.":                    `obj, err := awsi.DownloadBufFromS3(path)`,
		".ResubmitPipeline(":       `results, code, err = ctx.ResubmitPipeline(sid, user, ws)`,
		".StartPendingTasks(":      `err = ctx.StartPendingTasks()`,
		".PreviewSessionDeletion(": `results, code, err = ctx.PreviewSessionDeletion(&a)`,
		".DeleteSessions(":         `results, code, err = ctx.DeleteSessions(&a, user)`,
		".runUserDeletions(":       `server.runUserDeletions()`,
		".previewPurge(":           `results, code, err = server.previewPurge(r.Context(), user)`,
		// The watched markers, which no arm has today.
		"server.dbpool":      `rows, err := server.dbpool.Query(r.Context(), stmt)`,
		"ctx.Dbpool":         `_, err = ctx.Dbpool.Exec(r.Context(), stmt)`,
		".ReserveSessionId(": `sid, err := datatable.ReserveSessionId(ctx.Dbpool)`,
	}
	for _, marker := range allEffectMarkers() {
		effect, ok := effects[marker]
		if !ok {
			t.Errorf("no mis-ordered example for the effect marker %q; add one", marker)
			continue
		}
		src := "package p\nfunc f() {\n\t" + effect + "\n" +
			"\tif code, err = ctx.RequireCapability(datatable.CapabilityDeleteSession, token); err != nil {\n\t\treturn\n\t}\n}\n"
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "misordered.go", src, 0)
		if err != nil {
			t.Fatalf("parsing the example for %q: %v", marker, err)
		}
		body := file.Decls[0].(*ast.FuncDecl).Body.List
		gateAt, effectAt, _ := armOrder(t, fset, body)
		if gateAt != 1 || effectAt != 0 {
			t.Errorf("with %q ahead of the gate, armOrder reports the effect at %d and the gate "+
				"at %d; want 0 and 1", marker, effectAt, gateAt)
		}
	}
}

// TestStartPendingTasksArmOnlyStartsPendingTasks pins the scope of the arm the
// Pipeline Status screen's Check Pending button posts to (2026-11-05). Its gate
// is TestInlineArmsGateBeforeTheyAct's; what this adds is that the arm starts
// what is already pending and writes nothing of its own -- no session id
// reserved, no row inserted -- so it cannot become a second resubmit_pipeline
// without this test being edited.
func TestStartPendingTasksArmOnlyStartsPendingTasks(t *testing.T) {
	clauses, fset := dispatchClauses(t)
	clause, ok := clauses["start_pending_tasks"]
	if !ok {
		t.Fatal("no start_pending_tasks arm in DoDataTableAction; this test is stale")
	}
	// Source rather than ast.Fprint's dump, so that "server.dbpool" can match.
	var body strings.Builder
	for _, stmt := range clause.Body {
		body.WriteString(sourceOf(t, fset, stmt))
		body.WriteString("\n")
	}
	if !strings.Contains(body.String(), ".StartPendingTasks(") {
		t.Error("the start_pending_tasks arm no longer calls StartPendingTasks")
	}
	for _, forbidden := range []string{"ReserveSessionId", "server.dbpool", "INSERT", "UPDATE"} {
		if strings.Contains(body.String(), forbidden) {
			t.Errorf("the start_pending_tasks arm reaches %s; it is meant to start pending "+
				"tasks and nothing else", forbidden)
		}
	}
}

// TestPurgeDataAuthorizesBeforeItDispatches pins the gate on /purgeData.
//
// **The gate belongs at the entry point and that is not a convenience.**
// ResetDomainTables has two callers inside this package that are not HTTP
// requests at all — checkJetStoreSchema and checkDomainTablesVersion, both run at
// server start, before any user exists and with no token to check. A gate pushed
// down into the action would have to be bypassed by both, and a gate that its own
// package routinely bypasses is the next finding rather than a fix. Gating in
// DoPurgeDataAction leaves the startup path untouched and covers every arm the
// switch grows.
func TestPurgeDataAuthorizesBeforeItDispatches(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "api_purgedata.go", nil, 0)
	if err != nil {
		t.Fatalf("parsing api_purgedata.go: %v", err)
	}
	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		d, ok := decl.(*ast.FuncDecl)
		if ok && d.Name.Name == "DoPurgeDataAction" && d.Body != nil {
			fn = d
		}
	}
	if fn == nil {
		t.Fatal("no DoPurgeDataAction in api_purgedata.go; this test is stale")
	}

	gateAt, dispatchAt := -1, -1
	for i, stmt := range fn.Body.List {
		var buf strings.Builder
		ast.Fprint(&buf, fset, stmt, nil)
		rendered := buf.String()
		if gateAt < 0 && strings.Contains(rendered, "IsAdmin") {
			gateAt = i
		}
		if dispatchAt < 0 && (strings.Contains(rendered, "ResetDomainTables") ||
			strings.Contains(rendered, "RunWorkspaceBaseDbInit")) {
			dispatchAt = i
		}
	}
	if gateAt < 0 {
		t.Fatal("DoPurgeDataAction does not require the admin account; /purgeData drops every table named " +
			"in input_loader_status and truncates two registries for any authenticated caller")
	}
	if dispatchAt < 0 {
		t.Fatal("DoPurgeDataAction dispatches to neither action; this test is stale")
	}
	if gateAt > dispatchAt {
		t.Errorf("DoPurgeDataAction dispatches at statement %d and checks the capability at %d",
			dispatchAt, gateAt)
	}
}

// TestPurgeDataCapabilityIsSeeded follows TestAgentSupervisionCapabilityIsSeeded.
// A capability no role holds refuses everyone, which on this endpoint would look
// like a broken menu item rather than like a policy.
func TestPurgeDataCapabilityIsSeeded(t *testing.T) {
	sql, err := os.ReadFile("../jets_init_db.sql")
	if err != nil {
		t.Fatalf("reading jets_init_db.sql: %v", err)
	}
	if !strings.Contains(string(sql), fmt.Sprintf("'%s')", PurgeDataCapability)) {
		t.Errorf("jets_init_db.sql grants no role the %q capability", PurgeDataCapability)
	}
}

// TestPurgeDataRefusalIsIndistinguishableFromTheOtherEndpoints keeps the four
// capability gates in this package returning the same two messages, so that a
// caller cannot tell which endpoint refused it or why beyond the two states the
// others already reveal.
//
// **It asserts the status beside the message as of a later change, and that is a
// widening rather than a second test.** The two messages already separated "we
// cannot say who is asking" from "we know and the answer is no"; what they could
// not do was let a client act on the difference, so every client treated both as a
// dead session and signed the user out on a capability refusal. The pairing
// -- 401 with the first message, 403 with the second -- is what makes that
// distinction machine-readable.
//
// **Asserting the pair is the point.** A test on the wording alone would pass while
// one endpoint answered 403 and another 401 for the same refusal, which is the
// oracle this test exists to prevent, arriving through the status line instead of
// through the body.
func TestPurgeDataRefusalIsIndistinguishableFromTheOtherEndpoints(t *testing.T) {
	for _, name := range []string{"api_purgedata.go", "api_filekey.go", "api_infer_server.go", "api_agentic.go"} {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("reading %s: %v", name, err)
		}
		text := string(src)
		for _, want := range []struct{ status, message string }{
			{"http.StatusUnauthorized", `errors.New("error: unauthorized, cannot get user info")`},
			{"http.StatusForbidden", `errors.New("error: unauthorized, user do not have required capability")`},
		} {
			if !strings.Contains(text, want.message) {
				t.Errorf("%s does not return %s; the four gates in this package are supposed "+
					"to be byte-identical so they are not an oracle", name, want.message)
				continue
			}
			// The refusal is written as ERROR(w, <status>, <message>) across at most
			// two lines, so the status is the text between the ERROR( and the message.
			at := strings.Index(text, want.message)
			head := text[:at]
			open := strings.LastIndex(head, "ERROR(w, ")
			if open < 0 {
				t.Errorf("%s returns %s from something other than ERROR(w, …); this test "+
					"can no longer read the status it is paired with", name, want.message)
				continue
			}
			if !strings.Contains(head[open:], want.status) {
				t.Errorf("%s pairs %s with a status other than %s; the four gates must answer "+
					"the same status for the same refusal, or the status becomes the oracle "+
					"the message is not", name, want.message, want.status)
			}
		}
	}
}

// TestRegisterFileKeyAuthorizesBeforeItDispatches pins the gate on /registerFileKey.
//
// **The three handlers behind this endpoint each take a token and, until
// 2026-08-25, none of them read it.** The shape is the /purgeData one rather than a missing switch arm:
// the endpoint sat behind authh and used its token for the audit line alone.
//
// **The gate is asserted at the entry point on purpose.** Every one of the three
// actions is also reached in process, by callers that are not requests — the
// RegisterFileKeyV2 lambda calls RegisterFileKeys directly, RegisterSchemaEvent
// reaches it from three sites in jets/datatable/pipeline_execution.go, and
// SyncFileKeys delegates into it carrying whatever token it was given. So the
// function is mixed-population by construction and the switch is the only place
// where "this arrived over HTTP" is still known.
func TestRegisterFileKeyAuthorizesBeforeItDispatches(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "api_filekey.go", nil, 0)
	if err != nil {
		t.Fatalf("parsing api_filekey.go: %v", err)
	}
	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		d, ok := decl.(*ast.FuncDecl)
		if ok && d.Name.Name == "DoRegisterFileKeyAction" && d.Body != nil {
			fn = d
		}
	}
	if fn == nil {
		t.Fatal("no DoRegisterFileKeyAction in api_filekey.go; this test is stale")
	}

	gateAt, dispatchAt := -1, -1
	for i, stmt := range fn.Body.List {
		var buf strings.Builder
		ast.Fprint(&buf, fset, stmt, nil)
		rendered := buf.String()
		if gateAt < 0 && strings.Contains(rendered, "HasCapability") {
			gateAt = i
		}
		if dispatchAt < 0 && (strings.Contains(rendered, "RegisterFileKeys") ||
			strings.Contains(rendered, "SyncFileKeys") ||
			strings.Contains(rendered, "PutSchemaEventToS3")) {
			dispatchAt = i
		}
	}
	if gateAt < 0 {
		t.Fatal("DoRegisterFileKeyAction checks no capability; /registerFileKey registers a file key " +
			"and can start an automated load for any authenticated caller")
	}
	if dispatchAt >= 0 && gateAt > dispatchAt {
		t.Errorf("DoRegisterFileKeyAction dispatches at statement %d and gates at %d; "+
			"the gate must precede the work", dispatchAt, gateAt)
	}
}

// TestRegisterFileKeyCapabilityIsSeeded follows TestPurgeDataCapabilityIsSeeded.
//
// **It also pins the half of the decision that is easy to lose.**
// run_pipelines was chosen because system_role holds it, so the lambda would pass
// this gate if it ever stopped calling RegisterFileKeys in process. If a later
// edit narrows the capability to one system_role does not hold, that property
// goes silently; this asserts it.
func TestRegisterFileKeyCapabilityIsSeeded(t *testing.T) {
	sql, err := os.ReadFile("../jets_init_db.sql")
	if err != nil {
		t.Fatalf("reading jets_init_db.sql: %v", err)
	}
	text := string(sql)
	if !strings.Contains(text, fmt.Sprintf("'%s')", RegisterFileKeyCapability)) {
		t.Errorf("jets_init_db.sql grants no role the %q capability", RegisterFileKeyCapability)
	}
	if !strings.Contains(text, fmt.Sprintf("('system_role', '%s')", RegisterFileKeyCapability)) {
		t.Errorf("system_role no longer holds %q; the lambda would fail this gate if it "+
			"ever came through HTTP, which is why this capability was chosen",
			RegisterFileKeyCapability)
	}
}

// TestPurgeDataGatesOnAdminRatherThanCapability pins a decision settled 2026-08-25.
//
// **It pins a negative, which is the only way this decision stays made.**
// HasCapability returns true for the admin account unconditionally, so a gate on
// PurgeDataCapability would pass everyone this gate passes and more -- and would
// look, in a diff, like a tightening rather than the loosening it is. Asserting
// that the handler does not reach for HasCapability is what makes that
// substitution fail out loud.
//
// PurgeDataCapability itself is deliberately still declared and still asserted
// seeded by TestPurgeDataCapabilityIsSeeded: it records which authority this
// endpoint belongs to, which is the thing to restore if the project ever widens
// the gate back from a single account.
func TestPurgeDataGatesOnAdminRatherThanCapability(t *testing.T) {
	src, err := os.ReadFile("api_purgedata.go")
	if err != nil {
		t.Fatalf("reading api_purgedata.go: %v", err)
	}
	text := string(src)
	if !strings.Contains(text, "!jetsUser.IsAdmin()") {
		t.Error("DoPurgeDataAction no longer gates on IsAdmin; it was settled that " +
			"/purgeData requires the admin account, not a capability")
	}
	if strings.Contains(text, "HasCapability(PurgeDataCapability)") {
		t.Error("DoPurgeDataAction gates on PurgeDataCapability again; HasCapability is true for " +
			"admin unconditionally, so this widens the gate rather than narrowing it")
	}
}

// TestDeleteSessionsStartsTheRunnerOnlyAfterItQueued pins the order of the
// delete_sessions arm: the capability, then DeleteSessions, then the runner, and
// the runner only when DeleteSessions succeeded. A runner started ahead of the
// queue would find nothing to do; one started on a refusal would run the
// executor for a caller who may not delete.
func TestDeleteSessionsStartsTheRunnerOnlyAfterItQueued(t *testing.T) {
	arms, _ := dispatchArms(t)
	body, ok := arms["delete_sessions"]
	if !ok {
		t.Fatal("no delete_sessions arm in DoDataTableAction; this test is stale")
	}
	gate := strings.Index(body, "CapabilityDeleteSession")
	queue := strings.Index(body, `"DeleteSessions"`)
	runner := strings.Index(body, `"runUserDeletions"`)
	if gate < 0 || queue < 0 || runner < 0 || !(gate < queue && queue < runner) {
		t.Errorf("the delete_sessions arm gates at %d, queues at %d and starts the runner at %d; "+
			"want all three, in that order", gate, queue, runner)
	}
	// The runner sits under "if err == nil": the rendering of that condition
	// comes between the queue and the runner.
	if cond := strings.Index(body[queue:], `Name: "nil"`); cond < 0 || queue+cond > runner {
		t.Error("the delete_sessions arm starts the runner without checking DeleteSessions' error")
	}
}

// TestPurgeClientGatesTwiceAndStartsTheRunnerAfterIt pins the two Purge Client
// arms, the two Purge Organization arms and the source configuration's two
// (2026-12-04): each asks for client_config and then reads whether the user
// holds delete_session before it calls its method, which needs it only when the
// purge deletes sessions, and each purge starts the runner after its method and only when it succeeded, as
// delete_sessions does.
func TestPurgeClientGatesTwiceAndStartsTheRunnerAfterIt(t *testing.T) {
	arms, _ := dispatchArms(t)
	for action, method := range map[string]string{
		"preview_client_purge":        `"PreviewClientPurge"`,
		"purge_client":                `"PurgeClient"`,
		"preview_org_purge":           `"PreviewOrgPurge"`,
		"purge_org":                   `"PurgeOrg"`,
		"preview_source_config_purge": `"PreviewSourceConfigPurge"`,
		"purge_source_config":         `"PurgeSourceConfig"`,
	} {
		body, ok := arms[action]
		if !ok {
			t.Fatalf("no %s arm in DoDataTableAction; this test is stale", action)
		}
		config := strings.Index(body, "CapabilityClientConfig")
		session := strings.Index(body, "CapabilityDeleteSession")
		call := strings.Index(body, method)
		if config < 0 || session < 0 || call < 0 || !(config < session && session < call) {
			t.Errorf("the %s arm asks for client_config at %d and delete_session at %d and calls %s at %d; "+
				"want all three, in that order", action, config, session, method, call)
		}
		runner := strings.Index(body, `"runUserDeletions"`)
		if strings.HasPrefix(action, "preview_") {
			if runner >= 0 {
				t.Errorf("the %s arm starts the runner; a preview queues nothing", action)
			}
			continue
		}
		if runner < 0 || runner < call {
			t.Errorf("the %s arm starts the runner at %d and calls %s at %d", action, runner, method, call)
		} else if cond := strings.Index(body[call:], `Name: "nil"`); cond < 0 || call+cond > runner {
			t.Errorf("the %s arm starts the runner without checking %s's error", action, method)
		}
	}
}
