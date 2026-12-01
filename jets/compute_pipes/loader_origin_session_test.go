package compute_pipes

// The loader writes every row's session_id from $ORIGIN_SESSIONID, a `value`
// column. parseValue substitutes the env vars an expression contains and returns
// what is left, so with the variable missing from the run's env the value was
// the text "$ORIGIN_SESSIONID", and the loader wrote it into a domain table as
// every row's session id. A report taking the latest load with MAX(session_id)
// then read those rows as the newest load, since under a linguistic collation the
// text sorts after every numeric id. Found 2026-11-30.
//
// The column now sets max_env_var_substitution to 1, which resolves the
// expression as exactly one variable and is an error when the variable is
// missing. The error comes while the column is built, before any row is read.

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const jetsLoaderConfig = "../workspace_assets/pipes_config/jets_loader.pc.json"

// loaderSessionIdColumn returns the session_id column of the shipped loader.
func loaderSessionIdColumn(t *testing.T) TransformationColumnSpec {
	t.Helper()
	b, err := os.ReadFile(jetsLoaderConfig)
	if err != nil {
		t.Fatal(err)
	}
	var found []TransformationColumnSpec
	var walk func(any)
	walk = func(n any) {
		switch v := n.(type) {
		case map[string]any:
			if v["name"] == "session_id" && v["type"] == "value" {
				raw, _ := json.Marshal(v)
				var spec TransformationColumnSpec
				if err := json.Unmarshal(raw, &spec); err != nil {
					t.Fatal(err)
				}
				found = append(found, spec)
			}
			for _, c := range v {
				walk(c)
			}
		case []any:
			for _, c := range v {
				walk(c)
			}
		}
	}
	var doc any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	walk(doc)
	if len(found) != 1 {
		t.Fatalf("found %d session_id value columns in %s, want 1", len(found), jetsLoaderConfig)
	}
	return found[0]
}

func TestLoaderSessionIdIsExactlyOneVariable(t *testing.T) {
	spec := loaderSessionIdColumn(t)
	if spec.Expr == nil || *spec.Expr != "$ORIGIN_SESSIONID" {
		t.Fatalf("session_id expr = %v, want $ORIGIN_SESSIONID", spec.Expr)
	}
	if spec.MaxEnvVarSubstitution != 1 {
		t.Fatalf("session_id max_env_var_substitution = %d, want 1: without it a run missing "+
			"$ORIGIN_SESSIONID writes the variable's name as the session id", spec.MaxEnvVarSubstitution)
	}
}

func TestLoaderSessionIdResolvesOrFails(t *testing.T) {
	spec := loaderSessionIdColumn(t)

	env := ExprBuilderContext{"$ORIGIN_SESSIONID": "1796073237778", "$ORIGIN_SOURCE_PERIOD_KEY": 5, "$CLIENT": "Acme"}
	v, err := env.parseValue(spec.Expr, spec.MaxEnvVarSubstitution)
	if err != nil || v != "1796073237778" {
		t.Fatalf("with the variable set: %v, %v; want the session id", v, err)
	}

	missing := ExprBuilderContext{"$ORIGIN_SOURCE_PERIOD_KEY": 5, "$CLIENT": "Acme"}
	v, err = missing.parseValue(spec.Expr, spec.MaxEnvVarSubstitution)
	if err == nil {
		t.Fatalf("with the variable missing the column resolved to %v; want an error", v)
	}
	if !strings.Contains(err.Error(), "$ORIGIN_SESSIONID") {
		t.Errorf("error %q does not name $ORIGIN_SESSIONID", err)
	}

	// What the column did before: the variable's own name, as data.
	v, err = missing.parseValue(spec.Expr, 0)
	if err != nil || v != "$ORIGIN_SESSIONID" {
		t.Fatalf("without max_env_var_substitution: %v, %v; this test documents the literal fallback", v, err)
	}
}
