package main

import (
	"slices"
	"testing"
)

// The state machine execution alarms (AddStateMachineAlarms) on NewJetstoreOneStack: two on
// each state machine the deployment builds, each on that state machine's own ARN.

// smAlarms returns the alarms of namespace AWS/States in resources, by name, each with the
// StateMachineName of the state machine its dimension refers to.
func smAlarms(t *testing.T, resources map[string]map[string]any) map[string]struct {
	metric, stateMachine string
	props                map[string]any
} {
	t.Helper()
	out := map[string]struct {
		metric, stateMachine string
		props                map[string]any
	}{}
	for id, r := range resources {
		if r["Type"] != "AWS::CloudWatch::Alarm" {
			continue
		}
		props := r["Properties"].(map[string]any)
		if props["Namespace"] != "AWS/States" {
			continue
		}
		name, _ := props["AlarmName"].(string)
		dims, _ := props["Dimensions"].([]any)
		if len(dims) != 1 {
			t.Errorf("%s: Dimensions %v, want StateMachineArn alone", id, dims)
			continue
		}
		dim := dims[0].(map[string]any)
		ref, _ := dim["Value"].(map[string]any)["Ref"].(string)
		sm, ok := resources[ref]
		if dim["Name"] != "StateMachineArn" || !ok || sm["Type"] != "AWS::StepFunctions::StateMachine" {
			t.Errorf("%s: dimension %v does not name a state machine of the stack", id, dim)
			continue
		}
		smName, _ := sm["Properties"].(map[string]any)["StateMachineName"].(string)
		out[name] = struct {
			metric, stateMachine string
			props                map[string]any
		}{props["MetricName"].(string), smName, props}
	}
	return out
}

func TestTheRealStacksStateMachineAlarms(t *testing.T) {
	want := func(fields ...string) map[string][2]string {
		names := map[string]string{"CpipesSM": "cpipesSM", "CpipesNativeSM": "cpipesNativeSM", "ReportsSM": "reportsSM"}
		out := map[string][2]string{}
		for _, f := range fields {
			for _, m := range []string{"ExecutionsTimedOut", "ExecutionsAborted"} {
				out[f+m] = [2]string{m, names[f]}
			}
		}
		return out
	}
	for _, c := range []struct {
		name string
		set  map[string]string
		want map[string][2]string
	}{
		// A stack that sets nothing: cpipesSM and reportsSM.
		{"default", nil, want("CpipesSM", "ReportsSM")},
		{"DEPLOY_CPIPES_NATIVE", map[string]string{"DEPLOY_CPIPES_NATIVE": "TRUE",
			"CPIPES_LAMBDA_ECR_REPO_ARN": "arn:aws:ecr:us-east-2:999999999999:repository/jetstore-cpipes-lambda"},
			want("CpipesSM", "CpipesNativeSM", "ReportsSM")},
		{"JETS_SKIP_REPORTS_SM", map[string]string{"JETS_SKIP_REPORTS_SM": "TRUE"}, want("CpipesSM")},
	} {
		t.Run(c.name, func(t *testing.T) {
			resources, _ := synthRealStack(t, c.set)
			got := smAlarms(t, resources)
			var gotNames, wantNames []string
			for n := range got {
				gotNames = append(gotNames, n)
			}
			for n := range c.want {
				wantNames = append(wantNames, n)
			}
			if !slices.Equal(sorted(gotNames...), sorted(wantNames...)) {
				t.Fatalf("state machine alarms %v, want %v", sorted(gotNames...), sorted(wantNames...))
			}
			for n, w := range c.want {
				a := got[n]
				if a.metric != w[0] || a.stateMachine != w[1] {
					t.Errorf("%s: %s on %s, want %s on %s", n, a.metric, a.stateMachine, w[0], w[1])
				}
				// The synth sets no JETS_SNS_ALARM_TOPIC_ARN; the action is held by
				// TestStateMachineAlarmsWithTopic in the stack package, and on the whole stack by
				// TestTheRealStacksAlarmsSendToTheTopic.
				if actions, ok := a.props["AlarmActions"]; ok {
					t.Errorf("%s: AlarmActions %v without a topic", n, actions)
				}
			}
		})
	}
}
