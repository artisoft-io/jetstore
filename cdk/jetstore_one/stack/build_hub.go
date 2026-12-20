package stack

// Build the hub and spoke transport.
//
// A stack is a hub when JETS_HUB_ENABLED=true, and a spoke when JETS_HUB_BUCKET and
// JETS_HUB_STACK_ID name its parent hub's bucket and its place in the parent's fleet.
// It may be both: a hub that is a spoke of another hub. With none of the JETS_HUB_*
// settings set, this builds nothing and puts nothing on the apiserver, so a stack that
// has never heard of the hub synthesises the template it synthesised before
// (TestHubUnsetBuildsNothing).
//
// The settings are read and refused by jets/hub/transport (HubSettingsFromEnv,
// SpokeSettingsFromEnv), the functions the apiserver reads them with, so the synth
// refuses what the apiserver would.
//
// A hub builds one bucket, with a prefix per spoke (the layout is transport's
// Key), whose policy lets each spoke's account write its own prefix's telemetry/,
// acks/ and results/, and read and list its own requests/; and three alarms on the
// metrics its ingestion writes. A spoke grants the apiserver's task role the same, on
// its own prefix of its parent's bucket. The apiserver's loops that use these are
// started by the same settings on the apiserver's environment.

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awscloudwatch"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	"github.com/aws/aws-cdk-go/awscdk/v2/awss3"
	constructs "github.com/aws/constructs-go/constructs/v10"
	jsii "github.com/aws/jsii-runtime-go"
)

// hubMetricNamespace is the namespace of the metrics the hub's ingestion writes.
const hubMetricNamespace = "JetStore/Hub"

// hubAlarmPeriod is the period of the hub's alarms. Each metric is a count the
// ingestion writes once a cycle, so the alarm reads the cycle's largest count in
// the period: a period longer than a cycle sees every cycle.
const hubAlarmPeriod = 15

// hubAlarms are the hub's three alarms: the metric each watches, and what its
// firing means. A spoke's name is never in a metric, so the alarm says how many
// and the fleet screen says which.
var hubAlarms = []struct{ metric, description string }{
	{"SilentSpokes", "SilentSpokes >= 1: a spoke has sent no batch within JETS_HUB_SILENT_AFTER_MIN; the fleet screen names it"},
	{"FailedRuns", "FailedRuns >= 1: a spoke reported a failed run in the last ingestion cycle; the fleet screen names it"},
	{"FiringAlarms", "FiringAlarms >= 1: a spoke reported one of its own alarms in ALARM in the last ingestion cycle; the fleet screen names it"},
}

// hubPlan is what the settings ask for: a hub, a spoke, both or neither.
type hubPlan struct {
	hub   *transport.HubSettings
	spoke *transport.SpokeSettings
}

// hubPlanFromEnv reads the settings, and refuses wrong ones with the message the
// synth stops on.
func hubPlanFromEnv() (hubPlan, error) {
	var plan hubPlan
	h, isHub, err := transport.HubSettingsFromEnv()
	if err != nil {
		return hubPlan{}, fmt.Errorf("the hub's settings: %v", err)
	}
	if isHub {
		plan.hub = &h
	}
	s, isSpoke, err := transport.SpokeSettingsFromEnv()
	if err != nil {
		return hubPlan{}, fmt.Errorf("the spoke's settings: %v", err)
	}
	if isSpoke {
		plan.spoke = &s
	}
	return plan, nil
}

