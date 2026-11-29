package compute_pipes

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

// A kill_switch_min of the node Lambdas' timeout or more can never fire: the
// Lambda stops the node first. The save warns of it, and does not refuse it.
func TestAKillSwitchMinThatCannotFireWarnsAtSave(t *testing.T) {
	for _, minutes := range []int{0, 1, 13, 14, 15, 16, 60} {
		doc := fmt.Sprintf(`{"cluster_config": {"kill_switch_min": %d}}`, minutes)
		findings := ValidateConfigDocument(doc)
		if errs := wsvalidate.ErrorsOnly(findings); len(errs) > 0 {
			t.Errorf("kill_switch_min %d: the save refuses it: %v", minutes, errs)
		}
		var warned []wsvalidate.Finding
		for _, f := range findings {
			if f.Code == "cpipes_config_kill_switch_min" {
				warned = append(warned, f)
			}
		}
		if minutes < 15 {
			if len(warned) > 0 {
				t.Errorf("kill_switch_min %d can fire, and the save warns: %v", minutes, warned)
			}
			continue
		}
		if len(warned) != 1 {
			t.Fatalf("kill_switch_min %d cannot fire, and the save gives %d warnings of it: %v", minutes, len(warned), findings)
		}
		w := warned[0]
		if w.Severity != wsvalidate.Warning || w.Path != "/cluster_config/kill_switch_min" ||
			!strings.Contains(w.Message, fmt.Sprintf("kill_switch_min is %d", minutes)) ||
			!strings.Contains(w.Message, "15-minute") {
			t.Errorf("kill_switch_min %d: the warning is %+v", minutes, w)
		}
	}
}

// The start warns of it too, in the log, once per step that runs on a Lambda,
// which is what both start steps call warnKillSwitchMin for.
func TestTheStartWarnsOfAKillSwitchMinThatCannotFire(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	for _, minutes := range []int{0, 14, 15, 20} {
		out.Reset()
		warnKillSwitchMin("session1", 2, minutes)
		logged := out.String()
		if minutes < 15 {
			if logged != "" {
				t.Errorf("kill_switch_min %d can fire, and the start logs %q", minutes, logged)
			}
			continue
		}
		if !strings.Contains(logged, "session1 step 2: warning: kill_switch_min is "+fmt.Sprint(minutes)) {
			t.Errorf("kill_switch_min %d cannot fire, and the start logs %q", minutes, logged)
		}
	}
	for _, file := range []string{"actions_start_sharding_cp.go", "actions_start_reducing_cp.go"} {
		if !fileCalls(t, file, "warnKillSwitchMin") {
			t.Errorf("%s does not call warnKillSwitchMin: its step starts with a kill switch that cannot fire, and nothing says so", file)
		}
	}
}

// The timeout the warnings compare with is the one the stack gives each node
// Lambda (BuildCpipesLambdas): the Go, native and Python nodes.
func TestTheNodeLambdaTimeoutIsTheStacks(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "cdk", "jetstore_one", "stack", "build_cpipes_lambdas.go"))
	if err != nil {
		t.Fatal(err)
	}
	stack := string(src)
	want := fmt.Sprintf("Timeout: awscdk.Duration_Minutes(jsii.Number(%d))", nodeLambdaTimeoutMin)
	for _, node := range []string{"CpipesNodeLambda", "CpipesNativeNodeLambda", "CpipesPythonNodeLambda"} {
		at := strings.Index(stack, `jsii.String("`+node+`")`)
		if at < 0 {
			t.Errorf("the stack defines no %s; has the node Lambda moved?", node)
			continue
		}
		rest := stack[at:]
		timeout := strings.Index(rest, "Timeout:")
		if timeout < 0 {
			t.Errorf("%s has no Timeout", node)
			continue
		}
		line, _, _ := strings.Cut(rest[timeout:], "\n")
		if got := strings.Join(strings.Fields(line), " "); !strings.HasPrefix(got, want) {
			t.Errorf("%s: %q, and the kill_switch_min warnings compare with %d minutes", node, got, nodeLambdaTimeoutMin)
		}
	}
}

// fileCalls reports whether the file calls the named function.
func fileCalls(t *testing.T, file, function string) bool {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", file, err)
	}
	found := false
	ast.Inspect(parsed, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if ident, ok := call.Fun.(*ast.Ident); ok && ident.Name == function {
				found = true
			}
		}
		return !found
	})
	return found
}
