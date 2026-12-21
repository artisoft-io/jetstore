package stack

import (
	"fmt"

	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awscloudwatch"
	awselb "github.com/aws/aws-cdk-go/awscdk/v2/awselasticloadbalancingv2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsevents"
	"github.com/aws/aws-cdk-go/awscdk/v2/awseventstargets"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslambda"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsrds"
	"github.com/aws/aws-cdk-go/awscdk/v2/awssecretsmanager"
	"github.com/aws/aws-cdk-go/awscdk/v2/awssns"
	sfn "github.com/aws/aws-cdk-go/awscdk/v2/awsstepfunctions"
	jsii "github.com/aws/jsii-runtime-go"
)

// Setup JetStore Alarms support functions

// The failed-run alarms
// ---------------------
// autoLoaderFailed and autoServerFailed watch two metrics of the namespace JetStore/Pipeline,
// without dimensions, that the status update writes when it records a run as failed: the
// loader metric for a loader run (the Jets_Loader pipeline), the server metric for every
// other run (emitFailedRunMetric, jets/datatable/run_failed_metric.go). Each is one value of
// 1, written as embedded metric format in the status update Lambda's log, from which
// CloudWatch Logs extracts it; so the Lambda needs no cloudwatch:PutMetricData.
//
// The metric names carry the stack suffix, as the alarms' do, and reach the Lambda in
// JETS_LOADER_FAILED_METRIC and JETS_SERVER_FAILED_METRIC (BuildLambdas), both from
// FailedRunMetricNames, so the alarm and the writer read one name. Until
// this was written the metrics were written by the loader and the rules server, both removed
// in release 3.1.0, and never with the alarms' suffix or without dimensions, so neither alarm
// had a metric it could see.

// pipelineMetricNamespace is the namespace of the failed-run metrics
// (awsi.PipelineMetricNamespace).
const pipelineMetricNamespace = "JetStore/Pipeline"

// FailedRunMetricNames returns the names of the loader and the server failed-run metrics,
// which are also the names of their alarms.
func (props *JetstoreOneStackProps) FailedRunMetricNames() (loader, server *string) {
	return props.MkId("autoLoaderFailed"), props.MkId("autoServerFailed")
}

