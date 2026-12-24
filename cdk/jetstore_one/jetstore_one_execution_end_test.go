package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/datatable"
)

// The execution end rule (AddExecutionEndRule, stack/execution_end_rule.go) on
// NewJetstoreOneStack: one rule on the timed-out and aborted executions of each state
// machine the deployment builds, whose target is the status update Lambda, allowed to
// invoke it; and the event it matches is the one jets/datatable reads.

// executionEndRules returns the rules of resources on Step Functions events.
func executionEndRules(resources map[string]map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for id, r := range resources {
		if r["Type"] != "AWS::Events::Rule" {
			continue
		}
		props := r["Properties"].(map[string]any)
		if src, _ := props["EventPattern"].(map[string]any)["source"].([]any); len(src) == 1 && src[0] == "aws.states" {
			out[id] = props
		}
	}
	return out
}

// logicalIdOf returns the logical id of the resource whose id starts with prefix and whose
// type is typ, failing the test unless there is exactly one.
func logicalIdOf(t *testing.T, resources map[string]map[string]any, prefix, typ string) string {
	t.Helper()
	var ids []string
	for id, r := range resources {
		if strings.HasPrefix(id, prefix) && r["Type"] == typ {
			ids = append(ids, id)
		}
	}
	if len(ids) != 1 {
		t.Fatalf("%s resources %s*: %v, want one", typ, prefix, ids)
	}
	return ids[0]
}

func TestTheRealStacksExecutionEndRule(t *testing.T) {
	for _, c := range []struct {
		name string
		set  map[string]string
		sms  []string
	}{
		{"default", nil, []string{"cpipesSM", "reportsSM"}},
		{"DEPLOY_CPIPES_NATIVE", map[string]string{"DEPLOY_CPIPES_NATIVE": "TRUE",
			"CPIPES_LAMBDA_ECR_REPO_ARN": "arn:aws:ecr:us-east-2:999999999999:repository/jetstore-cpipes-lambda"},
			[]string{"cpipesNativeSM", "cpipesSM", "reportsSM"}},
		{"JETS_SKIP_REPORTS_SM", map[string]string{"JETS_SKIP_REPORTS_SM": "TRUE"}, []string{"cpipesSM"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			resources, _ := synthRealStack(t, c.set)
			rules := executionEndRules(resources)
			if len(rules) != 1 {
				t.Fatalf("%d execution end rules, want one", len(rules))
			}
			var ruleId string
			var rule map[string]any
			for id, r := range rules {
				ruleId, rule = id, r
			}
			if rule["Name"] != "stateMachineExecutionEnded" {
				t.Errorf("rule name %v, want stateMachineExecutionEnded", rule["Name"])
			}
			pattern := rule["EventPattern"].(map[string]any)
			if dt := pattern["detail-type"].([]any); len(dt) != 1 || dt[0] != datatable.ExecutionStatusChangeDetailType {
				t.Errorf("detail-type %v, want [%s], the event the status update reads", dt, datatable.ExecutionStatusChangeDetailType)
			}
			detail := pattern["detail"].(map[string]any)
			var statuses []string
			for _, s := range detail["status"].([]any) {
				statuses = append(statuses, s.(string))
			}
			if !slices.Equal(sorted(statuses...), sorted(datatable.ExecutionEndStatuses...)) {
				t.Errorf("statuses %v, want %v", statuses, datatable.ExecutionEndStatuses)
			}
			var sms []string
			for _, a := range detail["stateMachineArn"].([]any) {
				ref, _ := a.(map[string]any)["Ref"].(string)
				sm, ok := resources[ref]
				if !ok || sm["Type"] != "AWS::StepFunctions::StateMachine" {
					t.Errorf("stateMachineArn %v does not name a state machine of the stack", a)
					continue
				}
				sms = append(sms, sm["Properties"].(map[string]any)["StateMachineName"].(string))
			}
			if !slices.Equal(sorted(sms...), c.sms) {
				t.Errorf("state machines %v, want %v", sorted(sms...), c.sms)
			}

			// The target is the status update Lambda, which the rule may invoke.
			lambdaId := logicalIdOf(t, resources, "StatusUpdateLambda", "AWS::Lambda::Function")
			targets := rule["Targets"].([]any)
			if len(targets) != 1 || jsonText(t, targets[0].(map[string]any)["Arn"]) !=
				fmt.Sprintf(`{"Fn::GetAtt":["%s","Arn"]}`, lambdaId) {
				t.Errorf("targets %s, want the status update Lambda %s alone", jsonText(t, targets), lambdaId)
			}
			allowed := false
			for _, r := range resources {
				if r["Type"] != "AWS::Lambda::Permission" {
					continue
				}
				p := r["Properties"].(map[string]any)
				if p["Principal"] == "events.amazonaws.com" && p["Action"] == "lambda:InvokeFunction" &&
					jsonText(t, p["SourceArn"]) == fmt.Sprintf(`{"Fn::GetAtt":["%s","Arn"]}`, ruleId) &&
					jsonText(t, p["FunctionName"]) == fmt.Sprintf(`{"Fn::GetAtt":["%s","Arn"]}`, lambdaId) {
					allowed = true
				}
			}
			if !allowed {
				t.Error("no permission for the rule to invoke the status update Lambda")
			}
		})
	}
}

// The sweep in StartPendingTasks times a reports run out after datatable.ReportsSMTimeoutMin,
// which must be the reports state machine's own timeout (BuildRunReportsSM).
func TestTheSweepTakesTheReportsSMTimeout(t *testing.T) {
	resources, _ := synthRealStack(t, nil)
	id := logicalIdOf(t, resources, "reportsSM", "AWS::StepFunctions::StateMachine")
	definition := jsonText(t, resources[id]["Properties"].(map[string]any)["DefinitionString"])
	want := fmt.Sprintf(`\"TimeoutSeconds\":%d`, 60*datatable.ReportsSMTimeoutMin)
	if !strings.Contains(definition, want) {
		t.Errorf("reportsSM's definition %s does not carry %s, datatable.ReportsSMTimeoutMin", definition, want)
	}
}
