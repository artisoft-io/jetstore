package stack

import (
	"reflect"
	"testing"

	"github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/assertions"
	"github.com/aws/aws-cdk-go/awscdk/v2/awscloudwatchactions"
	"github.com/aws/aws-cdk-go/awscdk/v2/awssns"
	sfn "github.com/aws/aws-cdk-go/awscdk/v2/awsstepfunctions"
	"github.com/aws/jsii-runtime-go"
)

// newStateMachineAlarmTestStack returns a stack holding two one-state state machines, in
// CpipesSM and ReportsSM, and a components value with CpipesNativeSM unbuilt (nil).
func newStateMachineAlarmTestStack(t *testing.T) (awscdk.Stack, *JetStoreStackComponents) {
	t.Helper()
	stack, jsComp := newAlarmTestStack(t)
	sm := func(id string) sfn.StateMachine {
		return sfn.NewStateMachine(stack, jsii.String(id), &sfn.StateMachineProps{
			DefinitionBody: sfn.DefinitionBody_FromChainable(sfn.NewPass(stack, jsii.String(id+"Pass"), nil)),
		})
	}
	jsComp.CpipesSM = sm("cpipesSM")
	jsComp.ReportsSM = sm("reportsSM")
	return stack, jsComp
}

// stateMachineAlarmsIn returns the template's alarms in namespace AWS/States, by name.
func stateMachineAlarmsIn(t *testing.T, template assertions.Template) map[string]map[string]any {
	t.Helper()
	found := template.FindResources(jsii.String("AWS::CloudWatch::Alarm"), map[string]any{
		"Properties": map[string]any{"Namespace": "AWS/States"},
	})
	byName := map[string]map[string]any{}
	for _, resource := range *found {
		props, _ := (*resource)["Properties"].(map[string]any)
		name, _ := props["AlarmName"].(string)
		byName[name] = props
	}
	return byName
}

// stateMachineRef returns the logical id the alarm's StateMachineArn dimension refers to.
func stateMachineRef(t *testing.T, name string, props map[string]any) string {
	t.Helper()
	dims, _ := props["Dimensions"].([]any)
	if len(dims) != 1 {
		t.Errorf("%s: Dimensions %v, want one, StateMachineArn", name, dims)
		return ""
	}
	dim, _ := dims[0].(map[string]any)
	if dim["Name"] != "StateMachineArn" {
		t.Errorf("%s: dimension %v, want StateMachineArn", name, dim["Name"])
	}
	ref, _ := dim["Value"].(map[string]any)
	id, _ := ref["Ref"].(string)
	return id
}

// With an alarm topic, each built state machine has an alarm on ExecutionsTimedOut and one on
// ExecutionsAborted, namespace AWS/States, on its own ARN, firing on one execution in five
// minutes and sending to the topic; an unbuilt one (a nil field) has none.
func TestStateMachineAlarmsWithTopic(t *testing.T) {
	stack, jsComp := newStateMachineAlarmTestStack(t)
	action := awscloudwatchactions.NewSnsAction(awssns.Topic_FromTopicArn(stack,
		jsii.String("JetStoreSnsAlarmTopic"), jsii.String(testAlarmTopicArn)))
	jsComp.AddStateMachineAlarms(stack, action, &JetstoreOneStackProps{})

	template := assertions.Template_FromStack(stack, nil)
	alarms := stateMachineAlarmsIn(t, template)
	if len(alarms) != 4 {
		t.Fatalf("got %d state machine alarms %v, want 4 (two per built state machine)", len(alarms), keys(alarms))
	}
	logicalId := func(sm sfn.StateMachine) string {
		return *stack.GetLogicalId(sm.Node().DefaultChild().(awscdk.CfnElement))
	}
	cpipes, reports := logicalId(jsComp.CpipesSM), logicalId(jsComp.ReportsSM)
	want := map[string]struct{ metric, sm string }{
		"CpipesSMExecutionsTimedOut":  {"ExecutionsTimedOut", cpipes},
		"CpipesSMExecutionsAborted":   {"ExecutionsAborted", cpipes},
		"ReportsSMExecutionsTimedOut": {"ExecutionsTimedOut", reports},
		"ReportsSMExecutionsAborted":  {"ExecutionsAborted", reports},
	}
	for name, w := range want {
		props, ok := alarms[name]
		if !ok {
			t.Errorf("no alarm named %s; have %v", name, keys(alarms))
			continue
		}
		if props["MetricName"] != w.metric {
			t.Errorf("%s: MetricName %v, want %s", name, props["MetricName"], w.metric)
		}
		if got := stateMachineRef(t, name, props); got != w.sm {
			t.Errorf("%s: on state machine %q, want %q", name, got, w.sm)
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

// Without an alarm topic the alarms still exist and carry no action; their names take the
// stack suffix.
func TestStateMachineAlarmsWithoutTopic(t *testing.T) {
	stack, jsComp := newStateMachineAlarmTestStack(t)
	jsComp.AddStateMachineAlarms(stack, nil, &JetstoreOneStackProps{StackSuffix: "Two"})

	alarms := stateMachineAlarmsIn(t, assertions.Template_FromStack(stack, nil))
	if len(alarms) != 4 {
		t.Fatalf("got %d state machine alarms %v, want 4", len(alarms), keys(alarms))
	}
	for _, name := range []string{"CpipesSMExecutionsTimedOutTwo", "CpipesSMExecutionsAbortedTwo",
		"ReportsSMExecutionsTimedOutTwo", "ReportsSMExecutionsAbortedTwo"} {
		props, ok := alarms[name]
		if !ok {
			t.Errorf("no alarm named %s; have %v", name, keys(alarms))
			continue
		}
		checkAnyError(t, name, props)
		if actions, ok := props["AlarmActions"]; ok {
			t.Errorf("%s: AlarmActions %v, want none without a topic", name, actions)
		}
	}
}

// Every state machine field of JetStoreStackComponents is either alarmed or excluded with a
// reason, so a state machine added to the components without a decision fails here rather
// than going unwatched.
func TestEveryStateMachineFieldIsAlarmedOrExcluded(t *testing.T) {
	ism := reflect.TypeOf((*sfn.IStateMachine)(nil)).Elem()
	components := reflect.TypeOf(JetStoreStackComponents{})
	alarmed := map[string]bool{}
	for _, sa := range (&JetStoreStackComponents{}).stateMachineAlarms() {
		if alarmed[sa.Field] {
			t.Errorf("%s is listed twice", sa.Field)
		}
		alarmed[sa.Field] = true
		if _, ok := components.FieldByName(sa.Field); !ok {
			t.Errorf("%s is alarmed but is not a field of JetStoreStackComponents", sa.Field)
		}
		if _, ok := stateMachineAlarmExcluded[sa.Field]; ok {
			t.Errorf("%s is both alarmed and excluded", sa.Field)
		}
		if sa.StateMachine != nil {
			t.Errorf("%s: a zero components value gave a non-nil state machine", sa.Field)
		}
	}
	found := 0
	for i := 0; i < components.NumField(); i++ {
		f := components.Field(i)
		if !f.Type.Implements(ism) {
			continue
		}
		found++
		_, excluded := stateMachineAlarmExcluded[f.Name]
		if !alarmed[f.Name] && !excluded {
			t.Errorf("state machine field %s has no execution alarms and is not in stateMachineAlarmExcluded", f.Name)
		}
	}
	if found == 0 {
		t.Error("found no state machine field in JetStoreStackComponents")
	}
}
