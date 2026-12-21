package main

import (
	"slices"
	"sort"
	"strings"
	"testing"
)

// The register-key Lambda's states:StartExecution, and the state machines' own roles.
//
// registerKeyV2 runs as a role of its own (CDK's registerKeyV2ServiceRole). A registration
// starts its pipelines through startStateMachine (jets/datatable), on the ARN of
// JETS_CPIPES_SM_ARN, JETS_CPIPES_NATIVE_SM_ARN or JETS_REPORTS_SM_ARN, so its role names
// those ARN strings (StateMachineArns) as the shared role does. It was on "*" until
// 2026-12-20.
//
// A state machine's role holds what its states call (lambda:InvokeFunction, ecs:RunTask and
// what RUN_JOB needs, iam:PassRole on the task's roles) and its log delivery, and no data: no
// bucket, no secret, no KMS key. Its states read no object and no secret themselves; the
// Lambdas and the ECS task they call have their own roles (buildCpipesSMInternal).

// grantShapes are the shapes the two tests synthesise: the four of jetstore#2922 and the
// installation-specific entries, the register-key one included.
func grantShapes() []struct {
	name string
	set  map[string]string
	sms  []string
} {
	native := map[string]string{"DEPLOY_CPIPES_NATIVE": "TRUE",
		"CPIPES_LAMBDA_ECR_REPO_ARN": "arn:aws:ecr:us-east-2:999999999999:repository/jetstore-cpipes-lambda"}
	external := map[string]string{
		"JETS_S3_KMS_KEY_ARN":     "arn:aws:kms:us-east-2:999999999999:key/main-key",
		"EXTERNAL_S3_KMS_KEY_ARN": "arn:aws:kms:us-east-2:999999999999:key/external-key-1",
		"EXTERNAL_BUCKETS":        "external-bucket-one,external-bucket-two",
	}
	entries := map[string]string{"JETS_REGISTER_KEY_LAMBDA_ENTRY": "lambdas/register_keys/register_keys_v2"}
	for k, v := range installationEntries {
		entries[k] = v
	}
	for k, v := range external {
		entries[k] = v
	}
	return []struct {
		name string
		set  map[string]string
		sms  []string
	}{
		{"default", nil, []string{"cpipesSM", "reportsSM"}},
		{"DEPLOY_CPIPES_NATIVE", native, []string{"cpipesNativeSM", "cpipesSM", "reportsSM"}},
		{"JETS_SKIP_REPORTS_SM", map[string]string{"JETS_SKIP_REPORTS_SM": "TRUE"}, []string{"cpipesSM"}},
		{"keys, external buckets", external, []string{"cpipesSM", "reportsSM"}},
		{"installation entries, keys, external buckets", entries, []string{"cpipesSM", "reportsSM"}},
	}
}

func TestTheRegisterKeyLambdaStartsTheStacksStateMachines(t *testing.T) {
	for _, c := range grantShapes() {
		t.Run(c.name, func(t *testing.T) {
			resources, _ := synthRealStack(t, c.set)
			role := logicalIdOf(t, resources, "registerKeyV2ServiceRole", "AWS::IAM::Role")
			var want []string
			for _, sm := range c.sms {
				want = append(want, "arn:aws:states:us-east-2:999999999999:stateMachine:"+sm)
			}
			got := statementResources(t, resources, role, "states:StartExecution")
			if !slices.Equal(got, want) {
				t.Errorf("registerKeyV2 starts %v, want %v", got, want)
			}
			for _, wildcard := range []string{"states:*", "*"} {
				if r := statementResources(t, resources, role, wildcard); len(r) > 0 {
					t.Errorf("registerKeyV2 has %s on %v", wildcard, r)
				}
			}

			// Every state machine its environment names, it may start
			fn := logicalIdOf(t, resources, "registerKeyV2", "AWS::Lambda::Function")
			env := resources[fn]["Properties"].(map[string]any)["Environment"].(map[string]any)["Variables"].(map[string]any)
			for _, v := range smArnVariables {
				if arn, _ := env[v].(string); arn != "" && !slices.Contains(got, arn) {
					t.Errorf("registerKeyV2: %s=%s, which its role may not start", v, arn)
				}
			}
		})
	}
}

// smRoleActionPrefixes are the actions a state machine's role may hold, by prefix.
var smRoleActionPrefixes = []string{"lambda:InvokeFunction", "ecs:", "iam:PassRole", "events:", "logs:"}

func TestTheStateMachineRolesHoldNoData(t *testing.T) {
	for _, c := range grantShapes() {
		t.Run(c.name, func(t *testing.T) {
			resources, _ := synthRealStack(t, c.set)
			var roles []string
			for id, r := range resources {
				if r["Type"] != "AWS::StepFunctions::StateMachine" {
					continue
				}
				ref := r["Properties"].(map[string]any)["RoleArn"].(map[string]any)["Fn::GetAtt"].([]any)
				roles = append(roles, strings.TrimRight(id, "0123456789ABCDEF")+"="+ref[0].(string))
			}
			sort.Strings(roles)
			if len(roles) != len(c.sms) {
				t.Fatalf("state machines %v, want %v", roles, c.sms)
			}
			for _, sr := range roles {
				sm, role, _ := strings.Cut(sr, "=")
				for _, action := range roleActions(t, resources, role) {
					if !slices.ContainsFunc(smRoleActionPrefixes, func(p string) bool { return strings.HasPrefix(action, p) }) {
						t.Errorf("state machine %s's role holds %s", sm, action)
					}
				}
			}
		})
	}
}

// roleActions are the actions of every statement of the policies attached to role.
func roleActions(t *testing.T, resources map[string]map[string]any, role string) []string {
	t.Helper()
	var out []string
	for _, r := range resources {
		if r["Type"] != "AWS::IAM::Policy" || !slices.Contains(roleRefs(r["Properties"].(map[string]any)), role) {
			continue
		}
		for _, s := range r["Properties"].(map[string]any)["PolicyDocument"].(map[string]any)["Statement"].([]any) {
			switch a := s.(map[string]any)["Action"].(type) {
			case string:
				out = append(out, a)
			case []any:
				for _, x := range a {
					out = append(out, x.(string))
				}
			}
		}
	}
	if len(out) == 0 {
		t.Fatalf("role %s holds nothing", role)
	}
	return out
}