// BuildHub builds the hub's bucket, its policy and its alarms on a hub, grants the
// apiserver its parent's bucket on a spoke, and sets HubUiEnvironment for the
// apiserver either way; or does nothing when no JETS_HUB_* setting is set. It grants
// EcsTaskRole, so it is called after the role exists and before BuildUiService.
func (jsComp *JetStoreStackComponents) BuildHub(scope constructs.Construct, stack awscdk.Stack,
	props *JetstoreOneStackProps, alarmAction awscloudwatch.IAlarmAction) {
	plan, err := hubPlanFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	if plan.hub == nil && plan.spoke == nil {
		return
	}
	jsComp.HubUiEnvironment = map[string]*string{}
	if plan.hub != nil {
		jsComp.buildHubSide(stack, props, alarmAction, plan.hub)
	}
	if plan.spoke != nil {
		jsComp.buildSpokeSide(stack, plan.spoke)
		jsComp.HubUiEnvironment[transport.EnvHubAlarmNames] = jsii.String(
			strings.Join(jsComp.stackAlarmNames(props, plan.hub != nil), ","))
	}
}

// stackAlarmNames are the names of every CloudWatch alarm the stack may create, with
// the stack's suffix (props.MkId): AddJetStoreAlarms, AddElbAlarms on the UI's load
// balancer, AddRdsAlarms, AddLambdaErrorAlarms for every Lambda it may watch, built or
// not, and the hub's own when the stack is a hub. The publisher reads the states of
// these alarms and no others (jets/hub/publish), because an account may hold the alarms
// of several stacks and only their names tell them apart: with JETS_STACK_SUFFIX unset
// a name has no suffix, so no rule on the name alone would do. A name listed for an
// alarm the deployment did not build reads nothing.
//
// TestStackAlarmNamesNameEveryAlarm holds the list to the alarms a synthesised stack
// has, so an alarm added to the stack without its name here fails.
func (jsComp *JetStoreStackComponents) stackAlarmNames(props *JetstoreOneStackProps, hub bool) []string {
	loader, server := props.FailedRunMetricNames()
	names := []string{*loader, *server}
	// AddElbAlarms(stack, "UiElb", ...) in jetstore_one.go. The lists open on a line of
	// their own: jets/hub/ingest's TestMetricsAreTheAlarms reads hubAlarms from this
	// file as each `{"<metric>", "` it holds.
	elb := []string{
		"TargetResponseTimeAlarm", "ServerErrorsAlarm", "UnHealthyHostCountAlarm"}
	for _, n := range elb {
		names = append(names, *props.MkId("UiElb" + n))
	}
	rds := []string{
		"DiskQueueDepthAlarm", "CPUUtilizationAlarm", "ServerlessDatabaseCapacityAlarm", "FreeableMemoryAlarm"}
	for _, n := range rds {
		names = append(names, *props.MkId(n))
	}
	for _, la := range jsComp.lambdaErrorAlarms() {
		names = append(names, *props.MkId(la.Field + "Errors"))
	}
	if hub {
		for _, a := range hubAlarms {
			names = append(names, *props.MkId("hub" + a.metric))
		}
	}
	return names
}

// passSet puts each setting the deployment sets on the apiserver's environment,
// as it is set: the apiserver reads it with the function the plan was read with.
// An unset one is left off, rather than passed empty as most of uiEnvironment is.
func (jsComp *JetStoreStackComponents) passSet(names []string) {
	for _, name := range names {
		if v := os.Getenv(name); v != "" {
			jsComp.HubUiEnvironment[name] = jsii.String(v)
		}
	}
}

