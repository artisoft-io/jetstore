package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// JETS_API_GATEWAY_EXEC_ROLE_NAME on the whole stack. The private REST API is gated
// (BuildApiLambdas, stack/build_api_lambdas.go): it is built when
// JETS_API_GATEWAY_LAMBDA_ENTRY is set, the stack has an API Gateway VPC endpoint (a
// created VPC makes one) and the role's name is set. A name IAM takes names the role
// verbatim; one IAM refuses stops the synth; unset, nothing changes.

// apiGatewayOn are the settings that build the API, but for the role's name.
var apiGatewayOn = map[string]string{"JETS_API_GATEWAY_LAMBDA_ENTRY": "lambdas/api_gateway"}

// systemAccountRoles are the logical ids of the roles callers of the API assume.
func systemAccountRoles(resources map[string]map[string]any) []string {
	return rolesOf(resources, "SystemAccountRole")
}

func hasResourceOfType(resources map[string]map[string]any, typ string) bool {
	for _, r := range resources {
		if r["Type"] == typ {
			return true
		}
	}
	return false
}

func TestTheRealStacksApiGatewayRoleIsNamedVerbatim(t *testing.T) {
	const name = "Jets_Api-ExecRole+Uat=1,a.b@c"
	set := map[string]string{"JETS_API_GATEWAY_EXEC_ROLE_NAME": name}
	for k, v := range apiGatewayOn {
		set[k] = v
	}
	resources, _ := synthRealStack(t, set)
	roles := systemAccountRoles(resources)
	if len(roles) != 1 {
		t.Fatalf("roles SystemAccountRole...: %v, want one", roles)
	}
	if got := resources[roles[0]]["Properties"].(map[string]any)["RoleName"]; got != name {
		t.Errorf("the API's role is named %v, want %q", got, name)
	}
	if !hasResourceOfType(resources, "AWS::ApiGateway::RestApi") {
		t.Error("no REST API")
	}
}

// With the API's entry set and the role's name unset, the API is skipped with a log
// line, and nothing of it is built: the template is the one a stack that sets nothing
// gets, with no API Lambda, no log group for it, and no grant on LambdaExecutionRole from
// the API's optional settings. Until 2026-12-20 the Lambda and its log group were built
// before the name was read, and the grants added to the shared role.
func TestTheRealStacksApiGatewayRoleNameUnset(t *testing.T) {
	// One subtest a shape, so that what a shape sets is restored when its subtest ends
	var nothing, nothingOut, resources, outputs map[string]map[string]any
	t.Run("nothing set", func(t *testing.T) { nothing, nothingOut = synthRealStack(t, nil) })
	set := map[string]string{
		"JETS_API_GATEWAY_DEPLOY_TEST_LAMBDA":     "TRUE",
		"JETS_API_GATEWAY_CODECOMMIT_REPO_ARN":    "arn:aws:codecommit:us-east-2:999999999999:a-repo",
		"JETS_API_GATEWAY_LAMBDA_ASSUME_ROLE_ARN": "arn:aws:iam::111111111111:role/a-role",
	}
	for k, v := range apiGatewayOn {
		set[k] = v
	}
	t.Run("the entry set and no role name", func(t *testing.T) { resources, outputs = synthRealStack(t, set) })
	if nothing == nil || resources == nil {
		t.Fatal("a shape did not synthesise")
	}
	if roles := systemAccountRoles(nothing); len(roles) != 0 {
		t.Errorf("nothing set: roles SystemAccountRole... %v, want none", roles)
	}
	if hasResourceOfType(nothing, "AWS::ApiGateway::RestApi") {
		t.Error("nothing set: a REST API")
	}
	for id, r := range resources {
		for _, prefix := range []string{"ApiGatewayLambda", "ApiLambdaLogGroup", "ApiTestLambda", "TestLambdaExecutionRole", "SystemAccountRole"} {
			if strings.HasPrefix(id, prefix) {
				t.Errorf("the API's entry set and no role name: %s (%v)", id, r["Type"])
			}
		}
	}
	if d := differing(t, nothing, resources); len(d) > 0 {
		t.Errorf("the API's entry set and no role name: the template differs from a stack that sets nothing in %v", d)
	}
	if jsonText(t, nothingOut) != jsonText(t, outputs) {
		t.Error("the API's entry set and no role name: the outputs differ from a stack that sets nothing")
	}
}

// refusedRoleNameEnv carries, to the test binary run by
// TestTheRealStacksApiGatewayRoleNameRefused, the name it synthesises the stack with.
const refusedRoleNameEnv = "JETSTORE_TEST_REFUSED_API_ROLE_NAME"

// A name IAM refuses stops the synth (log.Fatal in BuildApiLambdas), naming the
// variable. The synth exits the process, so it runs in a child test binary.
func TestTheRealStacksApiGatewayRoleNameRefused(t *testing.T) {
	if name, ok := os.LookupEnv(refusedRoleNameEnv); ok {
		set := map[string]string{"JETS_API_GATEWAY_EXEC_ROLE_NAME": name}
		for k, v := range apiGatewayOn {
			set[k] = v
		}
		synthRealStack(t, set)
		t.Fatal("the synth went on with a role name IAM refuses")
	}
	for what, name := range map[string]string{"65 characters": strings.Repeat("R", 65), "a slash": "jets/ApiRole"} {
		t.Run(what, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestTheRealStacksApiGatewayRoleNameRefused$", "-test.count=1")
			cmd.Env = append(os.Environ(), refusedRoleNameEnv+"="+name)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("%q: the synth succeeded:\n%s", name, tail(out))
			}
			if s := string(out); !strings.Contains(s, "JETS_API_GATEWAY_EXEC_ROLE_NAME: IAM refuses") || strings.Contains(s, "the synth went on") {
				t.Errorf("%q: the synth stopped without naming the variable:\n%s", name, tail(out))
			}
		})
	}
}

// tail is the last lines of a child's output.
func tail(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) > 10 {
		lines = lines[len(lines)-10:]
	}
	return strings.Join(lines, "\n")
}
