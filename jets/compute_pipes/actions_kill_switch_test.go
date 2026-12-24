package compute_pipes

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/lambdacontext"
)

// onLambda is the context of a Lambda invocation, as the runtime hands it to
// the handler.
var onLambda = lambdacontext.NewContext(context.Background(), &lambdacontext.LambdaContext{})

// The kill switch's half of a run that a node stopped: once
// cluster_config.kill_switch_min has passed since the node's invocation
// started, the reader returns ErrKillSwitch itself, unwrapped, which is what
// ProcessFilesAndReportStatus compares to record the node "interrupted" before
// it returns the error and the worker fails. The status update's half is in
// jets/datatable (TestAKillSwitchedRunIsFailedAndSaysWhy).
func TestTheKillSwitchStopsTheReader(t *testing.T) {
	for _, c := range []struct {
		name    string
		minutes int
		started time.Duration // how long ago the node's invocation started
		wantErr error
	}{
		{"unset", 0, 2 * time.Hour, nil},
		{"not reached", 60, time.Minute, nil},
		{"reached", 1, 2 * time.Minute, ErrKillSwitch},
	} {
		t.Run(c.name, func(t *testing.T) {
			reader, columns, size := dataSet411()
			cpCtx := killSwitchTestContext(columns)
			cpCtx.CpConfig.ClusterConfig.KillSwitchMin = c.minutes
			cpCtx.killSwitch = newKillSwitch(onLambda, time.Now().Add(-c.started), c.minutes)

			computePipesInputCh := make(chan []any, 50)
			_, _, err := cpCtx.ReadCsvFile(
				&FileName{InFileKeyInfo: FileKeyInfo{key: "file/key", size: size}},
				reader, nil, nil, computePipesInputCh, nil)
			close(computePipesInputCh)
			if err != c.wantErr {
				t.Fatalf("got err %v, want %v", err, c.wantErr)
			}
		})
	}
	// The text is what the run's failure details carry, so it says what
	// happened and keeps the name a reader of older logs searches for.
	if msg := ErrKillSwitch.Error(); !strings.HasPrefix(msg, "ErrKillSwitch") ||
		!strings.Contains(msg, "kill_switch_min") {
		t.Errorf("ErrKillSwitch reads %q", msg)
	}
}

// The setting reaches the node. A node reads the config the start step wrote
// to cpipes_execution_status, which is the literal in the two start files and
// nothing else, and kill_switch_min was in neither from the day the kill switch
// was written: every node read 0 and no reader ever checked the time. So the
// first half is structural, both literals assign it, and the second follows
// the setting through what the node does with it: the json round trip, and a
// reader that stops on the decoded value.
func TestTheNodeConfigCarriesTheKillSwitch(t *testing.T) {
	for _, file := range []string{"actions_start_sharding_cp.go", "actions_start_reducing_cp.go"} {
		if !clusterSpecLiteralFields(t, file)["KillSwitchMin"] {
			t.Errorf("%s does not give the node KillSwitchMin: cluster_config.kill_switch_min "+
				"would reach no reader and the node would run into the Lambda timeout", file)
		}
	}

	atStartup := &ComputePipesConfig{ClusterConfig: &ClusterSpec{KillSwitchMin: 1}}
	wire, err := json.Marshal(atStartup)
	if err != nil {
		t.Fatal(err)
	}
	wireJson := string(wire)
	atNode, err := UnmarshalComputePipesConfig(&wireJson)
	if err != nil {
		t.Fatalf("the node cannot read back the config it was handed: %v", err)
	}
	if atNode.ClusterConfig.KillSwitchMin != 1 {
		t.Fatalf("the node sees kill_switch_min %d, want 1: %s", atNode.ClusterConfig.KillSwitchMin, wire)
	}

	reader, columns, size := dataSet411()
	cpCtx := killSwitchTestContext(columns)
	cpCtx.CpConfig.ClusterConfig = atNode.ClusterConfig
	cpCtx.killSwitch = newKillSwitch(onLambda, time.Now().Add(-2*time.Minute),
		cpCtx.CpConfig.ClusterConfig.KillSwitchMin)
	ch := make(chan []any, 50)
	_, _, err = cpCtx.ReadCsvFile(&FileName{InFileKeyInfo: FileKeyInfo{key: "file/key", size: size}},
		reader, nil, nil, ch, nil)
	close(ch)
	if err != ErrKillSwitch {
		t.Fatalf("a node two minutes into a one-minute kill switch read on: err %v", err)
	}
}

