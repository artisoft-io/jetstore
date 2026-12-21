package main

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
)

// LambdaExecutionRole, the role the stack's Lambdas share (NewJetstoreOneStack), and the
// KMS keys of JETS_S3_KMS_KEY_ARN and EXTERNAL_S3_KMS_KEY_ARN.
//
// The shared role may start the stack's state machines and no other: it names their ARN
// strings, the ones its Lambdas' environment carries (JETS_CPIPES_SM_ARN,
// JETS_CPIPES_NATIVE_SM_ARN, JETS_REPORTS_SM_ARN), which is where every path that starts a
// pipeline takes the state machine from (startStateMachine, jets/datatable). It was on "*"
// until 2026-12-20. The keys are granted to the roles whose code reads or writes an external
// bucket or the stack's bucket, and not to the state machines' roles, which read no object.

// smArnVariables are the variables a component starts a state machine from.
var smArnVariables = []string{"JETS_CPIPES_SM_ARN", "JETS_CPIPES_NATIVE_SM_ARN", "JETS_REPORTS_SM_ARN"}

// lambdasOfRole returns the logical ids of the Lambdas running as role, with their
// environment.
func lambdasOfRole(t *testing.T, resources map[string]map[string]any, role string) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for id, r := range resources {
		if r["Type"] != "AWS::Lambda::Function" {
			continue
		}
		props := r["Properties"].(map[string]any)
		if jsonText(t, props["Role"]) != fmt.Sprintf(`{"Fn::GetAtt":["%s","Arn"]}`, role) {
			continue
		}
		env := map[string]any{}
		if e, ok := props["Environment"].(map[string]any); ok {
			env, _ = e["Variables"].(map[string]any)
		}
		out[id] = env
	}
	return out
}

// statementResources are the resources of role's statements granting action, each as a
// string (JSON for an intrinsic).
func statementResources(t *testing.T, resources map[string]map[string]any, role, action string) []string {
	t.Helper()
	var out []string
	for _, r := range resources {
		if r["Type"] != "AWS::IAM::Policy" || !slices.Contains(roleRefs(r["Properties"].(map[string]any)), role) {
			continue
		}
		for _, s := range r["Properties"].(map[string]any)["PolicyDocument"].(map[string]any)["Statement"].([]any) {
			st := s.(map[string]any)
			var actions []any
			switch a := st["Action"].(type) {
			case string:
				actions = []any{a}
			case []any:
				actions = a
			}
			if !slices.Contains(actions, any(action)) {
				continue
			}
			switch res := st["Resource"].(type) {
			case string:
				out = append(out, res)
			case []any:
				for _, x := range res {
					if s, ok := x.(string); ok {
						out = append(out, s)
					} else {
						out = append(out, jsonText(t, x))
					}
				}
			default:
				out = append(out, jsonText(t, res))
			}
		}
	}
	sort.Strings(out)
	return out
}

// installationEntries are the installation-specific Lambdas the shared role runs, each with
// a stock entry of this repository so that the synth has something to point at.
var installationEntries = map[string]string{
	"JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY":   "lambdas/register_keys/sqs_register_keys",
	"JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY": "lambdas/run_reports",
	"JETS_API_GATEWAY_LAMBDA_ENTRY":        "lambdas/api_gateway",
	"JETS_API_GATEWAY_EXEC_ROLE_NAME":      "JetsApiExecRole",
}

