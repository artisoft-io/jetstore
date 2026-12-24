package stack

import (
	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsec2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsecs"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslogs"
	sfn "github.com/aws/aws-cdk-go/awscdk/v2/awsstepfunctions"
	sfntask "github.com/aws/aws-cdk-go/awscdk/v2/awsstepfunctionstasks"
	constructs "github.com/aws/constructs-go/constructs/v10"
	jsii "github.com/aws/jsii-runtime-go"
)

// functions to build the reports state machine

// reportsSMDescription is the reports state machine's description tag. Until 2026-12-20 it
// was "State Machine to load data into JetStore Platform", the loader state machine's,
// removed in release 3.1.0.
const reportsSMDescription = "State Machine to run the reports of a pipeline in the JetStore Platform"

func (jsComp *JetStoreStackComponents) BuildRunReportsSM(scope constructs.Construct, stack awscdk.Stack, props *JetstoreOneStackProps) {

	// Run Reports ECS Task for jsComp.ReportsSM
	// --------------------------------------------------------------------------------------------------------------
	runReportsTask := sfntask.NewEcsRunTask(stack, jsii.String("run-reports"), &sfntask.EcsRunTaskProps{
		Comment:        jsii.String("Run Reports Task"),
		Cluster:        jsComp.EcsCluster,
		Subnets:        jsComp.IsolatedSubnetSelection,
		SecurityGroups: &[]awsec2.ISecurityGroup{jsComp.VpcEndpointsSg, jsComp.RdsAccessSg},
		AssignPublicIp: jsii.Bool(false),
		LaunchTarget: sfntask.NewEcsFargateLaunchTarget(&sfntask.EcsFargateLaunchTargetOptions{
			PlatformVersion: awsecs.FargatePlatformVersion_LATEST,
		}),
		TaskDefinition: jsComp.RunreportTaskDefinition,
		ContainerOverrides: &[]*sfntask.ContainerOverride{
			{
				ContainerDefinition: jsComp.RunreportsContainerDef,
				// The apiserver passes the run_reports arguments as reportsCommand (startStateMachine, jets/datatable)
				Command: sfn.JsonPath_ListAt(jsii.String("$.reportsCommand")),
			},
		},
		PropagatedTagSource: awsecs.PropagatedTagSource_TASK_DEFINITION,
		ResultPath:          sfn.JsonPath_DISCARD(),
		IntegrationPattern:  sfn.IntegrationPattern_RUN_JOB,
	})

	// Status Update lambda: update_success Step Function Task for jsComp.ReportsSM
	// --------------------------------------------------------------------------------------------------------------
	updateReportsSuccessStatusLambdaTask := sfntask.NewLambdaInvoke(stack, jsii.String("UpdateStatusSuccessLambdaTask"), &sfntask.LambdaInvokeProps{
		Comment:        jsii.String("Lambda Task to update status to success"),
		LambdaFunction: jsComp.StatusUpdateLambda,
		InputPath:      jsii.String("$.successUpdate"),
		ResultPath:     sfn.JsonPath_DISCARD(),
	})

	// Status Update: update_success Step Function Task for jsComp.ReportsSM
	// --------------------------------------------------------------------------------------------------------------
	updateReportsErrorStatusLambdaTask := sfntask.NewLambdaInvoke(stack, jsii.String("UpdateReportsErrorStatusLambdaTask"), &sfntask.LambdaInvokeProps{
		Comment:        jsii.String("Lambda Task to update status to error/failed"),
		LambdaFunction: jsComp.StatusUpdateLambda,
		InputPath:      jsii.String("$.errorUpdate"),
		ResultPath:     sfn.JsonPath_DISCARD(),
	})

	// runReportsTask.AddCatch(updateReportsErrorStatusTask, jetstorestack.MkCatchProps()).Next(updateReportsSuccessStatusTask)
	runReportsTask.AddCatch(updateReportsErrorStatusLambdaTask, MkCatchProps()).Next(updateReportsSuccessStatusLambdaTask)

	// Reports State Machine - jsComp.ReportsSM
	// --------------------------------------------------------------------------------------------------------------
	jsComp.ReportsSM = sfn.NewStateMachine(stack, props.MkId("reportsSM"), &sfn.StateMachineProps{
		StateMachineName: props.MkId("reportsSM"),
		DefinitionBody:   sfn.DefinitionBody_FromChainable(runReportsTask),
		// One hour: the sweep in StartPendingTasks times a reports run out by the same
		// hour (ReportsSMTimeoutMin, jets/datatable/pipeline_execution.go), and
		// TestTheSweepTakesTheReportsSMTimeout holds the two equal.
		Timeout: awscdk.Duration_Hours(jsii.Number(1)),
		Logs: &sfn.LogOptions{
			Destination: awslogs.NewLogGroup(stack, props.MkId("reportsLogs"), &awslogs.LogGroupProps{
				Retention: awslogs.RetentionDays_THREE_MONTHS,
			}),
		},
	})
	if phiTagName != nil {
		awscdk.Tags_Of(jsComp.ReportsSM).Add(phiTagName, jsii.String("true"), nil)
	}
	if piiTagName != nil {
		awscdk.Tags_Of(jsComp.ReportsSM).Add(piiTagName, jsii.String("true"), nil)
	}
	if descriptionTagName != nil {
		awscdk.Tags_Of(jsComp.ReportsSM).Add(descriptionTagName, jsii.String(reportsSMDescription), nil)
	}

	// Specify the the SM can run all revisions of the task, per aws health notification
	jsComp.ReportsSM.AddToRolePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions: jsii.Strings("ecs:RunTask"),
		Resources: &[]*string{
			jsComp.RunreportTaskDefinition.TaskDefinitionArn(),
		},
	}))
}