// AddJetStoreAlarms adds the failed-run alarms: either fires when a run of its kind is
// recorded failed within its five-minute period.
func AddJetStoreAlarms(stack awscdk.Stack, alarmAction awscloudwatch.IAlarmAction, props *JetstoreOneStackProps) {
	loaderMetric, serverMetric := props.FailedRunMetricNames()

	alarm := awscloudwatch.NewAlarm(stack, props.MkId("JetStoreAutoLoaderFailureAlarm"), &awscloudwatch.AlarmProps{
		AlarmName:          props.MkId("autoLoaderFailed"),
		EvaluationPeriods:  jsii.Number(1),
		DatapointsToAlarm:  jsii.Number(1),
		Threshold:          jsii.Number(1),
		AlarmDescription:   jsii.String("autoLoaderFailed >= 1 for 1 datapoints within 5 minutes: a loader run (Jets_Loader) recorded failed; its failure details are on the run"),
		ComparisonOperator: awscloudwatch.ComparisonOperator_GREATER_THAN_OR_EQUAL_TO_THRESHOLD,
		TreatMissingData:   awscloudwatch.TreatMissingData_NOT_BREACHING,
		Metric: awscloudwatch.NewMetric(&awscloudwatch.MetricProps{
			Namespace:  jsii.String(pipelineMetricNamespace),
			MetricName: loaderMetric,
			Period:     awscdk.Duration_Minutes(jsii.Number(5)),
			Statistic:  jsii.String("Sum"),
		}),
	})
	if alarmAction != nil {
		alarm.AddAlarmAction(alarmAction)
	}
	alarm = awscloudwatch.NewAlarm(stack, props.MkId("JetStoreAutoServerFailureAlarm"), &awscloudwatch.AlarmProps{
		AlarmName:          props.MkId("autoServerFailed"),
		EvaluationPeriods:  jsii.Number(1),
		DatapointsToAlarm:  jsii.Number(1),
		Threshold:          jsii.Number(1),
		AlarmDescription:   jsii.String("autoServerFailed >= 1 for 1 datapoints within 5 minutes: a pipeline run other than a load recorded failed; its failure details are on the run"),
		ComparisonOperator: awscloudwatch.ComparisonOperator_GREATER_THAN_OR_EQUAL_TO_THRESHOLD,
		TreatMissingData:   awscloudwatch.TreatMissingData_NOT_BREACHING,
		Metric: awscloudwatch.NewMetric(&awscloudwatch.MetricProps{
			Namespace:  jsii.String(pipelineMetricNamespace),
			MetricName: serverMetric,
			Period:     awscdk.Duration_Minutes(jsii.Number(5)),
			Statistic:  jsii.String("Sum"),
		}),
	})
	if alarmAction != nil {
		alarm.AddAlarmAction(alarmAction)
	}
}
func AddElbAlarms(stack awscdk.Stack, prefix string,
	elb awselb.ApplicationLoadBalancer, alarmAction awscloudwatch.IAlarmAction, props *JetstoreOneStackProps) {

	var alarm awscloudwatch.Alarm
	alarm = awscloudwatch.NewAlarm(stack, props.MkId(prefix+"TargetResponseTimeAlarm"), &awscloudwatch.AlarmProps{
		AlarmName:          props.MkId(prefix + "TargetResponseTimeAlarm"),
		EvaluationPeriods:  jsii.Number(1),
		DatapointsToAlarm:  jsii.Number(1),
		Threshold:          jsii.Number(10000),
		AlarmDescription:   jsii.String("TargetResponseTime > 10000 for 1 datapoints within 1 minute"),
		ComparisonOperator: awscloudwatch.ComparisonOperator_GREATER_THAN_THRESHOLD,
		TreatMissingData:   awscloudwatch.TreatMissingData_NOT_BREACHING,
		Metric: elb.Metrics().TargetResponseTime(&awscloudwatch.MetricOptions{
			Period: awscdk.Duration_Minutes(jsii.Number(1)),
		}),
	})
	if alarmAction != nil {
		alarm.AddAlarmAction(alarmAction)
	}
	alarm = awscloudwatch.NewAlarm(stack, props.MkId(prefix+"ServerErrorsAlarm"), &awscloudwatch.AlarmProps{
		AlarmName:          props.MkId(prefix + "ServerErrorsAlarm"),
		EvaluationPeriods:  jsii.Number(1),
		DatapointsToAlarm:  jsii.Number(1),
		Threshold:          jsii.Number(100),
		AlarmDescription:   jsii.String("HTTPCode_Target_5XX_Count > 100 for 1 datapoints within 5 minutes"),
		ComparisonOperator: awscloudwatch.ComparisonOperator_GREATER_THAN_THRESHOLD,
		TreatMissingData:   awscloudwatch.TreatMissingData_NOT_BREACHING,
		Metric: elb.Metrics().HttpCodeTarget(awselb.HttpCodeTarget_TARGET_5XX_COUNT, &awscloudwatch.MetricOptions{
			Period: awscdk.Duration_Minutes(jsii.Number(5)),
		}),
	})
	if alarmAction != nil {
		alarm.AddAlarmAction(alarmAction)
	}
	alarm = awscloudwatch.NewAlarm(stack, props.MkId(prefix+"UnHealthyHostCountAlarm"), &awscloudwatch.AlarmProps{
		AlarmName:          props.MkId(prefix + "UnHealthyHostCountAlarm"),
		EvaluationPeriods:  jsii.Number(1),
		Threshold:          jsii.Number(1),
		DatapointsToAlarm:  jsii.Number(1),
		AlarmDescription:   jsii.String("UnHealthyHostCount >= 1 for 1 datapoints within 5 minutes"),
		ComparisonOperator: awscloudwatch.ComparisonOperator_GREATER_THAN_OR_EQUAL_TO_THRESHOLD,
		TreatMissingData:   awscloudwatch.TreatMissingData_NOT_BREACHING,
		Metric: elb.Metrics().Custom(props.MkId("UnHealthyHostCount"), &awscloudwatch.MetricOptions{
			Period: awscdk.Duration_Minutes(jsii.Number(5)),
		}),
	})
	if alarmAction != nil {
		alarm.AddAlarmAction(alarmAction)
	}
}

