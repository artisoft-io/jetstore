package stack

import (
	"strings"
	"testing"
)

// JETS_API_GATEWAY_EXEC_ROLE_NAME is refused at synth when IAM would refuse it, with the
// variable named, and a name IAM takes passes unchanged (BuildApiLambdas uses the value
// itself, not a copy apiGatewayExecRoleName returns, so a valid name cannot be altered).
func TestApiGatewayExecRoleNameRefusesWhatIamRefuses(t *testing.T) {
	for what, name := range map[string]string{
		"65 characters":              strings.Repeat("R", 65),
		"a space":                    "Jets Api Role",
		"a slash":                    "jets/ApiRole",
		"a colon":                    "jets:ApiRole",
		"a letter IAM does not take": "JetsApiRolé",
	} {
		err := apiGatewayExecRoleName(name)
		if err == nil || !strings.Contains(err.Error(), "JETS_API_GATEWAY_EXEC_ROLE_NAME") || !strings.Contains(err.Error(), "IAM refuses") {
			t.Errorf("%s (%q): %v; want a refusal naming JETS_API_GATEWAY_EXEC_ROLE_NAME", what, name, err)
		}
	}
	for what, name := range map[string]string{
		"64 characters":             strings.Repeat("R", 64),
		"every character IAM takes": "Jets_Api-Role+Uat=1,a.b@c",
		"one character":             "R",
	} {
		if err := apiGatewayExecRoleName(name); err != nil {
			t.Errorf("%s (%q): %v; want it taken", what, name, err)
		}
	}
}
