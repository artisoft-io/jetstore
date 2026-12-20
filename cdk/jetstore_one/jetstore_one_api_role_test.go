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
// line, as before the name was checked; with the entry unset, there is no API at all.
func TestTheRealStacksApiGatewayRoleNameUnset(t *testing.T) {
	for what, set := range map[string]map[string]string{"the API's entry set": apiGatewayOn, "nothing set": nil} {
		t.Run(what, func(t *testing.T) {
			resources, _ := synthRealStack(t, set)
			if roles := systemAccountRoles(resources); len(roles) != 0 {
				t.Errorf("roles SystemAccountRole... %v, want none", roles)
			}
			if hasResourceOfType(resources, "AWS::ApiGateway::RestApi") {
				t.Error("a REST API")
			}
		})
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