func AddRdsAlarms(stack awscdk.Stack, rds awsrds.DatabaseCluster,
	alarmAction awscloudwatch.IAlarmAction, props *JetstoreOneStackProps) {

	var alarm awscloudwatch.Alarm
	alarm = awscloudwatch.NewAlarm(stack, props.MkId("DiskQueueDepthAlarm"), &awscloudwatch.AlarmProps{
		AlarmName:          props.MkId("DiskQueueDepthAlarm"),
		EvaluationPeriods:  jsii.Number(1),
		DatapointsToAlarm:  jsii.Number(1),
		Threshold:          jsii.Number(80),
		AlarmDescription:   jsii.String("DiskQueueDepth >= 80 for 1 datapoints within 5 minutes"),
		ComparisonOperator: awscloudwatch.ComparisonOperator_GREATER_THAN_OR_EQUAL_TO_THRESHOLD,
		TreatMissingData:   awscloudwatch.TreatMissingData_NOT_BREACHING,
		Metric: rds.Metric(props.MkId("DiskQueueDepth"), &awscloudwatch.MetricOptions{
			Period: awscdk.Duration_Minutes(jsii.Number(5)),
		}),
	})
	if alarmAction != nil {
		alarm.AddAlarmAction(alarmAction)
	}
	alarm = awscloudwatch.NewAlarm(stack, props.MkId("CPUUtilizationAlarm"), &awscloudwatch.AlarmProps{
		AlarmName:          props.MkId("CPUUtilizationAlarm"),
		EvaluationPeriods:  jsii.Number(1),
		DatapointsToAlarm:  jsii.Number(1),
		Threshold:          jsii.Number(*props.CpuUtilizationAlarmThreshold),
		AlarmDescription:   jsii.String(fmt.Sprintf("CPUUtilization > %.1f for 1 datapoints within 5 minutes", *props.CpuUtilizationAlarmThreshold)),
		ComparisonOperator: awscloudwatch.ComparisonOperator_GREATER_THAN_THRESHOLD,
		TreatMissingData:   awscloudwatch.TreatMissingData_NOT_BREACHING,
		Metric: rds.MetricCPUUtilization(&awscloudwatch.MetricOptions{
			Period: awscdk.Duration_Minutes(jsii.Number(5)),
		}),
	})
	if alarmAction != nil {
		alarm.AddAlarmAction(alarmAction)
	}
	alarm = awscloudwatch.NewAlarm(stack, props.MkId("ServerlessDatabaseCapacityAlarm"), &awscloudwatch.AlarmProps{
		AlarmName:          props.MkId("ServerlessDatabaseCapacityAlarm"),
		EvaluationPeriods:  jsii.Number(1),
		Threshold:          jsii.Number(*props.DbMaxCapacity * 0.8),
		DatapointsToAlarm:  jsii.Number(1),
		AlarmDescription:   jsii.String("ServerlessDatabaseCapacity >= MAX_CAPACITY*0.8 for 1 datapoints within 5 minutes"),
		ComparisonOperator: awscloudwatch.ComparisonOperator_GREATER_THAN_OR_EQUAL_TO_THRESHOLD,
		TreatMissingData:   awscloudwatch.TreatMissingData_NOT_BREACHING,
		Metric: rds.Metric(props.MkId("ServerlessDatabaseCapacity"), &awscloudwatch.MetricOptions{
			Period: awscdk.Duration_Minutes(jsii.Number(5)),
		}),
	})
	if alarmAction != nil {
		alarm.AddAlarmAction(alarmAction)
	}
	// 1 ACU = 2 GB = 2 * 1024*1024*1024 bytes = 2147483648 bytes
	// Alarm threshold in bytes, MIN_CAPACITY in ACU
	alarm = awscloudwatch.NewAlarm(stack, props.MkId("FreeableMemoryAlarm"), &awscloudwatch.AlarmProps{
		AlarmName:          props.MkId("FreeableMemoryAlarm"),
		EvaluationPeriods:  jsii.Number(1),
		Threshold:          jsii.Number(*props.DbMinCapacity * 2147483648 / 2.0),
		DatapointsToAlarm:  jsii.Number(1),
		AlarmDescription:   jsii.String("FreeableMemory < MIN_CAPACITY/2 in bytes for 1 datapoints within 5 minutes"),
		ComparisonOperator: awscloudwatch.ComparisonOperator_LESS_THAN_THRESHOLD,
		TreatMissingData:   awscloudwatch.TreatMissingData_NOT_BREACHING,
		Metric: rds.Metric(props.MkId("FreeableMemory"), &awscloudwatch.MetricOptions{
			Period: awscdk.Duration_Minutes(jsii.Number(5)),
		}),
	})
	if alarmAction != nil {
		alarm.AddAlarmAction(alarmAction)
	}
}

