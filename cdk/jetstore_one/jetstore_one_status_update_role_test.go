package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The status update Lambda's role (newStatusUpdateLambdaRole, stack/status_update_role.go):
// StatusUpdateLambda runs as a role no other Lambda has, holding what the status update does
// and nothing else, and LambdaExecutionRole keeps every statement it had but
// states:DescribeExecution, its states:StartExecution on the same state machines.

// policyStatementsOf returns the statements of the template's policies attached to role,
// by their actions, as JSON: the resources of each statement of those actions, as JSON.
func policyStatementsOf(t *testing.T, resources map[string]map[string]any, role string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, r := range resources {
		if r["Type"] != "AWS::IAM::Policy" {
			continue
		}
		props := r["Properties"].(map[string]any)
		if !slices.Contains(roleRefs(props), role) {
			continue
		}
		for _, s := range props["PolicyDocument"].(map[string]any)["Statement"].([]any) {
			st := s.(map[string]any)
			if st["Effect"] != "Allow" {
				t.Errorf("role %s: a statement that is not an Allow: %s", role, jsonText(t, st))
			}
			action := jsonText(t, st["Action"])
			out[action] = append(out[action], jsonText(t, st["Resource"]))
		}
	}
	return out
}

func TestTheStatusUpdateLambdaHasItsOwnRole(t *testing.T) {
	const (
		mainKey = "arn:aws:kms:us-east-2:999999999999:key/main-key"
		extKey  = "arn:aws:kms:us-east-2:999999999999:key/external-key"
		hold    = `"arn:aws:ssm:us-east-2:999999999999:parameter/jetstore/pipelineHold"`
	)
	const (
		secretRead = `["secretsmanager:GetSecretValue","secretsmanager:DescribeSecret"]`
		bucketRW   = `["s3:GetObject*","s3:GetBucket*","s3:List*","s3:DeleteObject*","s3:PutObject","s3:PutObjectLegalHold","s3:PutObjectRetention","s3:PutObjectTagging","s3:PutObjectVersionTagging","s3:Abort*"]`
		kmsUse     = `["kms:Decrypt","kms:Encrypt","kms:ReEncrypt*","kms:GenerateDataKey*"]`
	)
	for _, c := range []struct {
		name string
		set  map[string]string
		sms  []string
		kms  bool
	}{
		{"default", nil, []string{"cpipesSM", "reportsSM"}, false},
		{"DEPLOY_CPIPES_NATIVE", map[string]string{"DEPLOY_CPIPES_NATIVE": "TRUE",
			"CPIPES_LAMBDA_ECR_REPO_ARN": "arn:aws:ecr:us-east-2:999999999999:repository/jetstore-cpipes-lambda"},
			[]string{"cpipesSM", "cpipesNativeSM", "reportsSM"}, false},
		{"JETS_SKIP_REPORTS_SM", map[string]string{"JETS_SKIP_REPORTS_SM": "TRUE"}, []string{"cpipesSM"}, false},
		// The keys and the external buckets, and an SQS register key Lambda, which reads the
		// pipeline hold on the shared role
		{"external", map[string]string{"JETS_S3_KMS_KEY_ARN": mainKey, "EXTERNAL_S3_KMS_KEY_ARN": extKey,
			"EXTERNAL_BUCKETS": "external-bucket-one", "JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY": "lambdas/register_keys/sqs_register_keys",
			"EXTERNAL_SQS_ARN": "arn:aws:sqs:us-east-2:999999999999:a-queue"}, []string{"cpipesSM", "reportsSM"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			resources, _ := synthRealStack(t, c.set)
			own := logicalIdOf(t, resources, "StatusUpdateLambdaRole", "AWS::IAM::Role")
			shared := logicalIdOf(t, resources, "LambdaExecutionRole", "AWS::IAM::Role")

			// The status update Lambda runs as its own role, and no other Lambda does
			for id, r := range resources {
				if r["Type"] != "AWS::Lambda::Function" {
					continue
				}
				runsAsOwn := jsonText(t, r["Properties"].(map[string]any)["Role"]) == fmt.Sprintf(`{"Fn::GetAtt":["%s","Arn"]}`, own)
				if isStatusUpdate := strings.HasPrefix(id, "StatusUpdateLambda"); runsAsOwn != isStatusUpdate {
					t.Errorf("Lambda %s runs as %s", id, jsonText(t, r["Properties"].(map[string]any)["Role"]))
				}
			}
			// The same trust and managed policies as the shared role
			ownProps, sharedProps := resources[own]["Properties"].(map[string]any), resources[shared]["Properties"].(map[string]any)
			for _, k := range []string{"AssumeRolePolicyDocument", "ManagedPolicyArns", "PermissionsBoundary", "Policies"} {
				if a, b := jsonText(t, ownProps[k]), jsonText(t, sharedProps[k]); a != b {
					t.Errorf("the two roles' %s differ: %s and %s", k, a, b)
				}
			}

			// What the status update does, and nothing else
			got := policyStatementsOf(t, resources, own)
			var startable, executions []string
			for _, sm := range c.sms {
				startable = append(startable, fmt.Sprintf(`"arn:aws:states:us-east-2:999999999999:stateMachine:%s"`, sm))
				executions = append(executions, fmt.Sprintf(`{"Fn::Join":["",["arn:",{"Ref":"AWS::Partition"},":states:us-east-2:999999999999:execution:%s:*"]]}`, sm))
			}
			list := func(items []string) string {
				if len(items) == 1 {
					return items[0]
				}
				return "[" + strings.Join(items, ",") + "]"
			}
			bucket := logicalIdOf(t, resources, "JetStoreBucket", "AWS::S3::Bucket")
			secret := logicalIdOf(t, resources, "rdsSecret", "AWS::SecretsManager::Secret")
			want := map[string]string{
				secretRead: fmt.Sprintf(`{"Ref":"%s"}`, secret),
				bucketRW: fmt.Sprintf(`[{"Fn::GetAtt":["%[1]s","Arn"]},{"Fn::Join":["",[{"Fn::GetAtt":["%[1]s","Arn"]},"/*"]]}]`,
					bucket),
				`"states:StartExecution"`:    list(startable),
				`"ssm:GetParameter"`:         hold,
				`"states:DescribeExecution"`: list(executions),
			}
			if c.kms {
				want[kmsUse] = `"` + mainKey + `"`
			}
			for action, resource := range want {
				if len(got[action]) != 1 || got[action][0] != resource {
					t.Errorf("the status update's role: %s on %v, want %s", action, got[action], resource)
				}
			}
			for action, resource := range got {
				if _, ok := want[action]; !ok {
					t.Errorf("the status update's role: %s on %s, which it does not use", action, resource)
				}
			}

			// The shared role keeps what the status update put on it, but DescribeExecution, and
			// starts the stack's state machines, as the status update does (it started every
			// state machine, "*", until 2026-12-20)
			sharedText := jsonText(t, policyStatementsOf(t, resources, shared))
			if strings.Contains(sharedText, "states:DescribeExecution") {
				t.Error("the shared role still has states:DescribeExecution")
			}
			sharedStatements := policyStatementsOf(t, resources, shared)
			for action, resource := range map[string]string{`"states:StartExecution"`: list(startable), `"ssm:GetParameter"`: hold} {
				if !slices.Equal(sharedStatements[action], []string{resource}) {
					t.Errorf("the shared role: %s on %v, want %s alone", action, sharedStatements[action], resource)
				}
			}
			if c.kms {
				for _, keep := range []string{mainKey, extKey, "external-bucket-one", "sqs:ReceiveMessage"} {
					if !strings.Contains(sharedText, keep) {
						t.Errorf("the shared role lost %s", keep)
					}
				}
			}
		})
	}
}