func (jsComp *JetStoreStackComponents) buildHubSide(stack awscdk.Stack, props *JetstoreOneStackProps,
	alarmAction awscloudwatch.IAlarmAction, hub *transport.HubSettings) {
	// SSE-S3 rather than KMS: a spoke writing with a key of the hub's would need a
	// grant on the key as well as on the bucket, a second policy per spoke. Object
	// ownership BucketOwnerEnforced, so every object a spoke writes is the hub's, and
	// no ACL is read. No lifecycle rule: how long the hub keeps its spokes' objects is
	// the hub operator's decision. RETAIN, so deleting the stack does not delete what
	// the fleet sent; a bucket left behind is named in the stack's outputs.
	jsComp.HubBucket = awss3.NewBucket(stack, props.MkId("HubBucket"), &awss3.BucketProps{
		BlockPublicAccess: awss3.BlockPublicAccess_BLOCK_ALL(),
		EnforceSSL:        jsii.Bool(true),
		Encryption:        awss3.BucketEncryption_S3_MANAGED,
		ObjectOwnership:   awss3.ObjectOwnership_BUCKET_OWNER_ENFORCED,
		RemovalPolicy:     awscdk.RemovalPolicy_RETAIN,
	})
	// The contract lets no PHI or PII into a batch, request, ack or result.
	if phiTagName != nil {
		awscdk.Tags_Of(jsComp.HubBucket).Add(phiTagName, jsii.String("false"), nil)
	}
	if piiTagName != nil {
		awscdk.Tags_Of(jsComp.HubBucket).Add(piiTagName, jsii.String("false"), nil)
	}
	if descriptionTagName != nil {
		awscdk.Tags_Of(jsComp.HubBucket).Add(descriptionTagName, jsii.String("Bucket the spokes of this hub send telemetry and results to"), nil)
	}

	// Per spoke, its account may write its own telemetry/, acks/ and results/, and read
	// and list its own requests/: three statements, since one statement gives its
	// actions on all its resources. Nothing grants a delete, and a write must be
	// conditional (the statement after the loop), so a spoke can neither remove nor
	// overwrite an object, its own included.
	bucketArn := jsComp.HubBucket.BucketArn()
	accounts := make([]awsiam.IPrincipal, 0, len(hub.Spokes))
	for i, spoke := range hub.Spokes {
		principal := awsiam.NewAccountPrincipal(jsii.String(spoke.Account))
		accounts = append(accounts, principal)
		prefix, _ := transport.SpokePrefix(spoke.StackID)
		jsComp.HubBucket.AddToResourcePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
			Sid:        jsii.String(fmt.Sprintf("Spoke%dWrite", i+1)),
			Principals: &[]awsiam.IPrincipal{principal},
			Actions:    jsii.Strings("s3:PutObject"),
			Resources: &[]*string{
				jsComp.HubBucket.ArnForObjects(jsii.String(prefix + string(transport.Telemetry) + "/*")),
				jsComp.HubBucket.ArnForObjects(jsii.String(prefix + string(transport.Acks) + "/*")),
				jsComp.HubBucket.ArnForObjects(jsii.String(prefix + string(transport.Results) + "/*")),
			},
		}))
		jsComp.HubBucket.AddToResourcePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
			Sid:        jsii.String(fmt.Sprintf("Spoke%dReadRequests", i+1)),
			Principals: &[]awsiam.IPrincipal{principal},
			Actions:    jsii.Strings("s3:GetObject"),
			Resources:  &[]*string{jsComp.HubBucket.ArnForObjects(jsii.String(prefix + string(transport.Requests) + "/*"))},
		}))
		jsComp.HubBucket.AddToResourcePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
			Sid:        jsii.String(fmt.Sprintf("Spoke%dListRequests", i+1)),
			Principals: &[]awsiam.IPrincipal{principal},
			Actions:    jsii.Strings("s3:ListBucket"),
			Resources:  &[]*string{bucketArn},
			Conditions: &map[string]any{
				"StringLike": map[string]any{"s3:prefix": prefix + string(transport.Requests) + "/*"},
			},
		}))
	}
	// A spoke's write without If-None-Match is refused (S3's s3:if-none-match
	// condition key), so the refusal to overwrite does not rest on the spoke's code.
	jsComp.HubBucket.AddToResourcePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Sid:        jsii.String("SpokesWriteOnlyNewObjects"),
		Effect:     awsiam.Effect_DENY,
		Principals: &accounts,
		Actions:    jsii.Strings("s3:PutObject"),
		Resources:  &[]*string{jsComp.HubBucket.ArnForObjects(jsii.String(transport.SpokesPrefix + "*"))},
		Conditions: &map[string]any{
			"Null": map[string]any{"s3:if-none-match": "true"},
		},
	}))

	// The hub's apiserver reads every spoke's objects and writes the requests. It runs
	// as EcsTaskRole, which every ECS task of the stack shares (jetstore_one.go), so
	// the grant is the three actions the transport calls (s3store.Store), and no delete.
	jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("s3:GetObject", "s3:PutObject"),
		Resources: &[]*string{jsComp.HubBucket.ArnForObjects(jsii.String("*"))},
	}))
	jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("s3:ListBucket"),
		Resources: &[]*string{bucketArn},
	}))

	for _, a := range hubAlarms {
		alarm := awscloudwatch.NewAlarm(stack, props.MkId("Hub"+a.metric+"Alarm"), &awscloudwatch.AlarmProps{
			AlarmName:          props.MkId("hub" + a.metric),
			EvaluationPeriods:  jsii.Number(1),
			DatapointsToAlarm:  jsii.Number(1),
			Threshold:          jsii.Number(1),
			AlarmDescription:   jsii.String(a.description),
			ComparisonOperator: awscloudwatch.ComparisonOperator_GREATER_THAN_OR_EQUAL_TO_THRESHOLD,
			TreatMissingData:   awscloudwatch.TreatMissingData_NOT_BREACHING,
			Metric: awscloudwatch.NewMetric(&awscloudwatch.MetricProps{
				Namespace:  jsii.String(hubMetricNamespace),
				MetricName: jsii.String(a.metric),
				Period:     awscdk.Duration_Minutes(jsii.Number(hubAlarmPeriod)),
				Statistic:  jsii.String("Maximum"),
			}),
		})
		if alarmAction != nil {
			alarm.AddAlarmAction(alarmAction)
		}
	}

	jsComp.passSet(transport.HubSettingNames())
	jsComp.HubUiEnvironment[transport.EnvHubSelfBucket] = jsComp.HubBucket.BucketName()

	// The spokes' deployments name this bucket in JETS_HUB_BUCKET.
	awscdk.NewCfnOutput(stack, jsii.String("HubBucketName"), &awscdk.CfnOutputProps{
		Value:       jsComp.HubBucket.BucketName(),
		Description: jsii.String("The hub's bucket, which each spoke names in JETS_HUB_BUCKET"),
	})
}

