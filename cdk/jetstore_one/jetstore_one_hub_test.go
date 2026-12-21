package main

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	jetstorestack "github.com/artisoft-io/jetstore/cdk/jetstore_one/stack"
	hubtransport "github.com/artisoft-io/jetstore/jets/hub/transport"
	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/assertions"
	jsii "github.com/aws/jsii-runtime-go"
)

// The whole stack, synthesised as main synthesises it, with the hub on and off.
//
// stack/build_hub_scale_test.go's TestTheApiserverRoleHoldsWhatTheSharedRoleHolds
// proves the role copy (newApiserverTaskRole) on a test stack holding a shared role and
// a few grants. These tests prove it on NewJetstoreOneStack, where EcsTaskRole takes the
// grants of every Build* after BuildHub. Synth needs no network and no AWS credentials
// here: the environment below sets no JETS_GIT_ACCESS (so getGithubIps does not call
// GitHub) and no JETS_VPC_ID (so no VPC is looked up), the database engine version is
// resolved as main resolves it when it cannot read the cluster (LookupDbEngineVersion is
// main's, not the stack's), and the context aws:cdk:bundling-stacks, an empty list,
// tells CDK to bundle no Lambda, so no Go is compiled.

// realStackEnv is a plausible set of the variables main requires
// (the "Expected Env Variables" block), for an account that does not exist.
var realStackEnv = map[string]string{
	"AWS_ACCOUNT":                          "999999999999",
	"AWS_REGION":                           "us-east-2",
	"AWS_PREFIX_LIST_ROUTE53_HEALTH_CHECK": "pl-11111111",
	"AWS_PREFIX_LIST_S3":                   "pl-22222222",
	"JETS_s3_INPUT_PREFIX":                 "input",
	"JETS_s3_OUTPUT_PREFIX":                "output",
	"WORKSPACES_HOME":                      "/go/work/workspaces",
	"WORKSPACE":                            "test_ws",
	"WORKSPACE_BRANCH":                     "main",
	"JETS_ECR_REPO_ARN":                    "arn:aws:ecr:us-east-2:999999999999:repository/jetstore",
	"JETS_IMAGE_TAG":                       "test",
	"CPIPES_ECR_REPO_ARN":                  "arn:aws:ecr:us-east-2:999999999999:repository/jetstore-cpipes",
	"CPIPES_IMAGE_TAG":                     "test",
}

// realStackUnset are variables that would take the synth to the network, or change
// what it builds, when the shell running the test has them set. Every variable a test's
// shape sets is one of them (or of realStackEnv, or a hub or spoke setting), which
// synthRealStackWith checks: each synth sets them all empty first, so a shape cannot carry
// a value into the next synth of the same test.
var realStackUnset = []string{"CPIPES_LAMBDA_ECR_REPO_ARN", "JETS_GIT_ACCESS", "JETS_VPC_ID", "JETS_STACK_ID", "JETS_STACK_SUFFIX", "JETS_BUCKET_NAME",
	"JETS_API_GATEWAY_LAMBDA_ENTRY", "JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY", "JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY",
	"JETS_SNS_ALARM_TOPIC_ARN", "DEPLOY_CPIPES_NATIVE", "JETS_ELB_MODE", "JETS_CERT_ARN", "BASTION_HOST_KEYPAIR_NAME",
	"JETS_CPIPES_NODE_LAMBDA_ENTRY", "JETS_REGISTER_KEY_LAMBDA_ENTRY", "JETS_API_GATEWAY_EXEC_ROLE_NAME",
	"JETS_API_GATEWAY_DEPLOY_TEST_LAMBDA", "JETS_API_GATEWAY_EXTERNAL_ROLES_ARN", "JETS_API_GATEWAY_RESOURCE_POLICY_JSON",
	"JETS_API_GATEWAY_CODECOMMIT_REPO_ARN", "JETS_API_GATEWAY_LAMBDA_ASSUME_ROLE_ARN",
	"JETS_SKIP_REPORTS_SM", "JETS_VPC_ENDPOINTS_EXCLUDE", "DEPLOY_CPIPES_PYTHON", "CPIPES_PYTHON_LAMBDA_ECR_REPO_ARN",
	"CPIPES_PYTHON_LAMBDA_IMAGE_TAG", "JETS_UI_HEALTH_CHECK_GRACE_PERIOD_SEC",
	"JETS_S3_KMS_KEY_ARN", "EXTERNAL_S3_KMS_KEY_ARN", "EXTERNAL_BUCKETS", "EXTERNAL_SQS_ARN", "JETS_s3_RUN_MANIFEST_PREFIX",
	"JETS_S3_LIFECYCLE_JSON"}

// synthOptions are what synthRealStackWith does beyond synthRealStack.
type synthOptions struct {
	// bundle bundles the stack's Go Lambdas (a go build of each, about ten seconds with a
	// warm build cache), so a Lambda's S3Key is the hash of the code built from its entry,
	// and records each asset's aws:asset:path, as cdk synth does. Unbundled, a Lambda's
	// S3Key is a hash of its construct path and its entry leaves no mark on the template.
	bundle bool
	// unset are variables made genuinely unset rather than present and empty.
	unset []string
}

