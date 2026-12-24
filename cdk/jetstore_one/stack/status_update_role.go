package stack

import (
	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	jsii "github.com/aws/jsii-runtime-go"
)

// The status update Lambda's role
// -------------------------------
// StatusUpdateLambda runs as a role of its own, StatusUpdateLambdaRole, since 2026-12-20.
// Until then it ran as LambdaExecutionRole, which the stack's other Lambdas share, so a
// statement given to the status update reached all of them: the states:DescribeExecution
// the execution end rule needs (AddExecutionEndRule) was the one that made it worth a role.
//
// The role holds what the status update does, and nothing it does not:
//
//   - its logs, and its network interfaces in the VPC: the two managed policies
//     LambdaExecutionRole has;
//   - the database secret, which dbc.NewDbConnection reads (awsi.GetDsnFromSecret);
//   - the stack's bucket, read and written: the run manifest (compute_pipes.WriteRunManifest),
//     a coordinator map's post-map schema trigger (updatePipelineCoordinator), the schema
//     events and folder sizes of a registration (RegisterFileKeys); every one is in the
//     stack's bucket, none in an external bucket (EXTERNAL_BUCKETS);
//   - the key of JETS_S3_KMS_KEY_ARN, with which awsi encrypts what it writes, when it is
//     set, and not the keys of EXTERNAL_S3_KMS_KEY_ARN, which are for the external buckets;
//   - states:StartExecution on the state machines whose ARNs its environment names
//     (JETS_CPIPES_SM_ARN, JETS_CPIPES_NATIVE_SM_ARN, JETS_REPORTS_SM_ARN): the pending tasks
//     it starts (StartPendingTasks, jets/datatable/pipeline_execution.go) and the pipelines a
//     registration starts;
//   - and, added where they are granted: the pipeline hold's parameter (jetstore_one.go)
//     and states:DescribeExecution on its state machines' executions (AddExecutionEndRule).
//
// Its failed-run metric is a line of its log (awsi.LogMetric), its notification an HTTPS
// call (utils.DoNotifyApiGateway): neither takes a permission.
//
// Every state machine is named by its ARN string rather than by the state machine's own
// attribute: the state machines invoke this Lambda, so a role policy naming them would
// depend on what depends on it, a circular dependency CloudFormation refuses (the reason
// for executionStateMachineNames).
//
// LambdaExecutionRole keeps the statements the status update put on it while it shared the
// role (states:StartExecution, the pipeline hold's parameter), but for
// states:DescribeExecution: another Lambda of that role may start a pipeline
// (SqsRegisterKeyLambda, or an installation-specific entry) and may have relied on them. Its
// states:StartExecution names the same ARNs as this role's (StateMachineArns), since every
// path that starts a pipeline takes the state machine from those three variables
// (startStateMachine, jets/datatable/pipeline_execution.go); it was on every state machine
// ("*") until 2026-12-20.

// newStatusUpdateLambdaRole is StatusUpdateLambda's role, with its grants but the two added
// where they are granted.
func (jsComp *JetStoreStackComponents) newStatusUpdateLambdaRole(stack awscdk.Stack) awsiam.Role {
	role := awsiam.NewRole(stack, jsii.String("StatusUpdateLambdaRole"), &awsiam.RoleProps{
		Description: jsii.String("The role of the status update Lambda, StatusUpdateLambda"),
		AssumedBy:   awsiam.NewServicePrincipal(jsii.String("lambda.amazonaws.com"), nil),
		ManagedPolicies: &[]awsiam.IManagedPolicy{
			awsiam.ManagedPolicy_FromAwsManagedPolicyName(jsii.String("service-role/AWSLambdaBasicExecutionRole")),
			awsiam.ManagedPolicy_FromAwsManagedPolicyName(jsii.String("service-role/AWSLambdaVPCAccessExecutionRole")),
		},
	})
	jsComp.RdsSecret.GrantRead(role, nil)
	jsComp.SourceBucket.GrantReadWrite(role, nil)
	if jsComp.S3KmsKey != nil {
		jsComp.S3KmsKey.GrantEncryptDecrypt(role)
	}
	if arns := jsComp.StateMachineArns(); len(arns) > 0 {
		role.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
			Actions:   jsii.Strings("states:StartExecution"),
			Resources: &arns,
		}))
	}
	return role
}

// StateMachineArns are the ARN strings of the stack's state machines, the ones the
// environment of every component that starts a pipeline names (JETS_CPIPES_SM_ARN,
// JETS_CPIPES_NATIVE_SM_ARN, JETS_REPORTS_SM_ARN): cpipesSM, and cpipesNativeSM and reportsSM
// when the stack builds them (their ARN strings are empty otherwise, NewJetstoreOneStack).
// They are what the status update's role and LambdaExecutionRole may start.
func (jsComp *JetStoreStackComponents) StateMachineArns() []*string {
	var arns []*string
	for _, arn := range []string{jsComp.CpipesSmArn, jsComp.CpipesNativeSmArn, jsComp.ReportsSmArn} {
		if arn != "" {
			arns = append(arns, jsii.String(arn))
		}
	}
	return arns
}
