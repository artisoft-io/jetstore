package stack

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/assertions"
	"github.com/aws/aws-cdk-go/awscdk/v2/awscloudwatch"
	"github.com/aws/aws-cdk-go/awscdk/v2/awscloudwatchactions"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	"github.com/aws/aws-cdk-go/awscdk/v2/awssns"
	"github.com/aws/jsii-runtime-go"
)

// hubSettingNames are every JETS_HUB_* deployment setting.
func hubSettingNames() []string {
	return append(transport.HubSettingNames(), transport.SpokeSettingNames()...)
}

// clearHubSettings unsets every hub setting for the test. unsetEnv is
// build_cpipes_lambdas_test.go's.
func clearHubSettings(t *testing.T) {
	t.Helper()
	for _, name := range hubSettingNames() {
		unsetEnv(t, name)
	}
}

// newHubTestStack is a stack holding what BuildHub reads: the shared task role.
func newHubTestStack(t *testing.T) (awscdk.Stack, *JetStoreStackComponents) {
	t.Helper()
	app := awscdk.NewApp(nil)
	stack := awscdk.NewStack(app, jsii.String("HubTestStack"), &awscdk.StackProps{
		Env: &awscdk.Environment{Account: jsii.String("999999999999"), Region: jsii.String("us-east-2")},
	})
	jsComp := &JetStoreStackComponents{
		EcsTaskRole: awsiam.NewRole(stack, jsii.String("taskRole"), &awsiam.RoleProps{
			AssumedBy: awsiam.NewServicePrincipal(jsii.String("ecs-tasks.amazonaws.com"), nil),
		}),
	}
	return stack, jsComp
}

func alarmActionFor(stack awscdk.Stack) awscloudwatch.IAlarmAction {
	return awscloudwatchactions.NewSnsAction(awssns.Topic_FromTopicArn(stack,
		jsii.String("JetStoreSnsAlarmTopic"), jsii.String(testAlarmTopicArn)))
}

// resourcesOf is the template's resources of one type, by logical id.
func resourcesOf(t *testing.T, stack awscdk.Stack, typ string) map[string]map[string]any {
	t.Helper()
	found := assertions.Template_FromStack(stack, nil).FindResources(jsii.String(typ), nil)
	out := map[string]map[string]any{}
	for id, r := range *found {
		out[id] = *r
	}
	return out
}

