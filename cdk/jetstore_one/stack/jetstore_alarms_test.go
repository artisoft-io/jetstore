package stack

import (
	"reflect"
	"sort"
	"testing"

	"github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/assertions"
	"github.com/aws/aws-cdk-go/awscdk/v2/awscloudwatch"
	"github.com/aws/aws-cdk-go/awscdk/v2/awscloudwatchactions"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslambda"
	"github.com/aws/aws-cdk-go/awscdk/v2/awssecretsmanager"
	"github.com/aws/aws-cdk-go/awscdk/v2/awssns"
	"github.com/aws/jsii-runtime-go"
)

const testAlarmTopicArn = "arn:aws:sns:us-east-2:111111111111:test-alarm-topic"

// newAlarmTestStack returns an empty stack and a components value holding two inline Lambdas,
// one in a scheduled field, one in an event-driven field and one in an excluded field. Inline Python code is used rather
// than a Go function so the synth bundles nothing.
func newAlarmTestStack(t *testing.T) (awscdk.Stack, *JetStoreStackComponents) {
	t.Helper()
	app := awscdk.NewApp(nil)
	stack := awscdk.NewStack(app, jsii.String("AlarmTestStack"), &awscdk.StackProps{
		Env: &awscdk.Environment{Account: jsii.String("111111111111"), Region: jsii.String("us-east-2")},
	})
	fn := func(id string) awslambda.Function {
		return awslambda.NewFunction(stack, jsii.String(id), &awslambda.FunctionProps{
			Runtime: awslambda.Runtime_PYTHON_3_12(),
			Handler: jsii.String("index.handler"),
			Code:    awslambda.Code_FromInline(jsii.String("def handler(event, context):\n    return None\n")),
		})
	}
	// CpipesNodeLambda is excluded (its failure is recorded by the state machine's status
	// update), so it is built here to show an excluded Lambda gets no alarm.
	jsComp := &JetStoreStackComponents{
		PurgeDataLambda:     fn("PurgeDataLambda"),
		RegisterKeyV2Lambda: fn("registerKeyV2"),
		CpipesNodeLambda:    fn("CpipesNodeLambda"),
	}
	return stack, jsComp
}

func lambdaErrorAlarmsIn(t *testing.T, template assertions.Template) map[string]map[string]any {
	t.Helper()
	found := template.FindResources(jsii.String("AWS::CloudWatch::Alarm"), map[string]any{
		"Properties": map[string]any{"MetricName": "Errors", "Namespace": "AWS/Lambda"},
	})
	byName := map[string]map[string]any{}
	for _, resource := range *found {
		props, _ := (*resource)["Properties"].(map[string]any)
		name, _ := props["AlarmName"].(string)
		byName[name] = props
	}
	return byName
}

// With an alarm topic, each built Lambda that is not excluded has one alarm on its Errors metric,
// sent to the topic; an excluded Lambda and an unbuilt one (a nil field) have none.
func TestLambdaErrorAlarmsWithTopic(t *testing.T) {
	stack, jsComp := newAlarmTestStack(t)
	action := awscloudwatchactions.NewSnsAction(awssns.Topic_FromTopicArn(stack,
		jsii.String("JetStoreSnsAlarmTopic"), jsii.String(testAlarmTopicArn)))
	jsComp.AddLambdaErrorAlarms(stack, action, &JetstoreOneStackProps{})

	template := assertions.Template_FromStack(stack, nil)
	alarms := lambdaErrorAlarmsIn(t, template)
	if len(alarms) != 2 {
		t.Fatalf("got %d Lambda Errors alarms %v, want 2 (one per built Lambda that is not excluded)", len(alarms), keys(alarms))
	}
	want := map[string]float64{
		"PurgeDataLambdaErrors":     3600,
		"RegisterKeyV2LambdaErrors": 300,
	}
	for name, period := range want {
		props, ok := alarms[name]
		if !ok {
			t.Errorf("no alarm named %s; have %v", name, keys(alarms))
			continue
		}
		if got := props["Period"]; got != period {
			t.Errorf("%s: Period %v, want %v", name, got, period)
		}
		checkAnyError(t, name, props)
		actions, _ := props["AlarmActions"].([]any)
		if len(actions) != 1 || actions[0] != testAlarmTopicArn {
			t.Errorf("%s: AlarmActions %v, want [%s]", name, actions, testAlarmTopicArn)
		}
	}
}

