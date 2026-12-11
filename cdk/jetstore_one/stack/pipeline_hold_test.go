package stack

import "testing"

// The hold's parameter name is built twice: here, for the components' environment and
// the IAM grants, and in scripts/upgrade_db_platform.sh, which sets and clears it. This
// pins the form both build, so a change here fails until the script is changed too.
func TestPipelineHoldParameterName(t *testing.T) {
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCOUNT", "123456789012")
	for _, c := range []struct{ suffix, name string }{
		{"", "/jetstore/pipelineHold"},
		{"QA", "/jetstore/pipelineHoldQA"},
	} {
		props := &JetstoreOneStackProps{StackSuffix: c.suffix}
		if got := props.PipelineHoldParameterName(); got != c.name {
			t.Errorf("suffix %q: name %q, want %q", c.suffix, got, c.name)
		}
		if got, want := props.PipelineHoldParameterArn(), "arn:aws:ssm:us-east-1:123456789012:parameter"+c.name; got != want {
			t.Errorf("suffix %q: ARN %q, want %q", c.suffix, got, want)
		}
	}
}