// Lambda Errors alarms
// --------------------
// A Lambda that runs unattended -- on a schedule, on an S3 or SQS event, from Secrets Manager --
// has no caller to see it fail, and a failure that stops it before or because of the database (a
// bad setting at start-up, the database unreachable, a credential that no longer works) leaves no
// row anywhere. Its Errors metric is the one place those show outside its log, so each such Lambda
// gets an alarm on it.
//
// The alarms are for failures nothing else records, so a Lambda whose failure is already recorded
// is excluded: alarming on it would notify on every routine pipeline failure. The compute pipes
// state machine runs each of its Lambdas under a States.ALL catch routed to the status update
// (RunErrorStatus, build_cpipes_sm.go), which writes the failure to pipeline_execution_status. The
// status update itself is alarmed: if it fails, nothing records the run's failure.
//
// Every exclusion is listed in lambdaErrorAlarmExcluded with its reason, so the coverage test can
// tell an exclusion from an omission.

// Two periods, because the two kinds of trigger differ in how a failure arrives.
const (
	// lambdaErrorEventPeriodMinutes is for event-driven Lambdas: a failure is usually one of
	// many invocations, and five minutes is the period every other alarm in the stack uses.
	lambdaErrorEventPeriodMinutes = 5
	// lambdaErrorScheduledPeriodMinutes is for Lambdas run on a schedule of a day or more. An
	// asynchronous invocation that fails is retried twice over a few minutes, so a five-minute
	// period can split one failed run across two periods and two notifications; an hour holds
	// a run and its retries in one, and leaves the alarm in ALARM for the rest of the hour,
	// which is what someone opening the console without an alarm topic will see.
	lambdaErrorScheduledPeriodMinutes = 60
)

// lambdaErrorAlarm is one Lambda to watch. Field names the JetStoreStackComponents field the
// function is held in, and gives the alarm its name.
type lambdaErrorAlarm struct {
	Field         string
	Function      awslambda.IFunction
	PeriodMinutes float64
}

// lambdaErrorAlarmExcluded names the Lambda fields of JetStoreStackComponents deliberately left
// without an Errors alarm, with the reason.
var lambdaErrorAlarmExcluded = map[string]string{
	"ApiGatewayLambda":          "its caller receives the error as an HTTP response",
	"ApiGatewayTestLambda":      "a test endpoint",
	"CpipesStartShardingLambda": caughtByStateMachine,
	"CpipesStartReducingLambda": caughtByStateMachine,
	"CpipesNodeLambda":          caughtByStateMachine,
	"CpipesNativeNodeLambda":    caughtByStateMachine,
	"CpipesPythonNodeLambda":    caughtByStateMachine,
	"RunReportsLambda":          caughtByStateMachine,
	"CpipesRunReportsLambda":    caughtByStateMachine,
}

const caughtByStateMachine = "its failure is caught by the state machine and recorded in " +
	"pipeline_execution_status by the status update"

// lambdaErrorAlarms lists every Lambda that runs unattended, built or not: a Lambda the
// deployment did not build has a nil Function and is skipped by AddLambdaErrorAlarms.
func (jsComp *JetStoreStackComponents) lambdaErrorAlarms() []lambdaErrorAlarm {
	event := func(field string, fn awslambda.IFunction) lambdaErrorAlarm {
		return lambdaErrorAlarm{Field: field, Function: fn, PeriodMinutes: lambdaErrorEventPeriodMinutes}
	}
	scheduled := func(field string, fn awslambda.IFunction) lambdaErrorAlarm {
		return lambdaErrorAlarm{Field: field, Function: fn, PeriodMinutes: lambdaErrorScheduledPeriodMinutes}
	}
	// A nil interface field converts to a nil awslambda.IFunction, whatever its declared type,
	// so the nil test in AddLambdaErrorAlarms holds for each of these.
	return []lambdaErrorAlarm{
		// Daily, on an EventBridge rule (RunPurgeDataLambdaDaily), when RETENTION_DAYS is set.
		scheduled("PurgeDataLambda", jsComp.PurgeDataLambda),
		// Invoked by Secrets Manager on each secret's rotation schedule.
		scheduled("SecretRotationLambda", jsComp.SecretRotationLambda),
		// Register keys: S3 object events, and the optional SQS queue.
		event("RegisterKeyV2Lambda", jsComp.RegisterKeyV2Lambda),
		event("SqsRegisterKeyLambda", jsComp.SqsRegisterKeyLambda),
		// The state machines' status update, which records every other state-machine Lambda's
		// failure and so has nothing to record its own.
		event("StatusUpdateLambda", jsComp.StatusUpdateLambda),
		// EventBridge, on the infer auto scaling group's instance launch.
		event("InferLifecycleHookLambda", jsComp.InferLifecycleHookLambda),
	}
}

