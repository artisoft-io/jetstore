package stack

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	"github.com/aws/aws-cdk-go/awscdk/v2/awss3"
	"github.com/aws/jsii-runtime-go"
)

// maxBucketPolicyBytes is S3's bound on a bucket policy's size.
const maxBucketPolicyBytes = 20 * 1024

// spokesJSON lists n spokes, each in an account of its own.
func spokesJSON(n int) string {
	var items []string
	for i := range n {
		items = append(items, fmt.Sprintf(`{"stack_id": "spoke-%d", "account": "%012d", "group": "Group %d"}`, i+1, 100000000000+i, i%7))
	}
	return "[" + strings.Join(items, ",") + "]"
}

// resolved is a template value as CloudFormation would send it to S3, with the
// references a bucket policy holds filled in at their longest: a 63-character bucket
// name, and the aws partition.
func resolved(t *testing.T, v any) any {
	t.Helper()
	const bucket = "a-bucket-name-of-the-longest-length-s3-accepts-sixty-three-char"
	switch x := v.(type) {
	case map[string]any:
		if j, ok := x["Fn::Join"].([]any); ok {
			var parts []string
			for _, p := range j[1].([]any) {
				parts = append(parts, resolved(t, p).(string))
			}
			return strings.Join(parts, j[0].(string))
		}
		if ref, ok := x["Ref"].(string); ok {
			switch ref {
			case "AWS::Partition":
				return "aws"
			case "AWS::AccountId":
				return "999999999999"
			}
			return bucket
		}
		if _, ok := x["Fn::GetAtt"]; ok {
			return "arn:aws:s3:::" + bucket
		}
		out := map[string]any{}
		for k, e := range x {
			out[k] = resolved(t, e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = resolved(t, e)
		}
		return out
	}
	return v
}

// hubBucketPolicy synthesises a hub of n spokes and returns its bucket policy, as S3
// would receive it, and its number of statements.
func hubBucketPolicy(t *testing.T, n int) ([]byte, int) {
	t.Helper()
	clearHubSettings(t)
	t.Setenv(transport.EnvHubEnabled, "true")
	t.Setenv(transport.EnvHubSpokesJSON, spokesJSON(n))
	stack, jsComp := newHubTestStack(t)
	jsComp.BuildHub(stack, stack, &JetstoreOneStackProps{}, alarmActionFor(stack))
	policies := resourcesOf(t, stack, "AWS::S3::BucketPolicy")
	if len(policies) != 1 {
		t.Fatalf("%d spokes: %d bucket policies, want 1", n, len(policies))
	}
	for _, p := range policies {
		doc := resolved(t, p["Properties"].(map[string]any)["PolicyDocument"])
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return b, len(doc.(map[string]any)["Statement"].([]any))
	}
	return nil, 0
}

// The hub's bucket policy has the same statements whatever the number of spokes, and
// stays well inside S3's 20 KB with a hundred spokes: each spoke adds its account to
// the three statements' principals, and nothing else.
func TestHubBucketPolicyDoesNotGrowBySpoke(t *testing.T) {
	_, one := hubBucketPolicy(t, 1)
	two, n2 := hubBucketPolicy(t, 2)
	hundred, n100 := hubBucketPolicy(t, 100)
	if one != n2 || n2 != n100 {
		t.Errorf("the policy has %d, %d and %d statements for 1, 2 and 100 spokes, want one number", one, n2, n100)
	}
	if len(hundred) >= maxBucketPolicyBytes {
		t.Errorf("with 100 spokes the bucket policy is %d bytes, S3 takes at most %d", len(hundred), maxBucketPolicyBytes)
	}
	perSpoke := (len(hundred) - len(two)) / 98
	t.Logf("bucket policy: %d bytes for 2 spokes, %d for 100, %d bytes a spoke; %d statements", len(two), len(hundred), perSpoke, n100)
	if perSpoke > 3*40 {
		t.Errorf("each spoke adds %d bytes to the bucket policy, want its account in three statements (at most %d)", perSpoke, 3*40)
	}
}

// minPolicyMarginBytes is the room the hub's bucket policy keeps below S3's bound at
// transport.MaxSpokes spokes: room for a statement added to the policy later
// without moving the cap.
const minPolicyMarginBytes = 4000

// At transport.MaxSpokes spokes, the most a hub takes, the hub's bucket policy is
// under S3's bound with minPolicyMarginBytes to spare: the measurement the cap's
// comment states (16,379 bytes on 2026-12-20, 4,101 short of 20 KB). One spoke more is
// refused before anything is built (TestHubPlanRefusesWrongSettings).
func TestHubBucketPolicyAtMaxSpokes(t *testing.T) {
	policy, _ := hubBucketPolicy(t, transport.MaxSpokes)
	margin := maxBucketPolicyBytes - len(policy)
	t.Logf("bucket policy: %d bytes for %d spokes, %d short of S3's %d", len(policy), transport.MaxSpokes, margin, maxBucketPolicyBytes)
	if margin < minPolicyMarginBytes {
		t.Errorf("with %d spokes the bucket policy is %d bytes, %d short of S3's %d; want at least %d to spare",
			transport.MaxSpokes, len(policy), margin, maxBucketPolicyBytes, minPolicyMarginBytes)
	}
}

// On a hub or a spoke the apiserver runs as a role of its own, which every policy of
// the shared EcsTaskRole is attached to as well, the ones its grants after BuildHub
// land in included, and the managed policies CDK splits off a default policy too
// large for IAM's inline size; and the hub's grants are on the apiserver's role alone.
func TestTheApiserverRoleHoldsWhatTheSharedRoleHolds(t *testing.T) {
	for _, overflow := range []bool{false, true} {
		t.Run(fmt.Sprintf("overflow=%v", overflow), func(t *testing.T) { apiserverRoleCase(t, overflow) })
	}
}

func apiserverRoleCase(t *testing.T, overflow bool) {
	clearHubSettings(t)
	t.Setenv(transport.EnvHubEnabled, "true")
	t.Setenv(transport.EnvHubSpokesJSON, twoSpokes)
	t.Setenv(transport.EnvHubStackID, "mid-hub")
	t.Setenv(transport.EnvHubBucket, spokeBucket)
	stack, jsComp := newHubTestStack(t)
	jsComp.BuildHub(stack, stack, &JetstoreOneStackProps{}, nil)
	// Grants made after BuildHub, as jetstore_one.go and the Build* after it make them.
	source := awss3.NewBucket(stack, jsii.String("SourceBucket"), nil)
	source.GrantReadWrite(jsComp.EcsTaskRole, nil)
	jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("states:StartExecution"),
		Resources: jsii.Strings("arn:aws:states:us-east-2:999999999999:stateMachine:x"),
	}))
	if overflow {
		// More than IAM's 10,240 characters of inline policy: CDK moves the excess to
		// managed policies of EcsTaskRole when it writes the template.
		for i := range 120 {
			jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
				Actions:   jsii.Strings(fmt.Sprintf("sqs:Action%d", i)),
				Resources: jsii.Strings(fmt.Sprintf("arn:aws:sqs:us-east-2:999999999999:a-queue-with-a-long-name-number-%d", i)),
			}))
		}
		jsComp.EcsTaskRole.AddManagedPolicy(awsiam.ManagedPolicy_FromAwsManagedPolicyName(jsii.String("ReadOnlyAccess")))
	}

	if jsComp.ApiserverRole() != jsComp.ApiserverTaskRole || jsComp.ApiserverTaskRole == nil {
		t.Fatal("the apiserver does not run as its own role")
	}
	var shared, own int
	for _, p := range policiesOf(t, stack) {
		onShared := slices.ContainsFunc(p.roles, func(r string) bool { return strings.HasPrefix(r, "taskRole") })
		onOwn := slices.ContainsFunc(p.roles, func(r string) bool { return strings.HasPrefix(r, "apiserverTaskRole") })
		text := asJSON(t, p.statements)
		switch {
		case onShared && !onOwn:
			t.Errorf("policy %s is the shared role's and not the apiserver's: %s", p.id, text)
		case onShared:
			shared++
			for _, want := range []string{"logs:CreateLogGroup", "states:StartExecution", "s3:GetObject*"} {
				if !overflow && !strings.Contains(text, want) {
					t.Errorf("the shared policy %s has no %s: %s", p.id, want, text)
				}
			}
			if strings.Contains(text, "spokes/") || strings.Contains(text, "cloudwatch:") || strings.Contains(text, "HubBucket") {
				t.Errorf("the shared policy %s holds the hub's grants: %s", p.id, text)
			}
		case onOwn:
			own++
			for _, s := range p.statements {
				a, r := asJSON(t, s["Action"]), asJSON(t, s["Resource"])
				if !(strings.Contains(r, "HubBucket") || strings.Contains(r, spokeBucket) || a == `"cloudwatch:DescribeAlarms"`) {
					t.Errorf("the apiserver's own policy %s grants %s on %s, which is not the hub's", p.id, a, r)
				}
			}
		}
	}
	split := 0
	for id := range resourcesOf(t, stack, "AWS::IAM::ManagedPolicy") {
		if strings.Contains(id, "Overflow") {
			split++
		}
	}
	if overflow && split == 0 {
		t.Fatal("CDK split off no managed policy: the case does not test what it says")
	}
	if shared != 1+split || own != 1 {
		t.Errorf("%d shared policies (%d split off) and %d of the apiserver's own, want the default policy and the split-off ones, and one",
			shared, split, own)
	}
	roles := resourcesOf(t, stack, "AWS::IAM::Role")
	var sharedRole, ownRole map[string]any
	for id, r := range roles {
		switch {
		case strings.HasPrefix(id, "taskRole"):
			sharedRole = r["Properties"].(map[string]any)
		case strings.HasPrefix(id, "apiserverTaskRole"):
			ownRole = r["Properties"].(map[string]any)
		}
	}
	if sharedRole == nil || ownRole == nil {
		t.Fatalf("roles %v", roles)
	}
	for _, k := range []string{"AssumeRolePolicyDocument", "ManagedPolicyArns", "PermissionsBoundary", "Policies"} {
		if a, b := asJSON(t, sharedRole[k]), asJSON(t, ownRole[k]); a != b {
			t.Errorf("the two roles' %s differ: %s and %s", k, a, b)
		}
	}
	if arns := asJSON(t, ownRole["ManagedPolicyArns"]); overflow && !strings.Contains(arns, "ReadOnlyAccess") {
		t.Errorf("the apiserver's role's managed policies are %s, want the shared role's", arns)
	}
}

