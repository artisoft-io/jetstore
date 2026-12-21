package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The execution end rule's one IAM statement (AddExecutionEndRule, stack/execution_end_rule.go):
// the status update Lambda reads with DescribeExecution the input of an execution whose event
// does not include it, so its role may call states:DescribeExecution on the executions of the
// state machines the deployment builds, and on nothing else; no other statement of the stack
// grants it.

// describeExecutionStatements returns, for each statement of the template's policies that
// names states:DescribeExecution, the roles its policy is attached to, its actions and its
// resources, as JSON.
func describeExecutionStatements(t *testing.T, resources map[string]map[string]any) (roles [][]string, actions, targets []string) {
	t.Helper()
	for _, r := range resources {
		if r["Type"] != "AWS::IAM::Policy" {
			continue
		}
		props := r["Properties"].(map[string]any)
		statements, _ := props["PolicyDocument"].(map[string]any)["Statement"].([]any)
		for _, s := range statements {
			st := s.(map[string]any)
			if !strings.Contains(jsonText(t, st["Action"]), "states:DescribeExecution") {
				continue
			}
			roles = append(roles, roleRefs(props))
			actions = append(actions, jsonText(t, st["Action"]))
			targets = append(targets, jsonText(t, st["Resource"]))
		}
	}
	return
}

func TestTheStatusUpdateMayDescribeItsExecutions(t *testing.T) {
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
			roles, actions, targets := describeExecutionStatements(t, resources)
			if len(actions) != 1 {
				t.Fatalf("%d statements grant states:DescribeExecution (%v), want one", len(actions), actions)
			}
			lambdaId := logicalIdOf(t, resources, "StatusUpdateLambda", "AWS::Lambda::Function")
			role := jsonText(t, resources[lambdaId]["Properties"].(map[string]any)["Role"])
			if len(roles[0]) != 1 || role != fmt.Sprintf(`{"Fn::GetAtt":["%s","Arn"]}`, roles[0][0]) {
				t.Errorf("the statement's policy is attached to %v, want the status update Lambda's role, %s", roles[0], role)
			}
			if actions[0] != `"states:DescribeExecution"` {
				t.Errorf("actions %s, want states:DescribeExecution alone", actions[0])
			}

			// One resource per state machine built: its executions, named by the state
			// machine's name, and every one of them.
			var sms []string
			for _, r := range resources {
				if r["Type"] != "AWS::StepFunctions::StateMachine" {
					continue
				}
				name := r["Properties"].(map[string]any)["StateMachineName"].(string)
				if strings.Contains(targets[0], fmt.Sprintf(`:execution:%s:*"`, name)) {
					sms = append(sms, name)
				}
			}
			if !slices.Equal(sorted(sms...), c.sms) {
				t.Errorf("the statement's resources %s name the state machines %v, want %v", targets[0], sorted(sms...), c.sms)
			}
			if n := strings.Count(targets[0], `:execution:`); n != len(c.sms) || strings.Count(targets[0], `:*"`) != len(c.sms) {
				t.Errorf("resources %s, want %d of the form arn:...:execution:<name>:*", targets[0], len(c.sms))
			}
		})
	}
}