// AddLambdaErrorAlarms adds an alarm on the Errors metric of each unattended Lambda the stack
// built: any error, summed over the Lambda's period, in one datapoint. Missing data -- no
// invocation -- is not breaching. Like every other alarm here, it is created whether or not
// JETS_SNS_ALARM_TOPIC_ARN is set, and sends to the topic only when it is.
func (jsComp *JetStoreStackComponents) AddLambdaErrorAlarms(stack awscdk.Stack, alarmAction awscloudwatch.IAlarmAction, props *JetstoreOneStackProps) {
	for _, la := range jsComp.lambdaErrorAlarms() {
		if la.Function == nil {
			continue
		}
		alarm := awscloudwatch.NewAlarm(stack, props.MkId(la.Field+"ErrorsAlarm"), &awscloudwatch.AlarmProps{
			AlarmName:         props.MkId(la.Field + "Errors"),
			EvaluationPeriods: jsii.Number(1),
			DatapointsToAlarm: jsii.Number(1),
			Threshold:         jsii.Number(1),
			AlarmDescription: jsii.String(fmt.Sprintf(
				"%s Errors >= 1 for 1 datapoints within %g minutes: a failure that may have left no row "+
					"in the database (a setting read at start-up, the database unreachable); see the function's log",
				la.Field, la.PeriodMinutes)),
			ComparisonOperator: awscloudwatch.ComparisonOperator_GREATER_THAN_OR_EQUAL_TO_THRESHOLD,
			TreatMissingData:   awscloudwatch.TreatMissingData_NOT_BREACHING,
			Metric: la.Function.MetricErrors(&awscloudwatch.MetricOptions{
				Period:    awscdk.Duration_Minutes(jsii.Number(la.PeriodMinutes)),
				Statistic: jsii.String("Sum"),
			}),
		})
		if alarmAction != nil {
			alarm.AddAlarmAction(alarmAction)
		}
	}
}

// State machine execution alarms
// ------------------------------
// A state machine execution that times out or is aborted stops where it is: a task's
// States.ALL catch (MkCatchProps) catches the errors of its own state, not the end of the
// execution, so the status update never runs. Until 2026-12-20 the run's row in
// pipeline_execution_status then stayed submitted until StartPendingTasks marked it timed_out,
// ten minutes past its state machine's timeout (timeOutSubmittedSQL,
// jets/datatable/pipeline_execution.go), and nothing wrote a failed-run metric. Since then the
// execution end rule (AddExecutionEndRule, execution_end_rule.go) sends each such end to the
// status update, which records the run failed and writes autoServerFailed's metric (a loader
// run's too: the execution input carries no cpipes env to tell it is one); these alarms still
// name the execution. Step Functions counts both ends of an execution in its own
// metrics, ExecutionsTimedOut and ExecutionsAborted (namespace AWS/States, dimension
// StateMachineArn), so each state machine that runs a pipeline or reports gets an alarm on
// each. The timeout is the state machine's own: cpipesSM's and cpipesNativeSM's
// JETS_CPIPES_SM_TIMEOUT_MIN, 60 minutes by default (buildCpipesSMInternal), and reportsSM's
// one hour (BuildRunReportsSM). An abort is a StopExecution, from the console or the API.
//
// Every state machine field of JetStoreStackComponents is listed in stateMachineAlarms, or in
// stateMachineAlarmExcluded with its reason, so the coverage test can tell an exclusion from an
// omission.

// stateMachineAlarmPeriodMinutes is the period of the state machine alarms, the period of the
// event-driven alarms above.
const stateMachineAlarmPeriodMinutes = 5

// stateMachineAlarm is one state machine to watch. Field names the JetStoreStackComponents field
// the state machine is held in, and gives the alarms their names.
type stateMachineAlarm struct {
	Field        string
	StateMachine sfn.StateMachine
}

