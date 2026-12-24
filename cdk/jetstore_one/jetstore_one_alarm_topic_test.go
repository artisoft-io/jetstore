package main

import (
	"slices"
	"testing"
)

// The alarm topic on NewJetstoreOneStack. JETS_SNS_ALARM_TOPIC_ARN is read by the stack
// function, so the whole stack synthesised with it set sends every alarm to it, and the
// secret rotation failure rule too; synthesised without it, no alarm has an action and the
// rule is not built. Until 2026-12-20 main read the variable into props.SnsAlarmTopicArn,
// which synthRealStack does not set, so no test could synthesise the stack with a topic.

const testAlarmTopicArn = "arn:aws:sns:us-east-2:999999999999:jets-alarms"

// alarmActions returns, for each CloudWatch alarm of resources, its AlarmActions.
func alarmActions(resources map[string]map[string]any) map[string][]any {
	out := map[string][]any{}
	for id, r := range resources {
		if r["Type"] != "AWS::CloudWatch::Alarm" {
			continue
		}
		actions, _ := r["Properties"].(map[string]any)["AlarmActions"].([]any)
		out[id] = actions
	}
	return out
}

func TestTheRealStacksAlarmsSendToTheTopic(t *testing.T) {
	// One subtest a shape, so that what a shape sets is restored when its subtest ends
	var without, with map[string]map[string]any
	t.Run("without a topic", func(t *testing.T) { without, _ = synthRealStack(t, nil) })
	t.Run("with a topic", func(t *testing.T) {
		with, _ = synthRealStack(t, map[string]string{"JETS_SNS_ALARM_TOPIC_ARN": testAlarmTopicArn})
	})
	if without == nil || with == nil {
		t.Fatal("a shape did not synthesise")
	}

	withoutActions, withActions := alarmActions(without), alarmActions(with)
	var withoutIds, withIds []string
	for id := range withoutActions {
		withoutIds = append(withoutIds, id)
	}
	for id := range withActions {
		withIds = append(withIds, id)
	}
	if !slices.Equal(sorted(withoutIds...), sorted(withIds...)) {
		t.Fatalf("alarms with a topic %v, without %v: want the same alarms", sorted(withIds...), sorted(withoutIds...))
	}
	if len(withIds) == 0 {
		t.Fatal("the stack has no alarm")
	}
	smAlarmIds := map[string]bool{}
	for _, a := range smAlarms(t, with) {
		smAlarmIds[a.props["AlarmName"].(string)] = true
	}
	if len(smAlarmIds) == 0 {
		t.Error("the stack has no state machine alarm")
	}
	for id, actions := range withActions {
		if len(actions) != 1 || actions[0] != testAlarmTopicArn {
			t.Errorf("%s: AlarmActions %v, want [%s]", id, actions, testAlarmTopicArn)
		}
		if a := withoutActions[id]; len(a) != 0 {
			t.Errorf("%s: AlarmActions %v without a topic", id, a)
		}
	}

	// The secret rotation failure rule (AddSecretRotationFailedRule) is built with the topic
	// alone, and targets it.
	rules := func(resources map[string]map[string]any) (targets [][]any) {
		for _, r := range resources {
			if r["Type"] != "AWS::Events::Rule" {
				continue
			}
			props := r["Properties"].(map[string]any)
			if src, _ := props["EventPattern"].(map[string]any)["source"].([]any); len(src) == 1 && src[0] == "aws.secretsmanager" {
				targets = append(targets, props["Targets"].([]any))
			}
		}
		return
	}
	if r := rules(without); len(r) != 0 {
		t.Errorf("without a topic, %d secret rotation failure rules, want none", len(r))
	}
	r := rules(with)
	if len(r) != 1 || len(r[0]) != 1 || r[0][0].(map[string]any)["Arn"] != testAlarmTopicArn {
		t.Errorf("with a topic, secret rotation failure rule targets %v, want one rule sending to %s", r, testAlarmTopicArn)
	}
}