// Measured from the invocation, not from the process. A Lambda container runs
// its handler once per invocation in one process, so a time taken when the
// process started is the first invocation's: the second invocation of a warm
// container, an hour later, would have stopped on its first row. Each
// invocation computes its own limit from its own start.
func TestTheKillSwitchMeasuresFromTheInvocation(t *testing.T) {
	firstInvocation := time.Now().Add(-time.Hour) // the container's cold start
	thisInvocation := time.Now()

	if got := newKillSwitch(onLambda, firstInvocation, 13).at; !got.Equal(firstInvocation.Add(13 * time.Minute)) {
		t.Errorf("the kill switch is at %v, want 13 minutes after the start it was given", got)
	}

	reader, columns, size := dataSet411()
	cpCtx := killSwitchTestContext(columns)
	cpCtx.CpConfig.ClusterConfig.KillSwitchMin = 13
	cpCtx.killSwitch = newKillSwitch(onLambda, thisInvocation, 13)
	ch := make(chan []any, 50)
	_, _, err := cpCtx.ReadCsvFile(&FileName{InFileKeyInfo: FileKeyInfo{key: "file/key", size: size}},
		reader, nil, nil, ch, nil)
	close(ch)
	if err != nil {
		t.Fatalf("an invocation that just started stopped reading: %v", err)
	}

	// And CoordinateComputePipes takes that start itself, once per call, and
	// hands it to the kill switch with the invocation's context: the limit is
	// computed from a local of the function, not a package variable.
	if !functionTakesItsOwnStart(t, "actions_coordinate_cp.go", "CoordinateComputePipes", "nodeStart") {
		t.Error("CoordinateComputePipes does not take the start of its invocation as nodeStart := time.Now()")
	}
	if !functionCalls(t, "actions_coordinate_cp.go", "CoordinateComputePipes", "newKillSwitch", "ctx", "nodeStart") {
		t.Error("CoordinateComputePipes does not build its kill switch as newKillSwitch(ctx, nodeStart, ...)")
	}
}

// The ECS task has no Lambda timeout to stay under, and a step is put on it
// because it may run longer than a Lambda can: its context is not a Lambda's
// (cpipes_native_server passes context.Background()).
func TestTheECSTaskHasNoKillSwitch(t *testing.T) {
	anHourAgo := time.Now().Add(-time.Hour)
	if k := newKillSwitch(context.Background(), anHourAgo, 1); k.reached(time.Now()) {
		t.Errorf("a node outside a Lambda stops at %v", k.at)
	}
	if k := newKillSwitch(onLambda, anHourAgo, 0); k.reached(time.Now()) {
		t.Errorf("kill_switch_min 0 stops the node at %v", k.at)
	}
	if k := newKillSwitch(onLambda, anHourAgo, 1); !k.reached(time.Now()) {
		t.Errorf("a Lambda node an hour into a one-minute kill switch reads on (at %v)", k.at)
	}
	if (&ComputePipesContext{}).killSwitch.reached(time.Now()) {
		t.Error("a context with no kill switch reports it reached")
	}
}