// stateMachineAlarmExcluded names the state machine fields of JetStoreStackComponents
// deliberately left without the execution alarms, with the reason. None is today.
var stateMachineAlarmExcluded = map[string]string{}

// stateMachineAlarmMetrics are the two metrics alarmed on each state machine: the end of an
// execution that the status update does not see. Suffix is the end of the alarm's name.
var stateMachineAlarmMetrics = []struct {
	Suffix string
	What   string
	Metric func(sfn.StateMachine, *awscloudwatch.MetricOptions) awscloudwatch.Metric
}{
	{"ExecutionsTimedOut", "an execution ran past the state machine's timeout",
		func(sm sfn.StateMachine, o *awscloudwatch.MetricOptions) awscloudwatch.Metric {
			return sm.MetricTimedOut(o)
		}},
	{"ExecutionsAborted", "an execution was stopped (StopExecution)",
		func(sm sfn.StateMachine, o *awscloudwatch.MetricOptions) awscloudwatch.Metric {
			return sm.MetricAborted(o)
		}},
}

// stateMachineAlarms lists every state machine that runs a pipeline or reports, built or not: a
// state machine the deployment did not build (cpipesNativeSM without DEPLOY_CPIPES_NATIVE,
// reportsSM with JETS_SKIP_REPORTS_SM) has a nil StateMachine and is skipped by
// AddStateMachineAlarms.
func (jsComp *JetStoreStackComponents) stateMachineAlarms() []stateMachineAlarm {
	return []stateMachineAlarm{
		{Field: "CpipesSM", StateMachine: jsComp.CpipesSM},
		{Field: "CpipesNativeSM", StateMachine: jsComp.CpipesNativeSM},
		{Field: "ReportsSM", StateMachine: jsComp.ReportsSM},
	}
}

// stateMachineAlarmNames are the names of the alarms AddStateMachineAlarms may create, for
// every state machine listed, built or not (stackAlarmNames).
func (jsComp *JetStoreStackComponents) stateMachineAlarmNames(props *JetstoreOneStackProps) []string {
	var names []string
	for _, sa := range jsComp.stateMachineAlarms() {
		for _, m := range stateMachineAlarmMetrics {
			names = append(names, *props.MkId(sa.Field + m.Suffix))
		}
	}
	return names
}

// AddStateMachineAlarms adds, on each state machine the stack built, an alarm on its
// ExecutionsTimedOut and one on its ExecutionsAborted: one execution, summed over five
// minutes, in one datapoint. Missing data -- no execution ending that way -- is not breaching.
// Like every other alarm here, each is created whether or not JETS_SNS_ALARM_TOPIC_ARN is set,
// and sends to the topic only when it is.
func (jsComp *JetStoreStackComponents) AddStateMachineAlarms(stack awscdk.Stack, alarmAction awscloudwatch.IAlarmAction, props *JetstoreOneStackProps) {
	for _, sa := range jsComp.stateMachineAlarms() {
		if sa.StateMachine == nil {
			continue
		}
		for _, m := range stateMachineAlarmMetrics {
			alarm := awscloudwatch.NewAlarm(stack, props.MkId(sa.Field+m.Suffix+"Alarm"), &awscloudwatch.AlarmProps{
				AlarmName:         props.MkId(sa.Field + m.Suffix),
				EvaluationPeriods: jsii.Number(1),
				DatapointsToAlarm: jsii.Number(1),
				Threshold:         jsii.Number(1),
				AlarmDescription: jsii.String(fmt.Sprintf(
					"%s %s >= 1 for 1 datapoints within %d minutes: %s, so its status update did not run "+
						"and its run is recorded failed by the execution end rule; see the execution's history",
					sa.Field, m.Suffix, stateMachineAlarmPeriodMinutes, m.What)),
				ComparisonOperator: awscloudwatch.ComparisonOperator_GREATER_THAN_OR_EQUAL_TO_THRESHOLD,
				TreatMissingData:   awscloudwatch.TreatMissingData_NOT_BREACHING,
				Metric: m.Metric(sa.StateMachine, &awscloudwatch.MetricOptions{
					Period:    awscdk.Duration_Minutes(jsii.Number(stateMachineAlarmPeriodMinutes)),
					Statistic: jsii.String("Sum"),
				}),
			})
			if alarmAction != nil {
				alarm.AddAlarmAction(alarmAction)
			}
		}
	}
}