// statementsOf is every statement of the template's policies of one type, as JSON
// text, by Sid when it has one and by position otherwise.
func statementsOf(t *testing.T, stack awscdk.Stack, typ string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, r := range resourcesOf(t, stack, typ) {
		props, _ := r["Properties"].(map[string]any)
		doc, _ := props["PolicyDocument"].(map[string]any)
		stmts, _ := doc["Statement"].([]any)
		for _, s := range stmts {
			out = append(out, s.(map[string]any))
		}
	}
	return out
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// With no hub setting, BuildHub adds nothing to the template and nothing to the
// apiserver's environment: every stack that has never heard of the hub.
func TestHubUnsetBuildsNothing(t *testing.T) {
	for _, empty := range []bool{false, true} {
		clearHubSettings(t)
		if empty {
			for _, name := range hubSettingNames() {
				t.Setenv(name, "")
			}
		}
		before, _ := newHubTestStack(t)
		alarmActionFor(before)
		want := templateJSON(t, before)
		after, jsComp := newHubTestStack(t)
		jsComp.BuildHub(after, after, &JetstoreOneStackProps{}, alarmActionFor(after))
		if got := templateJSON(t, after); got != want {
			t.Errorf("empty=%v: the template changed:\n%s\nwant:\n%s", empty, got, want)
		}
		if jsComp.HubUiEnvironment != nil || jsComp.HubBucket != nil {
			t.Errorf("empty=%v: HubUiEnvironment %v and HubBucket %v, want both nil", empty, jsComp.HubUiEnvironment, jsComp.HubBucket)
		}
	}
}

const twoSpokes = `[{"stack_id": "spoke-1", "account": "111111111111", "group": "Line A"},
	{"stack_id": "spoke-2", "account": "222222222222"}]`

func TestHubBuildsTheBucketItsPolicyAndItsAlarms(t *testing.T) {
	clearHubSettings(t)
	t.Setenv(transport.EnvHubEnabled, "true")
	t.Setenv(transport.EnvHubSpokesJSON, twoSpokes)
	stack, jsComp := newHubTestStack(t)
	jsComp.BuildHub(stack, stack, &JetstoreOneStackProps{}, alarmActionFor(stack))

	buckets := resourcesOf(t, stack, "AWS::S3::Bucket")
	if len(buckets) != 1 {
		t.Fatalf("%d buckets, want 1", len(buckets))
	}
	for _, b := range buckets {
		if b["DeletionPolicy"] != "Retain" || b["UpdateReplacePolicy"] != "Retain" {
			t.Errorf("the bucket's policies are %v and %v, want Retain", b["DeletionPolicy"], b["UpdateReplacePolicy"])
		}
		props := b["Properties"].(map[string]any)
		text := asJSON(t, props)
		for _, want := range []string{`"BlockPublicAcls":true`, `"BlockPublicPolicy":true`, `"IgnorePublicAcls":true`,
			`"RestrictPublicBuckets":true`, `"SSEAlgorithm":"AES256"`, `"ObjectOwnership":"BucketOwnerEnforced"`} {
			if !strings.Contains(text, want) {
				t.Errorf("the bucket has no %s: %s", want, text)
			}
		}
		if _, ok := props["LifecycleConfiguration"]; ok {
			t.Errorf("the bucket has a lifecycle rule: %s", text)
		}
	}

	bySid := map[string]map[string]any{}
	var tls bool
	for _, s := range statementsOf(t, stack, "AWS::S3::BucketPolicy") {
		if sid, ok := s["Sid"].(string); ok {
			bySid[sid] = s
		}
		if c := asJSON(t, s["Condition"]); strings.Contains(c, `"aws:SecureTransport":"false"`) && s["Effect"] == "Deny" {
			tls = true
		}
	}
	if !tls {
		t.Error("no statement refuses a request without TLS")
	}
	for i, spoke := range []struct{ id, account string }{{"spoke-1", "111111111111"}, {"spoke-2", "222222222222"}} {
		n := string(rune('1' + i))
		write, read, list := bySid["Spoke"+n+"Write"], bySid["Spoke"+n+"ReadRequests"], bySid["Spoke"+n+"ListRequests"]
		if write == nil || read == nil || list == nil {
			t.Fatalf("spoke %s: statements %v", spoke.id, keysOf(bySid))
		}
		for _, s := range []map[string]any{write, read, list} {
			if p := asJSON(t, s["Principal"]); !strings.Contains(p, ":iam::"+spoke.account+":root") {
				t.Errorf("spoke %s: principal %s, want account %s", spoke.id, p, spoke.account)
			}
			if s["Effect"] != "Allow" {
				t.Errorf("spoke %s: effect %v", spoke.id, s["Effect"])
			}
		}
		if write["Action"] != "s3:PutObject" || read["Action"] != "s3:GetObject" || list["Action"] != "s3:ListBucket" {
			t.Errorf("spoke %s: actions %v, %v, %v", spoke.id, write["Action"], read["Action"], list["Action"])
		}
		w := asJSON(t, write["Resource"])
		for _, f := range []string{"telemetry", "acks", "results"} {
			if !strings.Contains(w, "/spokes/"+spoke.id+"/"+f+"/*") {
				t.Errorf("spoke %s may not write %s: %s", spoke.id, f, w)
			}
		}
		if strings.Contains(w, "requests") || strings.Count(w, "/spokes/") != 3 {
			t.Errorf("spoke %s may write beyond its three folders: %s", spoke.id, w)
		}
		if r := asJSON(t, read["Resource"]); !strings.Contains(r, "/spokes/"+spoke.id+"/requests/*") || strings.Count(r, "/spokes/") != 1 {
			t.Errorf("spoke %s reads %s, want its requests only", spoke.id, r)
		}
		if c := asJSON(t, list["Condition"]); c != `{"StringLike":{"s3:prefix":"spokes/`+spoke.id+`/requests/*"}}` {
			t.Errorf("spoke %s lists under %s, want its requests only", spoke.id, c)
		}
	}
	deny := bySid["SpokesWriteOnlyNewObjects"]
	if deny == nil || deny["Effect"] != "Deny" || asJSON(t, deny["Condition"]) != `{"Null":{"s3:if-none-match":"true"}}` {
		t.Errorf("the refusal of an unconditional write is %v", deny)
	}
	if p := asJSON(t, deny["Principal"]); !strings.Contains(p, "111111111111") || !strings.Contains(p, "222222222222") {
		t.Errorf("the refusal of an unconditional write names %s, want both spokes", p)
	}
	for _, s := range statementsOf(t, stack, "AWS::S3::BucketPolicy") {
		if strings.Contains(asJSON(t, s["Action"]), "Delete") && s["Effect"] == "Allow" {
			t.Errorf("a statement allows a delete: %v", s)
		}
	}

	role := asJSON(t, statementsOf(t, stack, "AWS::IAM::Policy"))
	for _, want := range []string{`["s3:GetObject","s3:PutObject"]`, `"s3:ListBucket"`} {
		if !strings.Contains(role, want) {
			t.Errorf("the task role has no %s: %s", want, role)
		}
	}
	if strings.Contains(role, "Delete") {
		t.Errorf("the task role may delete: %s", role)
	}

	alarms := resourcesOf(t, stack, "AWS::CloudWatch::Alarm")
	var metrics []string
	for _, a := range alarms {
		p := a["Properties"].(map[string]any)
		metrics = append(metrics, p["MetricName"].(string))
		if p["Namespace"] != "JetStore/Hub" || p["TreatMissingData"] != "notBreaching" || p["Dimensions"] != nil {
			t.Errorf("alarm %v: namespace %v, missing data %v, dimensions %v", p["AlarmName"], p["Namespace"], p["TreatMissingData"], p["Dimensions"])
		}
		if actions := asJSON(t, p["AlarmActions"]); actions != `["`+testAlarmTopicArn+`"]` {
			t.Errorf("alarm %v sends to %s", p["AlarmName"], actions)
		}
	}
	sort.Strings(metrics)
	if strings.Join(metrics, ",") != "FailedRuns,FiringAlarms,SilentSpokes" {
		t.Errorf("alarms on %v, want FailedRuns, FiringAlarms and SilentSpokes", metrics)
	}

	env := jsComp.HubUiEnvironment
	if v := env[transport.EnvHubEnabled]; v == nil || *v != "true" {
		t.Errorf("JETS_HUB_ENABLED on the apiserver is %v", v)
	}
	if v := env[transport.EnvHubSpokesJSON]; v == nil || *v != twoSpokes {
		t.Errorf("JETS_HUB_SPOKES_JSON on the apiserver is %v", v)
	}
	if env[transport.EnvHubSelfBucket] == nil {
		t.Error("no JETS_HUB_SELF_BUCKET on the apiserver")
	}
	for _, name := range []string{transport.EnvHubSilentAfterMin, transport.EnvHubForwardKinds, transport.EnvHubStackID, transport.EnvHubBucket} {
		if _, ok := env[name]; ok {
			t.Errorf("%s is on the apiserver though it is not set", name)
		}
	}
}

const spokeBucket = "parent-hub-bucket"

func TestSpokeGrantsItsOwnPrefixOnly(t *testing.T) {
	clearHubSettings(t)
	t.Setenv(transport.EnvHubStackID, "spoke-1")
	t.Setenv(transport.EnvHubBucket, spokeBucket)
	t.Setenv(transport.EnvHubPublishIntervalMin, "15")
	stack, jsComp := newHubTestStack(t)
	jsComp.BuildHub(stack, stack, &JetstoreOneStackProps{}, alarmActionFor(stack))

	if n := len(resourcesOf(t, stack, "AWS::S3::Bucket")) + len(resourcesOf(t, stack, "AWS::CloudWatch::Alarm")); n != 0 {
		t.Errorf("a spoke built %d buckets or alarms, want none", n)
	}
	got := map[string]string{}
	for _, s := range statementsOf(t, stack, "AWS::IAM::Policy") {
		got[asJSON(t, s["Action"])] = asJSON(t, s["Resource"]) + asJSON(t, s["Condition"])
	}
	arn := "arn:aws:s3:::" + spokeBucket
	want := map[string]string{
		`"s3:PutObject"`:              `["` + arn + `/spokes/spoke-1/telemetry/*","` + arn + `/spokes/spoke-1/acks/*","` + arn + `/spokes/spoke-1/results/*"]null`,
		`"s3:GetObject"`:              `"` + arn + `/spokes/spoke-1/requests/*"null`,
		`"s3:ListBucket"`:             `"` + arn + `"{"StringLike":{"s3:prefix":"spokes/spoke-1/requests/*"}}`,
		`"cloudwatch:DescribeAlarms"`: `"arn:aws:cloudwatch:us-east-2:999999999999:alarm:*"null`,
	}
	if len(got) != len(want) {
		t.Errorf("the task role's statements are %v, want %v", got, want)
	}
	for action, w := range want {
		if got[action] != w {
			t.Errorf("%s on %s, want %s", action, got[action], w)
		}
	}

	env := jsComp.HubUiEnvironment
	for name, want := range map[string]string{transport.EnvHubStackID: "spoke-1", transport.EnvHubBucket: spokeBucket,
		transport.EnvHubPublishIntervalMin: "15"} {
		if v := env[name]; v == nil || *v != want {
			t.Errorf("%s on the apiserver is %v, want %s", name, v, want)
		}
	}
	for _, name := range []string{transport.EnvHubEnabled, transport.EnvHubSelfBucket, transport.EnvHubBucketRegion,
		transport.EnvHubPollIntervalMin, transport.EnvHubNoAcoData} {
		if _, ok := env[name]; ok {
			t.Errorf("%s is on the apiserver though it is not set", name)
		}
	}
}

// A hub that is a spoke of another hub builds its own bucket and grants its
// parent's, and its apiserver carries both sides' settings.
func TestAHubThatIsASpoke(t *testing.T) {
	clearHubSettings(t)
	t.Setenv(transport.EnvHubEnabled, "true")
	t.Setenv(transport.EnvHubSpokesJSON, twoSpokes)
	t.Setenv(transport.EnvHubForwardKinds, "run_summary")
	t.Setenv(transport.EnvHubStackID, "mid-hub")
	t.Setenv(transport.EnvHubBucket, spokeBucket)
	t.Setenv(transport.EnvHubBucketRegion, "us-west-2")
	stack, jsComp := newHubTestStack(t)
	jsComp.BuildHub(stack, stack, &JetstoreOneStackProps{}, nil)
	if len(resourcesOf(t, stack, "AWS::S3::Bucket")) != 1 {
		t.Error("no hub bucket")
	}
	role := asJSON(t, statementsOf(t, stack, "AWS::IAM::Policy"))
	if !strings.Contains(role, "arn:aws:s3:::"+spokeBucket+"/spokes/mid-hub/telemetry/*") {
		t.Errorf("the task role has no grant on the parent's bucket: %s", role)
	}
	for _, name := range []string{transport.EnvHubEnabled, transport.EnvHubSpokesJSON, transport.EnvHubForwardKinds,
		transport.EnvHubSelfBucket, transport.EnvHubStackID, transport.EnvHubBucket, transport.EnvHubBucketRegion} {
		if jsComp.HubUiEnvironment[name] == nil {
			t.Errorf("no %s on the apiserver", name)
		}
	}
	for _, a := range resourcesOf(t, stack, "AWS::CloudWatch::Alarm") {
		if _, ok := a["Properties"].(map[string]any)["AlarmActions"]; ok {
			t.Error("an alarm has an action without a topic")
		}
	}
}

// Wrong settings stop the synth with a message naming the setting.
func TestHubPlanRefusesWrongSettings(t *testing.T) {
	for what, tc := range map[string]struct {
		set  map[string]string
		name string
	}{
		"a hub with no spokes list":      {map[string]string{transport.EnvHubEnabled: "true"}, transport.EnvHubSpokesJSON},
		"a malformed spokes list":        {map[string]string{transport.EnvHubEnabled: "true", transport.EnvHubSpokesJSON: `[{"stack_id": "x"`}, transport.EnvHubSpokesJSON},
		"a spoke with no stack_id":       {map[string]string{transport.EnvHubBucket: spokeBucket}, transport.EnvHubStackID},
		"a spoke with no bucket":         {map[string]string{transport.EnvHubStackID: "spoke-1"}, transport.EnvHubBucket},
		"an account listed twice":        {map[string]string{transport.EnvHubEnabled: "true", transport.EnvHubSpokesJSON: `[{"stack_id": "a", "account": "111111111111"}, {"stack_id": "b", "account": "111111111111"}]`}, transport.EnvHubSpokesJSON},
		"enabled that is not true/false": {map[string]string{transport.EnvHubEnabled: "1"}, transport.EnvHubEnabled},
	} {
		t.Run(what, func(t *testing.T) {
			clearHubSettings(t)
			for k, v := range tc.set {
				t.Setenv(k, v)
			}
			_, err := hubPlanFromEnv()
			if err == nil || !strings.Contains(err.Error(), tc.name) {
				t.Errorf("hubPlanFromEnv gave %v, want an error naming %s", err, tc.name)
			}
		})
	}
}

// The apiserver gets HubUiEnvironment, and BuildHub runs before BuildUiService
// reads it. Source-level, for the reason TestBothEnvironmentsAddThePurgeSettings
// gives: what the container gets is decided by a synth this test cannot run.
func TestBuildHubReachesTheApiserver(t *testing.T) {
	ui, err := os.ReadFile("build_ui_service.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ui), "for k, v := range jsComp.HubUiEnvironment {\n\t\tuiEnvironment[k] = v") {
		t.Error("build_ui_service.go does not put HubUiEnvironment on uiEnvironment")
	}
	app, err := os.ReadFile("../jetstore_one.go")
	if err != nil {
		t.Fatal(err)
	}
	hub := strings.Index(string(app), "jsComp.BuildHub(scope, stack, props, alarmAction)")
	uiService := strings.Index(string(app), "jsComp.BuildUiService(scope, stack, props)")
	if hub < 0 || uiService < 0 || hub > uiService {
		t.Errorf("jetstore_one.go calls BuildHub at %d and BuildUiService at %d; BuildHub must come first", hub, uiService)
	}
}

func keysOf(m map[string]map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