// A merge channel's reader honours the kill switch, and its error is the
// node's. Until 2026-11-28 loadMergeInput dropped every error its reader
// returned, so a merge channel that stopped reading simply stopped feeding the
// node.
func TestTheKillSwitchStopsAMergeChannel(t *testing.T) {
	_, columns, _ := dataSet411()
	cpCtx := killSwitchTestContext(columns)
	cpCtx.CpipesMode = "reducing"
	cpCtx.CpConfig.CommonRuntimeArgs.CpipesMode = "reducing"
	cpCtx.CpConfig.Channels = []ChannelSpec{{Name: "merge_in", Columns: columns}}
	cpCtx.ChResults = &ChannelResults{LoadFromS3FilesResultCh: make(chan LoadFromS3FilesResult, 10)}
	cpCtx.killSwitch = killSwitch{at: time.Now().Add(-time.Second)}

	path := filepath.Join(t.TempDir(), "part0001.csv")
	if err := os.WriteFile(path, []byte("col1,col2,col3,col4\na,b,c,d\ne,f,g,h\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileNamesCh := make(chan FileName, 1)
	fileNamesCh <- FileName{LocalFileName: path, InFileKeyInfo: FileKeyInfo{key: "stage/part0001.csv"}}
	close(fileNamesCh)

	ch := make(chan []any, 50)
	mergeChannel := &InputChannelConfig{Name: "merge_in", Type: "stage",
		FileConfig: FileConfig{Format: "csv", Compression: "none"}}
	if err := cpCtx.loadMergeInput(ch, mergeChannel, fileNamesCh); err != ErrKillSwitch {
		t.Fatalf("loadMergeInput returned %v, want ErrKillSwitch", err)
	}
	close(cpCtx.ChResults.LoadFromS3FilesResultCh)
	var reported error
	for r := range cpCtx.ChResults.LoadFromS3FilesResultCh {
		if r.Err != nil {
			reported = r.Err
		}
	}
	if reported != ErrKillSwitch {
		t.Errorf("the merge channel reported %v to the node, want ErrKillSwitch", reported)
	}
}

// A generator input reads no file, and stops all the same.
func TestTheKillSwitchStopsAGenerator(t *testing.T) {
	_, columns, _ := dataSet411()
	cpCtx := killSwitchTestContext(columns)
	cpCtx.ChResults = &ChannelResults{LoadFromS3FilesResultCh: make(chan LoadFromS3FilesResult, 10)}
	cpCtx.killSwitch = killSwitch{at: time.Now().Add(-time.Second)}
	fileNamesCh := make(chan FileName, 1)
	fileNamesCh <- FileName{LocalFileName: "generator_input_proxy"}
	close(fileNamesCh)
	cpCtx.FileNamesCh = []chan FileName{fileNamesCh}

	inputChannel := cpCtx.CpConfig.PipesConfig[0].InputChannel
	inputChannel.Name = "input_row"
	inputChannel.Type = "generator"
	inputChannel.NbrRowsAny = 1000
	inputChannel.BadRowsConfig = nil
	ch := make(chan []any, 2000)
	if err := cpCtx.loadMainInput(ch, &inputChannel, nil); err != ErrKillSwitch {
		t.Fatalf("loadMainInput returned %v, want ErrKillSwitch", err)
	}
	if n := len(ch); n != 0 {
		t.Errorf("the generator sent %d rows past its kill switch", n)
	}
}

func killSwitchTestContext(columns []string) *ComputePipesContext {
	cpCtx := ComputePipesContextTestBuilder{
		Compression:             "none",
		CpipesMode:              "sharding",
		Delimiter:               ',',
		Format:                  "csv",
		InputColumns:            columns,
		VariableFieldsPerRecord: true,
	}.build()
	cpCtx.Done = make(chan struct{})
	return cpCtx
}

// Every field of ClusterSpec either reaches the node or is named here with the
// reason it does not, the class-level guard of TestNodeConfigCarriesEveryFieldOrSaysWhyNot
// one level down: KillSwitchMin was the field this missed.
var nodeClusterSpecOmissions = map[string]map[string]string{
	"actions_start_sharding_cp.go": {
		"Comment":                     "free text for the reader; nothing reads it at run time",
		"MaxNbrPartitions":            "the start sizes the partitions; the node gets the result in ShardingInfo",
		"MultiStepShardingThresholds": "same",
		"DefaultShardSizeMb":          "the start cuts the shards; the node is given its file keys",
		"DefaultShardMaxSizeMb":       "same",
		"DefaultShardSizeBy":          "same",
		"DefaultShardMaxSizeBy":       "same",
		"ClusterShardingTiers":        "the start selects the tier; the node gets its result",
		"SizeWithStageInputs":         "the sharding start sizes the partitions with it; the node gets the result in ShardingInfo",
	},
	"actions_start_reducing_cp.go": {
		"Comment":                     "free text for the reader; nothing reads it at run time",
		"MaxNbrPartitions":            "the start sizes the partitions; the node gets the result in ShardingInfo",
		"MultiStepShardingThresholds": "same",
		"DefaultShardSizeMb":          "the start cuts the shards; the node is given its file keys",
		"DefaultShardMaxSizeMb":       "same",
		"DefaultShardSizeBy":          "same",
		"DefaultShardMaxSizeBy":       "same",
		"ClusterShardingTiers":        "the start selects the tier; the node gets its result",
		"ShardOffset":                 "read by a sharding node's readers alone, to find a shard's first record",
		"SizeWithStageInputs":         "the sharding start sizes the partitions with it; the node gets the result in ShardingInfo",
	},
}

func TestNodeClusterSpecCarriesEveryFieldOrSaysWhyNot(t *testing.T) {
	all := reflect.TypeOf(ClusterSpec{})
	for file, omitted := range nodeClusterSpecOmissions {
		t.Run(file, func(t *testing.T) {
			assigned := clusterSpecLiteralFields(t, file)
			var missing []string
			for i := 0; i < all.NumField(); i++ {
				name := all.Field(i).Name
				if assigned[name] {
					if reason, ok := omitted[name]; ok {
						t.Errorf("%s is both assigned and listed as omitted (%q); drop one", name, reason)
					}
					continue
				}
				if _, ok := omitted[name]; !ok {
					missing = append(missing, name)
				}
			}
			sort.Strings(missing)
			if len(missing) > 0 {
				t.Errorf("%s does not give the node's cluster_config %v, and does not say why not. "+
					"Either assign it or add it to nodeClusterSpecOmissions with a reason.", file, missing)
			}
			for name := range omitted {
				if _, ok := all.FieldByName(name); !ok {
					t.Errorf("nodeClusterSpecOmissions names %s, which ClusterSpec no longer has", name)
				}
			}
		})
	}
}

// clusterSpecLiteralFields returns the field names assigned in the first
// ClusterSpec composite literal in the file.
func clusterSpecLiteralFields(t *testing.T, file string) map[string]bool {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", file, err)
	}
	var found map[string]bool
	ast.Inspect(parsed, func(n ast.Node) bool {
		if found != nil {
			return false
		}
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if ident, ok := lit.Type.(*ast.Ident); !ok || ident.Name != "ClusterSpec" {
			return true
		}
		found = map[string]bool{}
		for _, elt := range lit.Elts {
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				if key, ok := kv.Key.(*ast.Ident); ok {
					found[key.Name] = true
				}
			}
		}
		return false
	})
	if found == nil {
		t.Fatalf("%s: found no ClusterSpec literal; has the node config moved?", file)
	}
	return found
}