func TestTheSharedLambdaRoleStartsTheStacksStateMachines(t *testing.T) {
	with := func(m ...map[string]string) map[string]string {
		out := map[string]string{}
		for _, x := range m {
			for k, v := range x {
				out[k] = v
			}
		}
		return out
	}
	native := map[string]string{"DEPLOY_CPIPES_NATIVE": "TRUE",
		"CPIPES_LAMBDA_ECR_REPO_ARN": "arn:aws:ecr:us-east-2:999999999999:repository/jetstore-cpipes-lambda"}
	for _, c := range []struct {
		name string
		set  map[string]string
		sms  []string
	}{
		{"default", nil, []string{"cpipesSM", "reportsSM"}},
		{"DEPLOY_CPIPES_NATIVE", native, []string{"cpipesNativeSM", "cpipesSM", "reportsSM"}},
		{"JETS_SKIP_REPORTS_SM", map[string]string{"JETS_SKIP_REPORTS_SM": "TRUE"}, []string{"cpipesSM"}},
		{"installation entries", installationEntries, []string{"cpipesSM", "reportsSM"}},
		{"installation entries, DEPLOY_CPIPES_NATIVE", with(installationEntries, native),
			[]string{"cpipesNativeSM", "cpipesSM", "reportsSM"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			resources, _ := synthRealStack(t, c.set)
			shared := logicalIdOf(t, resources, "LambdaExecutionRole", "AWS::IAM::Role")
			var want []string
			for _, sm := range c.sms {
				want = append(want, "arn:aws:states:us-east-2:999999999999:stateMachine:"+sm)
			}
			got := statementResources(t, resources, shared, "states:StartExecution")
			if !slices.Equal(got, want) {
				t.Errorf("the shared role starts %v, want %v", got, want)
			}
			for _, wildcard := range []string{"states:*", "*"} {
				if r := statementResources(t, resources, shared, wildcard); len(r) > 0 {
					t.Errorf("the shared role has %s on %v", wildcard, r)
				}
			}

			// Every state machine a Lambda of the shared role is told to start, it may start
			lambdas := lambdasOfRole(t, resources, shared)
			if len(lambdas) == 0 {
				t.Fatal("no Lambda runs as the shared role")
			}
			startable := 0
			for id, env := range lambdas {
				for _, v := range smArnVariables {
					arn, _ := env[v].(string)
					if arn == "" {
						continue
					}
					startable++
					if !slices.Contains(got, arn) {
						t.Errorf("Lambda %s: %s=%s, which the shared role may not start", id, v, arn)
					}
				}
			}
			if strings.HasPrefix(c.name, "installation entries") {
				for _, prefix := range []string{"SqsRegisterKeyLambda", "CpipesRunReportsLambda", "ApiGatewayLambda"} {
					found := false
					for id := range lambdas {
						found = found || strings.HasPrefix(id, prefix)
					}
					if !found {
						t.Errorf("no Lambda %s... on the shared role", prefix)
					}
				}
				if startable == 0 {
					t.Error("no Lambda of the shared role carries a state machine's ARN")
				}
			}
		})
	}
}

func TestTheKmsKeysAreOnTheRolesThatReadObjects(t *testing.T) {
	const (
		mainKey = "arn:aws:kms:us-east-2:999999999999:key/main-key"
		extKey1 = "arn:aws:kms:us-east-2:999999999999:key/external-key-1"
		extKey2 = "arn:aws:kms:us-east-2:999999999999:key/external-key-2"
	)
	// holders returns, for each role holding kms:Decrypt on a key, the keys, by the role's
	// logical id with its hash dropped.
	holders := func(t *testing.T, resources map[string]map[string]any) map[string][]string {
		out := map[string][]string{}
		for id, r := range resources {
			if r["Type"] != "AWS::IAM::Role" {
				continue
			}
			if keys := statementResources(t, resources, id, "kms:Decrypt"); len(keys) > 0 {
				out[strings.TrimRight(id, "0123456789ABCDEF")] = keys
			}
		}
		return out
	}

	t.Run("no key set", func(t *testing.T) {
		resources, _ := synthRealStack(t, map[string]string{"DEPLOY_CPIPES_NATIVE": "TRUE",
			"CPIPES_LAMBDA_ECR_REPO_ARN": "arn:aws:ecr:us-east-2:999999999999:repository/jetstore-cpipes-lambda"})
		if h := holders(t, resources); len(h) > 0 {
			t.Errorf("no key set: roles holding a key %v", h)
		}
	})
	t.Run("keys set", func(t *testing.T) {
		set := map[string]string{"JETS_S3_KMS_KEY_ARN": mainKey, "EXTERNAL_S3_KMS_KEY_ARN": extKey1 + "," + extKey2,
			"EXTERNAL_BUCKETS": "external-bucket-one", "DEPLOY_CPIPES_NATIVE": "TRUE",
			"CPIPES_LAMBDA_ECR_REPO_ARN": "arn:aws:ecr:us-east-2:999999999999:repository/jetstore-cpipes-lambda"}
		for k, v := range installationEntries {
			set[k] = v
		}
		resources, _ := synthRealStack(t, set)
		all := []string{extKey1, extKey2, mainKey}
		want := map[string][]string{
			// The shared Lambdas and the ECS tasks read and write the external buckets
			"LambdaExecutionRole": all,
			"taskRole":            all,
			// The register-key Lambda reads only the stack's bucket, where an object may have
			// been written under any of the keys
			"registerKeyV2ServiceRole": all,
			// The status update writes the stack's bucket, with the main key
			"StatusUpdateLambdaRole": {mainKey},
		}
		got := holders(t, resources)
		if jsonText(t, got) != jsonText(t, want) {
			t.Errorf("roles holding a key:\n%s\nwant\n%s", jsonText(t, got), jsonText(t, want))
		}
		for _, sm := range []string{"cpipesSMRole", "cpipesNativeSMRole", "reportsSMRole"} {
			if _, ok := got[sm]; ok {
				t.Errorf("the state machine role %s holds a key", sm)
			}
		}
	})
}