// Without an alarm topic the alarms still exist, as every other alarm in the stack does, and
// carry no action.
func TestLambdaErrorAlarmsWithoutTopic(t *testing.T) {
	stack, jsComp := newAlarmTestStack(t)
	var action awscloudwatch.IAlarmAction
	jsComp.AddLambdaErrorAlarms(stack, action, &JetstoreOneStackProps{})

	alarms := lambdaErrorAlarmsIn(t, assertions.Template_FromStack(stack, nil))
	if len(alarms) != 2 {
		t.Fatalf("got %d Lambda Errors alarms %v, want 2", len(alarms), keys(alarms))
	}
	for name, props := range alarms {
		checkAnyError(t, name, props)
		if actions, ok := props["AlarmActions"]; ok {
			t.Errorf("%s: AlarmActions %v, want none without a topic", name, actions)
		}
	}
}

// The alarm names take the stack suffix, so a second stack in the account does not collide.
func TestLambdaErrorAlarmsTakeTheStackSuffix(t *testing.T) {
	stack, jsComp := newAlarmTestStack(t)
	jsComp.AddLambdaErrorAlarms(stack, nil, &JetstoreOneStackProps{StackSuffix: "Two"})
	alarms := lambdaErrorAlarmsIn(t, assertions.Template_FromStack(stack, nil))
	if _, ok := alarms["PurgeDataLambdaErrorsTwo"]; !ok {
		t.Errorf("no alarm named PurgeDataLambdaErrorsTwo; have %v", keys(alarms))
	}
}

func checkAnyError(t *testing.T, name string, props map[string]any) {
	t.Helper()
	checks := map[string]any{
		"Statistic":          "Sum",
		"Threshold":          float64(1),
		"EvaluationPeriods":  float64(1),
		"DatapointsToAlarm":  float64(1),
		"ComparisonOperator": "GreaterThanOrEqualToThreshold",
		"TreatMissingData":   "notBreaching",
	}
	for key, want := range checks {
		if got := props[key]; got != want {
			t.Errorf("%s: %s %v, want %v", name, key, got, want)
		}
	}
}

// Every Lambda field of JetStoreStackComponents is either alarmed or excluded with a reason, so
// a Lambda added to the components without a decision fails here rather than going unwatched.
func TestEveryLambdaFieldIsAlarmedOrExcluded(t *testing.T) {
	ifunction := reflect.TypeOf((*awslambda.IFunction)(nil)).Elem()
	components := reflect.TypeOf(JetStoreStackComponents{})
	alarmed := map[string]bool{}
	for _, la := range (&JetStoreStackComponents{}).lambdaErrorAlarms() {
		if alarmed[la.Field] {
			t.Errorf("%s is listed twice", la.Field)
		}
		alarmed[la.Field] = true
		if _, ok := components.FieldByName(la.Field); !ok {
			t.Errorf("%s is alarmed but is not a field of JetStoreStackComponents", la.Field)
		}
		if _, ok := lambdaErrorAlarmExcluded[la.Field]; ok {
			t.Errorf("%s is both alarmed and excluded", la.Field)
		}
		if la.Function != nil {
			t.Errorf("%s: a zero components value gave a non-nil function", la.Field)
		}
	}
	for i := 0; i < components.NumField(); i++ {
		f := components.Field(i)
		if !f.Type.Implements(ifunction) {
			continue
		}
		_, excluded := lambdaErrorAlarmExcluded[f.Name]
		if !alarmed[f.Name] && !excluded {
			t.Errorf("Lambda field %s has no Errors alarm and is not in lambdaErrorAlarmExcluded", f.Name)
		}
	}
}

