package main

import (
	"maps"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The two Lambdas whose source a deployment may replace, on the whole stack, bundled.
//
// JETS_CPIPES_NODE_LAMBDA_ENTRY and JETS_REGISTER_KEY_LAMBDA_ENTRY default rather than
// gate (lambdaEntryOrDefault, stack/stack_model.go): unset, the stack builds the stock
// entry. stack/build_cpipes_lambdas_test.go and stack/build_registerkey_lambdas_test.go
// hold the resolved string; these tests hold what the stack does with it, which an A/B
// cdk synth established by hand when each variable was added: unset, the template is
// the one the stock entry gives; set, exactly that Lambda's code moves.
//
// The synth bundles (synthOptions.bundle). Unbundled, a Lambda's S3Key is a hash of its
// construct path, and its entry leaves no mark on the template, so an unbundled synth
// cannot tell the entries apart. Bundled, the S3Key is the hash of the code built, so a
// Lambda built from another Lambda's entry has that Lambda's S3Key, its build flags
// being the same: that is what shows the entry reached the build, rather than merely
// that something changed.
//
// The stock entries are written out here rather than read from the stack's constants,
// for the reason build_cpipes_lambdas_test.go gives: comparing a constant with itself
// passes after somebody changes it.

// lambdaByPrefix is the logical id of the one Lambda function whose id starts with prefix.
func lambdaByPrefix(t *testing.T, resources map[string]map[string]any, prefix string) string {
	t.Helper()
	var found []string
	for id, r := range resources {
		if r["Type"] == "AWS::Lambda::Function" && strings.HasPrefix(id, prefix) {
			found = append(found, id)
		}
	}
	if len(found) != 1 {
		t.Fatalf("Lambda functions %s...: %v, want one", prefix, found)
	}
	return found[0]
}

// s3Key is a Lambda function's Code.S3Key.
func s3Key(t *testing.T, resources map[string]map[string]any, id string) string {
	t.Helper()
	code, _ := resources[id]["Properties"].(map[string]any)["Code"].(map[string]any)
	key, _ := code["S3Key"].(string)
	if key == "" {
		t.Fatalf("Lambda %s has no Code.S3Key: %s", id, jsonText(t, resources[id]))
	}
	return key
}

// assetPath is a Lambda function's aws:asset:path metadata.
func assetPath(t *testing.T, resources map[string]map[string]any, id string) string {
	t.Helper()
	meta, _ := resources[id]["Metadata"].(map[string]any)
	path, _ := meta["aws:asset:path"].(string)
	if path == "" {
		t.Fatalf("Lambda %s has no aws:asset:path: %s", id, jsonText(t, resources[id]))
	}
	return path
}

// withoutCode is a resource's JSON with its Properties.Code and its Metadata left out.
func withoutCode(t *testing.T, r map[string]any) string {
	t.Helper()
	c := maps.Clone(r)
	delete(c, "Metadata")
	if props, ok := c["Properties"].(map[string]any); ok {
		props = maps.Clone(props)
		delete(props, "Code")
		c["Properties"] = props
	}
	return jsonText(t, c)
}

// differing are the logical ids whose resources differ between a and b, a resource in
// one and not the other included.
func differing(t *testing.T, a, b map[string]map[string]any) []string {
	t.Helper()
	var out []string
	for id := range a {
		if _, ok := b[id]; !ok || jsonText(t, a[id]) != jsonText(t, b[id]) {
			out = append(out, id)
		}
	}
	for id := range b {
		if _, ok := a[id]; !ok {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func TestTheRealStacksLambdaEntries(t *testing.T) {
	if testing.Short() {
		t.Skip("bundles the stack's Lambdas, a go build of each")
	}
	const (
		cpipesVar      = "JETS_CPIPES_NODE_LAMBDA_ENTRY"
		registerKeyVar = "JETS_REGISTER_KEY_LAMBDA_ENTRY"
	)
	var unsetRes, unsetOut map[string]map[string]any
	if !t.Run("unset", func(t *testing.T) {
		unsetRes, unsetOut = synthRealStackWith(t, nil, synthOptions{bundle: true, unset: []string{cpipesVar, registerKeyVar}})
	}) {
		t.FailNow()
	}

	// Unset gives the template the stock entries give, named.
	t.Run("unset is the stock entries", func(t *testing.T) {
		res, out := synthRealStackWith(t, map[string]string{
			cpipesVar:      "lambdas/compute_pipes/cp_node",
			registerKeyVar: "lambdas/register_keys/register_keys_v2",
		}, synthOptions{bundle: true})
		if d := differing(t, unsetRes, res); len(d) > 0 {
			t.Errorf("unset and the stock entries named give templates that differ in %v", d)
		}
		if jsonText(t, unsetOut) != jsonText(t, out) {
			t.Error("unset and the stock entries named give templates whose outputs differ")
		}
	})

	// Set, exactly the Lambda the variable names is built from the entry it names:
	// its code is that of the Lambda whose stock entry it is.
	for _, tc := range []struct {
		variable, lambda, entry, entrysLambda string
	}{
		{cpipesVar, "CpipesNodeLambda", "lambdas/compute_pipes/cp_sharding_starter", "CpipesStartShardingLambda"},
		{registerKeyVar, "registerKeyV2", "lambdas/compute_pipes/cp_reducing_starter", "CpipesStartReducingLambda"},
	} {
		t.Run(tc.variable+" set", func(t *testing.T) {
			res, out := synthRealStackWith(t, map[string]string{tc.variable: tc.entry}, synthOptions{bundle: true})
			id := lambdaByPrefix(t, res, tc.lambda)
			if d := differing(t, unsetRes, res); !slices.Equal(d, []string{id}) {
				t.Errorf("%s set: the template differs in %v, want %s alone", tc.variable, d, id)
			}
			if a, b := withoutCode(t, unsetRes[id]), withoutCode(t, res[id]); a != b {
				t.Errorf("%s set: %s differs beyond its code:\n%s\n%s", tc.variable, id, a, b)
			}
			before, after := s3Key(t, unsetRes, id), s3Key(t, res, id)
			if before == after {
				t.Errorf("%s set: %s's S3Key is unchanged, %s", tc.variable, id, after)
			}
			if want := s3Key(t, res, lambdaByPrefix(t, res, tc.entrysLambda)); after != want {
				t.Errorf("%s set to %s: %s's S3Key is %s, want %s's, %s", tc.variable, tc.entry, id, after, tc.entrysLambda, want)
			}
			if assetPath(t, unsetRes, id) == assetPath(t, res, id) {
				t.Errorf("%s set: %s's aws:asset:path is unchanged, %s", tc.variable, id, assetPath(t, res, id))
			}
			if jsonText(t, unsetOut) != jsonText(t, out) {
				t.Errorf("%s set: the outputs differ", tc.variable)
			}
		})
	}
}
