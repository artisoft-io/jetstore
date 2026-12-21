package stack

import (
	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsevents"
	"github.com/aws/aws-cdk-go/awscdk/v2/awseventstargets"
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
// any failure (AddJetStoreAlarms): autoServerFailed's, a loader run's included, because the
// execution input carries no cpipes env to tell a loader run from another. A run that is no
// longer submitted is left as it is.
//
// The sweep in StartPendingTasks, which marks a run timed_out once it has stayed submitted
// past its state machine's timeout (timeOutSubmittedSQL, jets/datatable/pipeline_execution.go),
// stays as the backstop, for an event the Lambda could not record.
//
// Step Functions sends these events to the default bus for every execution of a standard
// state machine; no setting of the state machine turns them on (Step Functions Developer
// Guide, "Automating Step Functions event delivery with EventBridge"). The event's
// detail.input is the execution input, as a JSON string, when it fits in the event
// (detail.inputDetails.included).

// executionEndRuleName is the rule's name, before the stack suffix.
const executionEndRuleName = "stateMachineExecutionEnded"

// executionEndStatuses are the execution statuses the rule matches, the values of
// jets/datatable's ExecutionEndStatuses.
var executionEndStatuses = []string{"TIMED_OUT", "ABORTED"}

// AddExecutionEndRule adds the rule on the state machines the stack built, the ones
// stateMachineAlarms lists that are not nil, and nothing when it built none.
func (jsComp *JetStoreStackComponents) AddExecutionEndRule(stack awscdk.Stack, props *JetstoreOneStackProps) {
	var arns []*string
	for _, sa := range jsComp.stateMachineAlarms() {
		if sa.StateMachine != nil {
			arns = append(arns, sa.StateMachine.StateMachineArn())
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
}