func keys(m map[string]map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func rotationRulesIn(t *testing.T, template assertions.Template) map[string]map[string]any {
	t.Helper()
	found := template.FindResources(jsii.String("AWS::Events::Rule"), nil)
	out := map[string]map[string]any{}
	for id, resource := range *found {
		props, _ := (*resource)["Properties"].(map[string]any)
		out[id] = props
	}
	return out
}

// newRuleTestStack returns a stack holding two secrets, the stack's own as the rule sees them.
func newRuleTestStack(t *testing.T) (awscdk.Stack, []awssecretsmanager.ISecret) {
	t.Helper()
	app := awscdk.NewApp(nil)
	stack := awscdk.NewStack(app, jsii.String("RuleTestStack"), &awscdk.StackProps{
		Env: &awscdk.Environment{Account: jsii.String("111111111111"), Region: jsii.String("us-east-2")},
	})
	return stack, []awssecretsmanager.ISecret{
		awssecretsmanager.NewSecret(stack, jsii.String("FirstSecret"), nil),
		awssecretsmanager.NewSecret(stack, jsii.String("SecondSecret"), nil),
	}
}

// refsTo is the logical ids of the stack's resources of type typ, sorted: a secret's ARN is
// its Ref in the template.
func refsTo(t *testing.T, template assertions.Template, typ string) []any {
	t.Helper()
	ids := []string{}
	for id := range *template.FindResources(jsii.String(typ), nil) {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := []any{}
	for _, id := range ids {
		out = append(out, map[string]any{"Ref": id})
	}
	return out
}

// With an alarm topic, one rule matches Secrets Manager's RotationFailed entries for the
// stack's secrets, by their ARNs on additionalEventData.SecretId, and sends them to the topic
// with a role of its own, since an imported topic's policy cannot be changed here.
func TestSecretRotationFailedRuleWithTopic(t *testing.T) {
	stack, secrets := newRuleTestStack(t)
	topic := awssns.Topic_FromTopicArn(stack, jsii.String("JetStoreSnsAlarmTopic"), jsii.String(testAlarmTopicArn))
	AddSecretRotationFailedRule(stack, topic, secrets, &JetstoreOneStackProps{StackSuffix: "Two"})

	template := assertions.Template_FromStack(stack, nil)
	rules := rotationRulesIn(t, template)
	if len(rules) != 1 {
		t.Fatalf("got %d rules, want 1", len(rules))
	}
	for _, props := range rules {
		if props["Name"] != "secretRotationFailedTwo" || props["State"] != "ENABLED" {
			t.Errorf("rule name %v, state %v", props["Name"], props["State"])
		}
		pattern, _ := props["EventPattern"].(map[string]any)
		detail, _ := pattern["detail"].(map[string]any)
		if !reflect.DeepEqual(pattern["source"], []any{"aws.secretsmanager"}) ||
			!reflect.DeepEqual(pattern["detail-type"], []any{"AWS Service Event via CloudTrail"}) ||
			!reflect.DeepEqual(detail["eventSource"], []any{"secretsmanager.amazonaws.com"}) ||
			!reflect.DeepEqual(detail["eventName"], []any{"RotationFailed"}) || len(detail) != 3 {
			t.Errorf("event pattern %v", pattern)
		}
		// The stack's secrets, each by its full ARN, and nothing else.
		wantIds := refsTo(t, template, "AWS::SecretsManager::Secret")
		if len(wantIds) != 2 {
			t.Fatalf("the test stack has %d secrets, want 2", len(wantIds))
		}
		gotIds, _ := detail["additionalEventData"].(map[string]any)["SecretId"].([]any)
		sort.Slice(gotIds, func(i, j int) bool {
			return gotIds[i].(map[string]any)["Ref"].(string) < gotIds[j].(map[string]any)["Ref"].(string)
		})
		if !reflect.DeepEqual(gotIds, wantIds) ||
			len(detail["additionalEventData"].(map[string]any)) != 1 {
			t.Errorf("additionalEventData %v, want SecretId %v", detail["additionalEventData"], wantIds)
		}
		targets, _ := props["Targets"].([]any)
		if len(targets) != 1 {
			t.Fatalf("targets %v", targets)
		}
		target, _ := targets[0].(map[string]any)
		if target["Arn"] != testAlarmTopicArn || target["RoleArn"] == nil {
			t.Errorf("target %v, want the topic, with a role", target)
		}
	}
	// The role may be assumed by EventBridge and may publish to the topic.
	template.HasResourceProperties(jsii.String("AWS::IAM::Role"), map[string]any{
		"AssumeRolePolicyDocument": map[string]any{"Statement": []any{map[string]any{
			"Action": "sts:AssumeRole", "Effect": "Allow",
			"Principal": map[string]any{"Service": "events.amazonaws.com"}}}},
	})
	template.HasResourceProperties(jsii.String("AWS::IAM::Policy"), map[string]any{
		"PolicyDocument": map[string]any{"Statement": []any{map[string]any{
			"Action": "sns:Publish", "Effect": "Allow", "Resource": testAlarmTopicArn}}},
	})
}

// Without an alarm topic there is no rule: it would notify nobody. Nor without a secret: a
// rule for no secret would match every one.
func TestSecretRotationFailedRuleWithoutTopicOrSecrets(t *testing.T) {
	stack, secrets := newRuleTestStack(t)
	AddSecretRotationFailedRule(stack, nil, secrets, &JetstoreOneStackProps{})
	if rules := rotationRulesIn(t, assertions.Template_FromStack(stack, nil)); len(rules) != 0 {
		t.Errorf("got %d rules without a topic, want none", len(rules))
	}
	stack, _ = newRuleTestStack(t)
	topic := awssns.Topic_FromTopicArn(stack, jsii.String("JetStoreSnsAlarmTopic"), jsii.String(testAlarmTopicArn))
	AddSecretRotationFailedRule(stack, topic, nil, &JetstoreOneStackProps{})
	if rules := rotationRulesIn(t, assertions.Template_FromStack(stack, nil)); len(rules) != 0 {
		t.Errorf("got %d rules without a secret, want none", len(rules))
	}
}

// The failed-run alarms watch the metrics the status update writes: namespace
// JetStore/Pipeline, the names FailedRunMetricNames gives the status update Lambda (stack
// suffix included), no dimension (the writer writes none), summed over five minutes, firing
// on one failed run and sending to the topic.
func TestFailedRunAlarms(t *testing.T) {
	stack, _ := newAlarmTestStack(t)
	action := awscloudwatchactions.NewSnsAction(awssns.Topic_FromTopicArn(stack,
		jsii.String("JetStoreSnsAlarmTopic"), jsii.String(testAlarmTopicArn)))
	props := &JetstoreOneStackProps{StackSuffix: "Two"}
	AddJetStoreAlarms(stack, action, props)

	loader, server := props.FailedRunMetricNames()
	if *loader != "autoLoaderFailedTwo" || *server != "autoServerFailedTwo" {
		t.Errorf("metric names %s, %s", *loader, *server)
	}
	found := assertions.Template_FromStack(stack, nil).FindResources(jsii.String("AWS::CloudWatch::Alarm"),
		map[string]any{"Properties": map[string]any{"Namespace": "JetStore/Pipeline"}})
	byMetric := map[string]map[string]any{}
	for _, resource := range *found {
		props, _ := (*resource)["Properties"].(map[string]any)
		byMetric[props["MetricName"].(string)] = props
	}
	if len(byMetric) != 2 {
		t.Fatalf("got failed-run alarms on %v, want two", byMetric)
	}
	for _, name := range []string{*loader, *server} {
		props, ok := byMetric[name]
		if !ok {
			t.Errorf("no alarm on metric %s", name)
			continue
		}
		if props["AlarmName"] != name {
			t.Errorf("%s: AlarmName %v", name, props["AlarmName"])
		}
		if dims, ok := props["Dimensions"]; ok {
			t.Errorf("%s: Dimensions %v, want none", name, dims)
		}
		if props["Period"] != float64(300) {
			t.Errorf("%s: Period %v, want 300", name, props["Period"])
		}
		checkAnyError(t, name, props)
		actions, _ := props["AlarmActions"].([]any)
		if len(actions) != 1 || actions[0] != testAlarmTopicArn {
			t.Errorf("%s: AlarmActions %v, want [%s]", name, actions, testAlarmTopicArn)
		}
	}
}