// functionTakesItsOwnStart reports whether the named function's body assigns
// name := time.Now().
func functionTakesItsOwnStart(t *testing.T, file, function, name string) bool {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", file, err)
	}
	ok := false
	for _, decl := range parsed.Decls {
		fn, isFn := decl.(*ast.FuncDecl)
		if !isFn || fn.Name.Name != function || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			as, isAssign := n.(*ast.AssignStmt)
			if !isAssign || as.Tok != token.DEFINE || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
				return true
			}
			if id, isId := as.Lhs[0].(*ast.Ident); !isId || id.Name != name {
				return true
			}
			if call, isCall := as.Rhs[0].(*ast.CallExpr); isCall {
				if sel, isSel := call.Fun.(*ast.SelectorExpr); isSel && sel.Sel.Name == "Now" {
					if pkg, isPkg := sel.X.(*ast.Ident); isPkg && pkg.Name == "time" {
						ok = true
					}
				}
			}
			return true
		})
	}
	return ok
}

// functionCalls reports whether the named function's body calls callee with
// the given identifiers as its first arguments.
func functionCalls(t *testing.T, file, function, callee string, args ...string) bool {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", file, err)
	}
	ok := false
	for _, decl := range parsed.Decls {
		fn, isFn := decl.(*ast.FuncDecl)
		if !isFn || fn.Name.Name != function || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, isCall := n.(*ast.CallExpr)
			if !isCall || len(call.Args) < len(args) {
				return true
			}
			if id, isId := call.Fun.(*ast.Ident); !isId || id.Name != callee {
				return true
			}
			for i, want := range args {
				if id, isId := call.Args[i].(*ast.Ident); !isId || id.Name != want {
					return true
				}
			}
			ok = true
			return true
		})
	}
	return ok
}