// The hub's alarms watch, in the hub's namespace, the metrics the ingestion writes,
// named by jets/hub/transport with the stack's suffix, which reaches the apiserver in
// JETS_HUB_METRIC_SUFFIX; each reads a count's Maximum over a period no shorter than
// the longest ingestion cycle, with no dimension. TestMetricsAreWrittenUnderTheStacksNames
// (jets/hub/ingest) holds the ingestion to the same names.
func TestHubAlarmsWatchTheIngestionsMetrics(t *testing.T) {
	var listed []string
	for _, a := range hubAlarms {
		listed = append(listed, a.metric)
	}
	if !slices.Equal(listed, transport.HubMetrics()) {
		t.Errorf("the alarms watch %v, transport names %v", listed, transport.HubMetrics())
	}
	for _, suffix := range []string{"", "Two"} {
		clearHubSettings(t)
		t.Setenv(transport.EnvHubEnabled, "true")
		t.Setenv(transport.EnvHubSpokesJSON, twoSpokes)
		stack, jsComp := newHubTestStack(t)
		jsComp.BuildHub(stack, stack, &JetstoreOneStackProps{StackSuffix: suffix}, nil)
		var got []string
		for _, a := range resourcesOf(t, stack, "AWS::CloudWatch::Alarm") {
			p := a["Properties"].(map[string]any)
			got = append(got, p["MetricName"].(string))
			if p["Namespace"] != transport.HubMetricNamespace || p["Statistic"] != "Maximum" || p["Dimensions"] != nil ||
				p["Period"] != float64(transport.HubAlarmPeriodMin*60) || transport.HubAlarmPeriodMin < transport.MaxIngestIntervalMin {
				t.Errorf("suffix %q: alarm %v reads %v of %v/%v every %v s, dimensions %v", suffix, p["AlarmName"],
					p["Statistic"], p["Namespace"], p["MetricName"], p["Period"], p["Dimensions"])
			}
		}
		var want []string
		for _, m := range transport.HubMetrics() {
			want = append(want, transport.HubMetricName(m, suffix))
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("suffix %q: the alarms watch %v, the ingestion writes %v", suffix, got, want)
		}
		v, ok := jsComp.HubUiEnvironment[transport.EnvHubMetricSuffix]
		if (suffix == "") == ok || (ok && *v != suffix) {
			t.Errorf("suffix %q: %s on the apiserver is %v", suffix, transport.EnvHubMetricSuffix, v)
		}
	}
}

// The UI's load balancer's alarms are named with one prefix, which jetstore_one.go
// passes to AddElbAlarms and stackAlarmNames lists.
func TestTheUiElbAlarmPrefixIsWrittenOnce(t *testing.T) {
	app, err := os.ReadFile("../jetstore_one.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(app), "AddElbAlarms(stack, jetstorestack.UiElbAlarmPrefix,") || strings.Contains(string(app), `"UiElb"`) {
		t.Error(`jetstore_one.go does not name the UI's load balancer's alarms with UiElbAlarmPrefix, or writes "UiElb" itself`)
	}
	hub, err := os.ReadFile("build_hub.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(hub), `"UiElb"`) != 1 {
		t.Error(`build_hub.go writes "UiElb" other than in UiElbAlarmPrefix`)
	}
}