func (jsComp *JetStoreStackComponents) buildSpokeSide(stack awscdk.Stack, spoke *transport.SpokeSettings) {
	// The parent's bucket is in another stack, and usually another account, so it is
	// named rather than referenced. The grant is on the shared EcsTaskRole, as the
	// hub side's is, and on this spoke's own prefix only; the parent's bucket policy
	// grants this account the same, and S3 needs both.
	bucketArn := "arn:aws:s3:::" + spoke.Bucket
	objects := func(f transport.Folder) *string {
		p, _ := transport.Prefix(spoke.StackID, f)
		return jsii.String(bucketArn + "/" + p + "*")
	}
	requests, _ := transport.Prefix(spoke.StackID, transport.Requests)
	jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("s3:PutObject"),
		Resources: &[]*string{objects(transport.Telemetry), objects(transport.Acks), objects(transport.Results)},
	}))
	jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("s3:GetObject"),
		Resources: &[]*string{objects(transport.Requests)},
	}))
	jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("s3:ListBucket"),
		Resources: jsii.Strings(bucketArn),
		Conditions: &map[string]any{
			"StringLike": map[string]any{"s3:prefix": requests + "*"},
		},
	}))
	// The publisher reports the states of this stack's alarms, so it reads them: this
	// account and region's alarms, and nothing else of CloudWatch.
	jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("cloudwatch:DescribeAlarms"),
		Resources: jsii.Strings(fmt.Sprintf("arn:aws:cloudwatch:%s:%s:alarm:*", *stack.Region(), *stack.Account())),
	}))
	jsComp.passSet(transport.SpokeSettingNames())
}
