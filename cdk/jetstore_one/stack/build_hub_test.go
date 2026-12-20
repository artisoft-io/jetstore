package stack

import (
	"encoding/json"
	"os"
	"slices"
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

// newHubTestStack is a stack holding what BuildHub reads: the shared task role,
// with its first grant, as jetstore_one.go makes it.
func newHubTestStack(t *testing.T) (awscdk.Stack, *JetStoreStackComponents) {
	t.Helper()
	app := awscdk.NewApp(nil)
	stack := awscdk.NewStack(app, jsii.String("HubTestStack"), &awscdk.StackProps{
		Env: &awscdk.Environment{Account: jsii.String("999999999999"), Region: jsii.String("us-east-2")},
	})
	return stack, &JetStoreStackComponents{EcsTaskRole: newSharedTaskRole(stack)}
}

// newSharedTaskRole is EcsTaskRole as jetstore_one.go makes it, with its first grant.
func newSharedTaskRole(stack awscdk.Stack) awsiam.Role {
	role := awsiam.NewRole(stack, jsii.String("taskRole"), &awsiam.RoleProps{
		AssumedBy: awsiam.NewServicePrincipal(jsii.String("ecs-tasks.amazonaws.com"), &awsiam.ServicePrincipalOpts{}),
	})
	role.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"),
		Resources: jsii.Strings("*"),
	}))
	return role
}

// rolePolicy is a policy of the template and the logical ids of the roles it is
// attached to.
type rolePolicy struct {
	id         string
	roles      []string
	statements []map[string]any
}

// policiesOf is every AWS::IAM::Policy and AWS::IAM::ManagedPolicy of the template.
func policiesOf(t *testing.T, stack awscdk.Stack) []rolePolicy {
	t.Helper()
	var out []rolePolicy
	for _, typ := range []string{"AWS::IAM::Policy", "AWS::IAM::ManagedPolicy"} {
		for id, r := range resourcesOf(t, stack, typ) {
			props, _ := r["Properties"].(map[string]any)
			p := rolePolicy{id: id}
			roles, _ := props["Roles"].([]any)
			for _, ref := range roles {
				if m, ok := ref.(map[string]any); ok {
					p.roles = append(p.roles, m["Ref"].(string))
				}
			}
			sort.Strings(p.roles)
			doc, _ := props["PolicyDocument"].(map[string]any)
			stmts, _ := doc["Statement"].([]any)
			for _, s := range stmts {
				p.statements = append(p.statements, s.(map[string]any))
			}
			out = append(out, p)
		}
	}
	return out
}