// synthRealStack synthesises NewJetstoreOneStack with realStackEnv and set, and returns
// its template's resources and outputs.
func synthRealStack(t *testing.T, set map[string]string) (resources, outputs map[string]map[string]any) {
	t.Helper()
	return synthRealStackWith(t, set, synthOptions{})
}

// synthRealStackWith is synthRealStack with opts.
func synthRealStackWith(t *testing.T, set map[string]string, opts synthOptions) (resources, outputs map[string]map[string]any) {
	t.Helper()
	cleared := append(slices.Clone(realStackUnset), append(hubtransport.HubSettingNames(), hubtransport.SpokeSettingNames()...)...)
	for _, name := range append(slices.Sorted(maps.Keys(set)), opts.unset...) {
		if _, required := realStackEnv[name]; !required && !slices.Contains(cleared, name) {
			t.Fatalf("the shape sets %s, which is not in realStackUnset: a synth after this one in the same test would inherit it", name)
		}
	}
	for _, name := range cleared {
		t.Setenv(name, "")
	}
	for k, v := range realStackEnv {
		t.Setenv(k, v)
	}
	for k, v := range set {
		t.Setenv(k, v)
	}
	for _, name := range opts.unset {
		t.Setenv(name, "") // so that the cleanup restores it
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	dbVersion, _, err := jetstorestack.ResolveDbVersion("", "")
	if err != nil {
		t.Fatal(err)
	}
	context := map[string]any{"aws:cdk:bundling-stacks": []string{}}
	if opts.bundle {
		context = map[string]any{"aws:cdk:bundling-stacks": []string{"**"}, "aws:cdk:enable-asset-metadata": true}
	}
	app := awscdk.NewApp(&awscdk.AppProps{Context: &context, Outdir: jsii.String(t.TempDir())})
	minCap, maxCap, cpu := 0.5, 6.0, 60.0
	stack := NewJetstoreOneStack(app, "JetstoreOneStack", &jetstorestack.JetstoreOneStackProps{
		StackProps: awscdk.StackProps{
			Env: &awscdk.Environment{Account: jsii.String(realStackEnv["AWS_ACCOUNT"]), Region: jsii.String(realStackEnv["AWS_REGION"])},
		},
		StackId:                      "JetstoreOneStack",
		DbMinCapacity:                &minCap,
		DbMaxCapacity:                &maxCap,
		DbEngineVersion:              dbVersion,
		CpuUtilizationAlarmThreshold: &cpu,
	})
	var tmpl struct {
		Resources map[string]map[string]any
		Outputs   map[string]map[string]any
	}
	b, err := json.Marshal(assertions.Template_FromStack(stack, nil).ToJSON())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &tmpl); err != nil {
		t.Fatal(err)
	}
	return tmpl.Resources, tmpl.Outputs
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// roleRefs are the logical ids of the roles a policy is attached to.
func roleRefs(props map[string]any) []string {
	var out []string
	roles, _ := props["Roles"].([]any)
	for _, r := range roles {
		if m, ok := r.(map[string]any); ok {
			if ref, ok := m["Ref"].(string); ok {
				out = append(out, ref)
			}
		}
	}
	sort.Strings(out)
	return out
}

// rolesOf are the template's roles whose logical id starts with prefix.
func rolesOf(resources map[string]map[string]any, prefix string) []string {
	var out []string
	for id, r := range resources {
		if r["Type"] == "AWS::IAM::Role" && strings.HasPrefix(id, prefix) {
			out = append(out, id)
		}
	}
	return out
}

// uiTaskRole is the TaskRoleArn of the apiserver's task definition, the one whose
// container is the UI service's (BuildUiService).
func uiTaskRole(t *testing.T, resources map[string]map[string]any) string {
	t.Helper()
	var found []string
	for id, r := range resources {
		if r["Type"] == "AWS::ECS::TaskDefinition" && strings.HasPrefix(id, "uiTaskDefinition") {
			found = append(found, jsonText(t, r["Properties"].(map[string]any)["TaskRoleArn"]))
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d apiserver task definitions (uiTaskDefinition...), want 1", len(found))
	}
	return found[0]
}

// With the hub on, the apiserver of the whole stack runs as its own role, and every
// policy attached to EcsTaskRole, from every Build* of the stack, is attached to it too;
// the two roles have the same managed policies and trust; and the hub's grants are the
// apiserver's alone.
func TestTheRealStacksApiserverRoleHoldsWhatTheSharedRoleHolds(t *testing.T) {
	resources, outputs := synthRealStack(t, map[string]string{
		hubtransport.EnvHubEnabled:    "true",
		hubtransport.EnvHubSpokesJSON: `[{"stack_id": "spoke-1", "account": "111111111111"}]`,
		hubtransport.EnvHubStackID:    "mid-hub",
		hubtransport.EnvHubBucket:     "parent-hub-bucket",
	})
	shared, own := rolesOf(resources, "taskRole"), rolesOf(resources, "apiserverTaskRole")
	if len(shared) != 1 || len(own) != 1 {
		t.Fatalf("roles taskRole... %v and apiserverTaskRole... %v, want one each", shared, own)
	}
	if got := uiTaskRole(t, resources); got != `{"Fn::GetAtt":["`+own[0]+`","Arn"]}` {
		t.Errorf("the apiserver's task definition runs as %s, want %s", got, own[0])
	}
	if name := resources[own[0]]["Properties"].(map[string]any)["RoleName"]; name != "JetsApiserverRole-us-east-2" {
		t.Errorf("the apiserver's role is named %v", name)
	}
	if _, ok := outputs["ApiserverTaskRoleArn"]; !ok {
		t.Error("no output ApiserverTaskRoleArn")
	}

	var onShared, split, hubPolicies, statements int
	for id, r := range resources {
		if r["Type"] != "AWS::IAM::Policy" && r["Type"] != "AWS::IAM::ManagedPolicy" {
			continue
		}
		props := r["Properties"].(map[string]any)
		roles := roleRefs(props)
		text := jsonText(t, props["PolicyDocument"])
		hasShared, hasOwn := slices.Contains(roles, shared[0]), slices.Contains(roles, own[0])
		switch {
		case hasShared && !hasOwn:
			t.Errorf("policy %s is EcsTaskRole's and not the apiserver's", id)
		case hasShared:
			onShared++
			statements += len(props["PolicyDocument"].(map[string]any)["Statement"].([]any))
			if strings.Contains(id, "Overflow") {
				split++
			}
			if strings.Contains(text, "spokes/") || strings.Contains(text, "HubBucket") || strings.Contains(text, "cloudwatch:DescribeAlarms") {
				t.Errorf("EcsTaskRole's policy %s holds the hub's grants", id)
			}
		case hasOwn:
			hubPolicies++
			if !strings.Contains(id, "apiserverHubPolicy") {
				t.Errorf("policy %s is the apiserver's alone and is not the hub's grants", id)
			}
		}
	}
	if onShared == 0 || hubPolicies != 1 {
		t.Errorf("%d policies shared by the two roles, %d the apiserver's alone; want at least one, and one", onShared, hubPolicies)
	}
	t.Logf("the real stack: %d resources; %d policies on EcsTaskRole, %d statements, all on the apiserver's role too (%d split off by CDK)",
		len(resources), onShared, statements, split)
	// Grants made to EcsTaskRole after BuildHub reach the apiserver: the cpipes state
	// machine's start and the pipeline hold's parameter, both granted in jetstore_one.go
	// after BuildHub.
	sharedText := ""
	for _, r := range resources {
		if r["Type"] == "AWS::IAM::Policy" && slices.Contains(roleRefs(r["Properties"].(map[string]any)), own[0]) {
			sharedText += jsonText(t, r["Properties"])
		}
	}
	for _, want := range []string{"states:StartExecution", "ssm:GetParameter"} {
		if !strings.Contains(sharedText, want) {
			t.Errorf("the apiserver's role has no %s from EcsTaskRole's policy", want)
		}
	}

	sharedProps := resources[shared[0]]["Properties"].(map[string]any)
	ownProps := resources[own[0]]["Properties"].(map[string]any)
	for _, k := range []string{"AssumeRolePolicyDocument", "ManagedPolicyArns", "PermissionsBoundary", "Policies"} {
		if a, b := jsonText(t, sharedProps[k]), jsonText(t, ownProps[k]); a != b {
			t.Errorf("the two roles' %s differ: %s and %s", k, a, b)
		}
	}
}

// With no hub setting, the whole stack has no apiserver role and no output for it, and
// the apiserver runs as EcsTaskRole, as before the hub.
func TestTheRealStackWithoutAHubHasNoApiserverRole(t *testing.T) {
	resources, outputs := synthRealStack(t, nil)
	shared := rolesOf(resources, "taskRole")
	if own := rolesOf(resources, "apiserverTaskRole"); len(own) != 0 || len(shared) != 1 {
		t.Fatalf("roles apiserverTaskRole... %v and taskRole... %v, want none and one", own, shared)
	}
	if got := uiTaskRole(t, resources); got != `{"Fn::GetAtt":["`+shared[0]+`","Arn"]}` {
		t.Errorf("the apiserver's task definition runs as %s, want EcsTaskRole, %s", got, shared[0])
	}
	for _, name := range []string{"ApiserverTaskRoleArn", "HubBucketName"} {
		if _, ok := outputs[name]; ok {
			t.Errorf("output %s without a hub", name)
		}
	}
	for id, r := range resources {
		if strings.Contains(id, "apiserverHubPolicy") || strings.Contains(id, "HubBucket") {
			t.Errorf("resource %s (%v) without a hub", id, r["Type"])
		}
	}
}