// AddSecretRotationFailedRule adds an EventBridge rule on the default bus that sends to topic
// every RotationFailed event Secrets Manager logs for one of secrets, the stack's own, and
// nothing when topic is nil (JETS_SNS_ALARM_TOPIC_ARN unset) or secrets is empty.
//
// It is for what SecretRotationLambdaErrors cannot see: a rotation that fails before the
// Lambda runs, which records nothing in the database and has no Errors datapoint (Secrets
// Manager unable to invoke the function: a permission, throttling, a deleted function). A step
// that fails inside the Lambda fails the rotation too, so, on the reading below, it notifies
// twice: once by the alarm and once by this rule. Settled from AWS's documentation, 2026-12-17:
//
//   - RotationFailed is "generated by the Secrets Manager service when rotation fails", a
//     CloudTrail entry with detail-type "AWS Service Event via CloudTrail" (Secrets Manager
//     User Guide, "AWS CloudTrail entries for Secrets Manager"). Secrets Manager's native
//     EventBridge events are Secret Label Updated only, which never names a failure ("Secret
//     event notifications");
//   - an event with a CloudTrail detail-type reaches the default bus only from an account with
//     a CloudTrail trail that is logging ("you must enable a CloudTrail trail with logging",
//     EventBridge User Guide, "AWS service events delivered via AWS CloudTrail"), and on a
//     best-effort basis (EventBridge Events Reference, "AWS Secrets Manager events"). The stack
//     creates no trail.
//
// Not settled by it: the documentation does not list the causes of a RotationFailed, so that a
// Lambda Secrets Manager could not invoke raises one is the reading of "when rotation fails",
// not a documented case.
//
// **The rule matches the stack's secrets by their full ARN, on
// detail.additionalEventData.SecretId.** The documentation names no field of a RotationFailed
// entry that holds the secret, so until 2026-12-19 the rule sent a rotation failure of any
// secret in the account and region. A RotationFailed entry read from a deployed stack's
// CloudTrail event history on 2026-12-17 names the secret's ARN there (and the version in
// requestID). The stack creates each of the secrets it rotates, so it holds their full ARNs
// (each a token resolving at deploy, suffix included), and an exact match is both simpler and
// tighter than a prefix match on the ARN without its generated suffix, which only a secret
// imported by name would need. **The risk of a pattern on a field is that a field the event
// does not carry matches nothing, silently**, so the field is the one read from an event, not
// one inferred, and the Installation Guide's Stack components page names it.
//
// The topic is imported, so the stack cannot add to its policy; the target publishes with a
// role of its own (EventBridge User Guide, "Using resource-based policies for Amazon
// EventBridge": for an SNS target EventBridge can use either an IAM execution role or a
// resource-based policy), granted sns:Publish on the topic. A topic encrypted with a customer
// managed key also needs that key's policy to let the role use it, and a topic in another
// account a statement allowing the role; the Installation Guide's Stack components page says
// so.
func AddSecretRotationFailedRule(stack awscdk.Stack, topic awssns.ITopic, secrets []awssecretsmanager.ISecret,
	props *JetstoreOneStackProps) {
	if topic == nil || len(secrets) == 0 {
		return
	}
	secretArns := make([]*string, 0, len(secrets))
	for _, secret := range secrets {
		secretArns = append(secretArns, secret.SecretArn())
	}
	rule := awsevents.NewRule(stack, props.MkId("SecretRotationFailedRule"), &awsevents.RuleProps{
		RuleName: props.MkId("secretRotationFailed"),
		Description: jsii.String("Secrets Manager RotationFailed events for this stack's secrets, " +
			"to the alarm topic; delivered only when the account has a CloudTrail trail logging"),
		EventPattern: &awsevents.EventPattern{
			Source:     jsii.Strings("aws.secretsmanager"),
			DetailType: jsii.Strings("AWS Service Event via CloudTrail"),
			Detail: &map[string]any{
				"eventSource":         []string{"secretsmanager.amazonaws.com"},
				"eventName":           []string{"RotationFailed"},
				"additionalEventData": map[string]any{"SecretId": secretArns},
			},
		},
	})
	rule.AddTarget(awseventstargets.NewSnsTopic(topic, &awseventstargets.SnsTopicProps{
		AuthorizeUsingRole: jsii.Bool(true),
	}))
}