// roleStatements is every statement of the policies attached to the role whose
// logical id starts with prefix, as JSON text.
func roleStatements(t *testing.T, stack awscdk.Stack, prefix string) string {
	t.Helper()
	var out []map[string]any
	for _, p := range policiesOf(t, stack) {
		for _, r := range p.roles {
			if strings.HasPrefix(r, prefix) {
				out = append(out, p.statements...)
				break
			}
		}
	}
	return asJSON(t, out)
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
		if jsComp.HubUiEnvironment != nil || jsComp.HubBucket != nil || jsComp.ApiserverTaskRole != nil {
			t.Errorf("empty=%v: HubUiEnvironment %v, HubBucket %v and ApiserverTaskRole %v, want all nil", empty,
				jsComp.HubUiEnvironment, jsComp.HubBucket, jsComp.ApiserverTaskRole)
		}
		if jsComp.ApiserverRole() != jsComp.EcsTaskRole {
			t.Errorf("empty=%v: the apiserver does not run as EcsTaskRole", empty)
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
	write, read, list := bySid["SpokesWrite"], bySid["SpokesReadRequests"], bySid["SpokesListRequests"]
	if write == nil || read == nil || list == nil {
		t.Fatalf("statements %v", keysOf(bySid))
	}
	for _, s := range []map[string]any{write, read, list} {
		p := asJSON(t, s["Principal"])
		for _, account := range []string{"111111111111", "222222222222"} {
			if !strings.Contains(p, ":iam::"+account+":root") {
				t.Errorf("principal %s, want account %s", p, account)
			}
		}
		if strings.Count(p, ":root") != 2 || s["Effect"] != "Allow" {
			t.Errorf("statement %v: effect %v, principals %s, want the two spokes' accounts", s["Sid"], s["Effect"], p)
		}
	}
	if write["Action"] != "s3:PutObject" || read["Action"] != "s3:GetObject" || list["Action"] != "s3:ListBucket" {
		t.Errorf("actions %v, %v, %v", write["Action"], read["Action"], list["Action"])
	}
	// Each account reaches its own account's prefix only: the policy variable,
	// which S3 fills in with the caller's account, is the account segment.
	const own = "/spokes/${aws:PrincipalAccount}/*/"
	w := asJSON(t, write["Resource"])
	for _, f := range []string{"telemetry", "acks", "results"} {
		if !strings.Contains(w, own+f+"/*") {
			t.Errorf("a spoke may not write %s: %s", f, w)
		}
	}
	if strings.Contains(w, "requests") || strings.Count(w, "/spokes/") != 3 || strings.Count(w, own) != 3 {
		t.Errorf("a spoke may write beyond its three folders: %s", w)
	}
	if r := asJSON(t, read["Resource"]); !strings.Contains(r, own+"requests/*") || strings.Count(r, "/spokes/") != 1 {
		t.Errorf("a spoke reads %s, want its requests only", r)
	}
	if c := asJSON(t, list["Condition"]); c != `{"StringLike":{"s3:prefix":"spokes/${aws:PrincipalAccount}/*/requests/*"}}` {
		t.Errorf("a spoke lists under %s, want its requests only", c)
	}
	deny := bySid["SpokesWriteOnlyNewObjects"]
	if deny == nil || deny["Effect"] != "Deny" || asJSON(t, deny["Condition"]) != `{"Null":{"s3:if-none-match":"true"}}` {
		t.Errorf("the refusal of an unconditional write is %v", deny)
	}
	if p := asJSON(t, deny["Principal"]); p != `{"AWS":"*"}` {
		t.Errorf("the refusal of an unconditional write names %s, want every principal", p)
	}
	for _, s := range statementsOf(t, stack, "AWS::S3::BucketPolicy") {
		if strings.Contains(asJSON(t, s["Action"]), "Delete") && s["Effect"] == "Allow" {
			t.Errorf("a statement allows a delete: %v", s)
		}
	}

	role := roleStatements(t, stack, "apiserverTaskRole")
	for _, want := range []string{`["s3:GetObject","s3:PutObject"]`, `"s3:ListBucket"`} {
		if !strings.Contains(role, want) {
			t.Errorf("the apiserver's task role has no %s: %s", want, role)
		}
	}
	if strings.Contains(role, "Delete") {
		t.Errorf("the apiserver's task role may delete: %s", role)
	}
	if shared := roleStatements(t, stack, "taskRole"); strings.Contains(shared, "s3:") {
		t.Errorf("the shared task role holds the hub's grants: %s", shared)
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

// On a hub or a spoke the apiserver's task role has a name the stack fixes, with the
// stack's suffix and region, so an operator can put its ARN in a policy outside the
// stack before deploying; the ARN is a stack output.
func TestTheApiserverRoleIsNamedForTheStack(t *testing.T) {
	for suffix, want := range map[string]string{"": "JetsApiserverRole-us-east-2", "Uat": "JetsApiserverRoleUat-us-east-2"} {
		clearHubSettings(t)
		t.Setenv(transport.EnvHubStackID, "spoke-1")
		t.Setenv(transport.EnvHubBucket, spokeBucket)
		stack, jsComp := newHubTestStack(t)
		jsComp.BuildHub(stack, stack, &JetstoreOneStackProps{StackSuffix: suffix}, nil)
		var names []string
		for id, r := range resourcesOf(t, stack, "AWS::IAM::Role") {
			if strings.HasPrefix(id, "apiserverTaskRole") {
				names = append(names, asJSON(t, r["Properties"].(map[string]any)["RoleName"]))
			}
		}
		if len(names) != 1 || names[0] != `"`+want+`"` {
			t.Errorf("suffix %q: the apiserver's role is named %v, want %s", suffix, names, want)
		}
		outputs := *assertions.Template_FromStack(stack, nil).FindOutputs(jsii.String("ApiserverTaskRoleArn"), nil)
		out, ok := outputs["ApiserverTaskRoleArn"]
		if !ok {
			t.Errorf("suffix %q: no output ApiserverTaskRoleArn", suffix)
		} else if v := asJSON(t, (*out)["Value"]); !strings.HasPrefix(v, `{"Fn::GetAtt":["apiserverTaskRole`) || !strings.HasSuffix(v, `","Arn"]}`) {
			t.Errorf("suffix %q: the output ApiserverTaskRoleArn is %s, want the role's ARN", suffix, v)
		}
	}
}

// The role's name fits IAM's 64 characters with the longest region and a suffix of up
// to 32, and a name IAM would refuse stops the synth, naming JETS_STACK_SUFFIX.
func TestApiserverRoleNameFitsIam(t *testing.T) {
	region := jsii.String("ap-southeast-4")
	name, err := apiserverRoleName(&JetstoreOneStackProps{StackSuffix: strings.Repeat("S", 32)}, region)
	if err != nil || len(name) != maxRoleNameLen {
		t.Errorf("a 32-character suffix: %q (%d characters), %v; want a name of %d", name, len(name), err, maxRoleNameLen)
	}
	for what, suffix := range map[string]string{"a 33-character suffix": strings.Repeat("S", 33), "a suffix with a slash": "Uat/1", "a suffix with a space": "Uat 1"} {
		if name, err := apiserverRoleName(&JetstoreOneStackProps{StackSuffix: suffix}, region); err == nil || !strings.Contains(err.Error(), "JETS_STACK_SUFFIX") {
			t.Errorf("%s: %q, %v; want a refusal naming JETS_STACK_SUFFIX", what, name, err)
		}
	}
	stack := awscdk.NewStack(awscdk.NewApp(nil), jsii.String("NoRegion"), nil)
	if name, err := apiserverRoleName(&JetstoreOneStackProps{}, stack.Region()); err == nil {
		t.Errorf("a stack with no region: %q, want a refusal", name)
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
	for _, p := range policiesOf(t, stack) {
		if !slices.ContainsFunc(p.roles, func(r string) bool { return strings.HasPrefix(r, "apiserverTaskRole") }) ||
			slices.ContainsFunc(p.roles, func(r string) bool { return strings.HasPrefix(r, "taskRole") }) {
			continue
		}
		for _, s := range p.statements {
			got[asJSON(t, s["Action"])] = asJSON(t, s["Resource"]) + asJSON(t, s["Condition"])
		}
	}
	arn := "arn:aws:s3:::" + spokeBucket
	own := arn + "/spokes/999999999999/spoke-1/"
	want := map[string]string{
		`"s3:PutObject"`:              `["` + own + `telemetry/*","` + own + `acks/*","` + own + `results/*"]null`,
		`"s3:GetObject"`:              `"` + own + `requests/*"null`,
		`"s3:ListBucket"`:             `"` + arn + `"{"StringLike":{"s3:prefix":"spokes/999999999999/spoke-1/requests/*"}}`,
		`"cloudwatch:DescribeAlarms"`: `"arn:aws:cloudwatch:us-east-2:999999999999:alarm:*"null`,
	}
	if len(got) != len(want) {
		t.Errorf("the apiserver's own statements are %v, want %v", got, want)
	}
	if shared := roleStatements(t, stack, "taskRole"); strings.Contains(shared, "s3:") || strings.Contains(shared, "cloudwatch:") {
		t.Errorf("the shared task role holds the spoke's grants: %s", shared)
	}
	for action, w := range want {
		if got[action] != w {
			t.Errorf("%s on %s, want %s", action, got[action], w)
		}
	}

	env := jsComp.HubUiEnvironment
	for name, want := range map[string]string{transport.EnvHubStackID: "spoke-1", transport.EnvHubBucket: spokeBucket,
		transport.EnvHubPublishIntervalMin: "15", transport.EnvHubSelfAccount: "999999999999"} {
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
	role := roleStatements(t, stack, "apiserverTaskRole")
	if !strings.Contains(role, "arn:aws:s3:::"+spokeBucket+"/spokes/999999999999/mid-hub/telemetry/*") {
		t.Errorf("the apiserver's task role has no grant on the parent's bucket: %s", role)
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
		"more spokes than a hub takes":   {map[string]string{transport.EnvHubEnabled: "true", transport.EnvHubSpokesJSON: spokesJSON(transport.MaxSpokes + 1)}, transport.EnvHubSpokesJSON},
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
	if !strings.Contains(string(ui), "TaskRole:       jsComp.ApiserverRole(),") || strings.Count(string(ui), "TaskRole:") != 1 {
		t.Error("build_ui_service.go does not give the apiserver ApiserverRole()")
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
