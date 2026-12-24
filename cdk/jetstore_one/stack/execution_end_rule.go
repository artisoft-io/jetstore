package stack

import (
	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsevents"
	"github.com/aws/aws-cdk-go/awscdk/v2/awseventstargets"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	jsii "github.com/aws/jsii-runtime-go"
)

// The execution end rule
// ----------------------
// An execution of cpipesSM, cpipesNativeSM or reportsSM that times out or is aborted ends
// where it is: each task's catch (MkCatchProps) catches the errors of its own state, not the
// end of the execution, so the status update never runs and the run stays submitted. This
// rule sends the status update Lambda itself each such end, as Step Functions' "Step
// Functions Execution Status Change" event, on the default bus. The Lambda reads the run from
// the execution's input, whose errorUpdate is the argument the state machine's own error
// task would have passed it, and records the run failed, with failure details saying which
// end it was and naming the execution (StatusUpdateArgumentsFromExecutionEvent,
// jets/datatable/execution_status_event.go). The failed-run metric is then written as for
// any failure (AddJetStoreAlarms): autoLoaderFailed's for a loader run, whose env the Lambda
// reads from the run's schema provider since the execution input carries none, and
// autoServerFailed's for any other. A run that is no longer submitted is left as it is.
//
// The sweep in StartPendingTasks, which marks a run timed_out once it has stayed submitted
// past its state machine's timeout (timeOutSubmittedSQL, jets/datatable/pipeline_execution.go),
// stays as the backstop, for an event the Lambda could not record.
//
// Step Functions sends these events to the default bus for every execution of a standard
// state machine; no setting of the state machine turns them on (Step Functions Developer
// Guide, "Automating Step Functions event delivery with EventBridge"). The event's
// detail.input is the execution input, as a JSON string, when it fits in the event
// (detail.inputDetails.included). When it does not, the Lambda reads it with
// DescribeExecution (FillExecutionEventInput, jets/datatable/execution_status_event.go), so the
// rule comes with one statement on the Lambda's role: states:DescribeExecution on the
// executions of the state machines the rule matches, and nothing else. The role is
// StatusUpdateLambdaRole, the status update Lambda's own (status_update_role.go); until
// 2026-12-20 it was LambdaExecutionRole, which the stack's other Lambdas share, so the
// statement reached them too.

// executionEndRuleName is the rule's name, before the stack suffix.
const executionEndRuleName = "stateMachineExecutionEnded"

// executionStateMachineNames are the names, before the stack suffix, of the state machines
// stateMachineAlarms lists, by field: the names their builders give them
// (buildCpipesSMInternal, BuildRunReportsSM) and the stack's ARN strings name
// (NewJetstoreOneStack). The DescribeExecution statement names their executions by these
// strings rather than by the state machines' own Name attribute, which would make the
// Lambda's role depend on the state machines that invoke the Lambda: a circular dependency
// CloudFormation refuses (measured 2026-12-20, on the shared role).
var executionStateMachineNames = map[string]string{
	"CpipesSM":       "cpipesSM",
	"CpipesNativeSM": "cpipesNativeSM",
	"ReportsSM":      "reportsSM",
}

// executionEndStatuses are the execution statuses the rule matches, the values of
// jets/datatable's ExecutionEndStatuses.
var executionEndStatuses = []string{"TIMED_OUT", "ABORTED"}

// AddExecutionEndRule adds the rule on the state machines the stack built, the ones
// stateMachineAlarms lists that are not nil, and nothing when it built none.
func (jsComp *JetStoreStackComponents) AddExecutionEndRule(stack awscdk.Stack, props *JetstoreOneStackProps) {
	var arns, executions []*string
	for _, sa := range jsComp.stateMachineAlarms() {
		if sa.StateMachine != nil {
			arns = append(arns, sa.StateMachine.StateMachineArn())
			// Every execution of the state machine
			executions = append(executions, stack.FormatArn(&awscdk.ArnComponents{
				Service:      jsii.String("states"),
				Resource:     jsii.String("execution"),
				ResourceName: jsii.String(*props.MkId(executionStateMachineNames[sa.Field]) + ":*"),
				ArnFormat:    awscdk.ArnFormat_COLON_RESOURCE_NAME,
			}))
		}
	}
	if len(arns) == 0 || jsComp.StatusUpdateLambda == nil {
		return
	}
	rule := awsevents.NewRule(stack, props.MkId("ExecutionEndRule"), &awsevents.RuleProps{
		RuleName: props.MkId(executionEndRuleName),
		Description: jsii.String("Executions of this stack's pipeline and reports state machines that timed out " +
			"or were aborted, to the status update Lambda, which records their runs failed"),
		EventPattern: &awsevents.EventPattern{
			Source:     jsii.Strings("aws.states"),
			DetailType: jsii.Strings("Step Functions Execution Status Change"),
			Detail: &map[string]any{
				"status":          executionEndStatuses,
				"stateMachineArn": arns,
			},
		},
	})
	rule.AddTarget(awseventstargets.NewLambdaFunction(jsComp.StatusUpdateLambda, nil))
	// The input of an execution whose event does not include it
	jsComp.StatusUpdateLambda.AddToRolePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("states:DescribeExecution"),
		Resources: &executions,
	}))
}
