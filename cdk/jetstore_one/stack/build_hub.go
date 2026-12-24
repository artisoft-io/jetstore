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
// A hub builds one bucket, with a prefix per spoke under the spoke's account (the
// layout is transport's Key), whose policy lets each spoke's account write its own
// account's telemetry/, acks/ and results/, and read and list its own requests/; and
// three alarms on the metrics its ingestion writes. A spoke grants the apiserver's
// task role the same, on its own prefix of its parent's bucket. The apiserver's loops
// that use these are started by the same settings on the apiserver's environment.
//
// The grants are the apiserver's alone: a stack that is a hub or a spoke gives the
// apiserver a task role of its own, ApiserverTaskRole, which holds everything the
// shared EcsTaskRole holds (newApiserverTaskRole) and the hub's grants besides, so the
// stack's other ECS tasks do not hold them.

import (
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awscloudwatch"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	"github.com/aws/aws-cdk-go/awscdk/v2/awss3"
	constructs "github.com/aws/constructs-go/constructs/v10"
	jsii "github.com/aws/jsii-runtime-go"
)

// hubAlarms are the hub's three alarms: the metric each watches, one of
// transport.HubMetrics, and what its firing means. A spoke's name is never in a
// metric, so the alarm says how many and the fleet screen says which. The ingestion
// writes the same metrics (jets/hub/ingest), named by the same package, with the
// stack's suffix (transport.HubMetricName); TestHubAlarmsWatchTheIngestionsMetrics
// holds this list to transport's.
var hubAlarms = []struct{ metric, description string }{
	{transport.MetricSilentSpokes, "SilentSpokes >= 1: a spoke has sent no batch within JETS_HUB_SILENT_AFTER_MIN; the fleet screen names it"},
	{transport.MetricFailedRuns, "FailedRuns >= 1: a spoke reported a failed run in the last ingestion cycle; the fleet screen names it"},
	{transport.MetricFiringAlarms, "FiringAlarms >= 1: a spoke reported one of its own alarms in ALARM in the last ingestion cycle; the fleet screen names it"},
}

// UiElbAlarmPrefix is the prefix of the alarms on the UI's load balancer:
// AddElbAlarms(stack, UiElbAlarmPrefix, ...) in jetstore_one.go, and their names
// in stackAlarmNames.
const UiElbAlarmPrefix = "UiElb"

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
// apiserver its parent's bucket on a spoke, and sets HubUiEnvironment and
// ApiserverTaskRole for the apiserver either way; or does nothing when no JETS_HUB_*
// setting is set. It shares EcsTaskRole's policy, so it is called after the role has
// one, and before BuildUiService, which gives the apiserver its role.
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
	jsComp.ApiserverTaskRole = jsComp.newApiserverTaskRole(stack, props)
	if plan.hub != nil {
		jsComp.buildHubSide(stack, props, alarmAction, plan.hub)
	}
	if plan.spoke != nil {
		jsComp.buildSpokeSide(stack, plan.spoke)
		jsComp.HubUiEnvironment[transport.EnvHubAlarmNames] = jsii.String(
			strings.Join(jsComp.stackAlarmNames(props, plan.hub != nil), ","))
	}
}

// newApiserverTaskRole is the apiserver's own task role, on a stack that is a hub or a
// spoke: everything the shared EcsTaskRole holds, so the apiserver loses nothing by
// leaving it, and the hub's grants (apiserverHubPolicy), which no other task gets.
//
// Nothing is listed twice. EcsTaskRole's grants are its default policy (AddToPolicy,
// and every Grant* call on a role of this stack), and that one policy is attached to
// this role as well, so a grant made to EcsTaskRole before or after this call reaches
// the apiserver. Its managed policies are this role's too: the role's list is
// EcsTaskRole's, read when the template is written; and the ones CDK splits off a
// default policy that outgrows IAM's inline size, at synthesis, are attached to this
// role as they are made (shareSplitPolicies). The hub's grants
// are a managed policy of their own, so they do not add to the inline size the two
// roles share. TestTheApiserverRoleHoldsWhatTheSharedRoleHolds holds the two roles to
// the same policies, an overflowing one included.
//
// The role has a name fixed by the stack (apiserverRoleName), unlike EcsTaskRole, whose
// name CloudFormation makes up: a resource policy outside the stack that names
// EcsTaskRole's ARN (an imported bucket's, a KMS key's, a secret's, a bucket in another
// account) does not cover this role, and with a fixed name an operator can add its ARN
// to such a policy before the deployment that makes the role. The ARN is the stack's
// ApiserverTaskRoleArn output, and the synth logs it.
func (jsComp *JetStoreStackComponents) newApiserverTaskRole(stack awscdk.Stack, props *JetstoreOneStackProps) awsiam.Role {
	shared, ok := jsComp.EcsTaskRole.Node().TryFindChild(jsii.String("DefaultPolicy")).(awsiam.Policy)
	if !ok || shared == nil {
		log.Fatal("the hub: EcsTaskRole has no policy to share with the apiserver's task role; BuildHub runs after the role's first grant")
	}
	name, err := apiserverRoleName(props, stack.Region())
	if err != nil {
		log.Fatal("the hub: ", err)
	}
	role := awsiam.NewRole(stack, jsii.String("apiserverTaskRole"), &awsiam.RoleProps{
		RoleName:    jsii.String(name),
		AssumedBy:   awsiam.NewServicePrincipal(jsii.String("ecs-tasks.amazonaws.com"), &awsiam.ServicePrincipalOpts{}),
		Description: jsii.String("The apiserver's task role on a hub or a spoke: EcsTaskRole's policies and the hub's grants"),
	})
	arn := fmt.Sprintf("arn:aws:iam::%s:role/%s", *stack.Account(), name)
	log.Printf("The hub: the apiserver runs as its own task role, %s: add it to any policy outside the stack that names EcsTaskRole and that the apiserver needs", arn)
	awscdk.NewCfnOutput(stack, jsii.String("ApiserverTaskRoleArn"), &awscdk.CfnOutputProps{
		Value:       role.RoleArn(),
		Description: jsii.String("The apiserver's task role on a hub or a spoke, for policies outside the stack that name EcsTaskRole"),
	})
	shared.AttachToRole(role)
	sharedCfn := jsComp.EcsTaskRole.Node().DefaultChild().(awsiam.CfnRole)
	role.Node().DefaultChild().(awsiam.CfnRole).SetManagedPolicyArns(sharedCfn.ManagedPolicyArns())
	awscdk.Aspects_Of(stack).Add(&shareSplitPolicies{shared: jsComp.EcsTaskRole, role: role}, nil)
	jsComp.apiserverHubPolicy = awsiam.NewManagedPolicy(stack, jsii.String("apiserverHubPolicy"), &awsiam.ManagedPolicyProps{
		Description: jsii.String("The hub's grants, the apiserver's alone"),
		Roles:       &[]awsiam.IRole{role},
	})
	return role
}

// apiserverRoleNamePrefix begins the apiserver's task role's name on a hub or a spoke.
const apiserverRoleNamePrefix = "JetsApiserverRole"

// maxRoleNameLen is IAM's bound on a role's name.
const maxRoleNameLen = 64

// roleNamePattern is the characters IAM takes in a role's name.
var roleNamePattern = regexp.MustCompile(`^[A-Za-z0-9+=,.@_-]+$`)

// checkRoleName refuses a name IAM refuses for a role: empty, longer than
// maxRoleNameLen, or holding a character outside roleNamePattern. A name the stack
// gives a role passes here first, so a bad one stops the synth rather than the
// deployment: apiserverRoleName's, and JETS_API_GATEWAY_EXEC_ROLE_NAME's
// (apiGatewayExecRoleName, build_api_lambdas.go).
func checkRoleName(name string) error {
	if len(name) == 0 || len(name) > maxRoleNameLen || !roleNamePattern.MatchString(name) {
		return fmt.Errorf("IAM refuses %q as a role's name (1 to %d letters, digits and + = , . @ _ -)", name, maxRoleNameLen)
	}
	return nil
}

// apiserverRoleName is the name of the apiserver's task role on a hub or a spoke:
// JetsApiserverRole, the stack's suffix (props.MkId), a hyphen and the stack's region,
// as in JetsApiserverRoleUat-us-east-1. A role's name is the account's, in every
// region, where the stack's other names (its alarms, its state machines, its
// database) are the region's: the region keeps two stacks of one account, in two
// regions and without a suffix, from both naming one role, and the suffix two stacks
// of one region. The prefix, the hyphen and the longest region today (14
// characters) leave JETS_STACK_SUFFIX 32 of IAM's 64; a longer one, or a character
// IAM refuses, stops the synth, rather than the deployment.
func apiserverRoleName(props *JetstoreOneStackProps, region *string) (string, error) {
	if region == nil || *awscdk.Token_IsUnresolved(region) || *region == "" {
		return "", fmt.Errorf("the stack has no region (AWS_REGION), which the apiserver's task role's name ends with")
	}
	name := *props.MkId(apiserverRoleNamePrefix) + "-" + *region
	if checkRoleName(name) != nil {
		return "", fmt.Errorf("the apiserver's task role would be named %q, which IAM refuses (at most %d letters, digits and + = , . @ _ -): "+
			"shorten JETS_STACK_SUFFIX (%q) or drop the characters IAM does not take", name, maxRoleNameLen, props.StackSuffix)
	}
	return name, nil
}

// shareSplitPolicies attaches to role each managed policy CDK makes under the shared
// role when it splits the shared role's default policy at synthesis (Role's
// OverflowPolicy1, 2, ...), which is attached to the shared role alone otherwise. An
// aspect visits a construct's children after the aspects of the construct itself, the
// one that splits the policy included, so it sees each split-off policy. Attaching
// twice is attaching once.
type shareSplitPolicies struct {
	shared, role awsiam.Role
}

func (a *shareSplitPolicies) Visit(node constructs.IConstruct) {
	mp, ok := node.(awsiam.ManagedPolicy)
	if !ok || mp == nil || node.Node().Scope() == nil || *node.Node().Scope().Node().Path() != *a.shared.Node().Path() {
		return
	}
	mp.AttachToRole(a.role)
}

// grantApiserver gives the apiserver alone the statement: the hub's grants.
func (jsComp *JetStoreStackComponents) grantApiserver(statement awsiam.PolicyStatement) {
	jsComp.apiserverHubPolicy.AddStatements(statement)
}

// ApiserverRole is the apiserver's task role: ApiserverTaskRole on a hub or a spoke,
// and the shared EcsTaskRole otherwise, as before the hub.
func (jsComp *JetStoreStackComponents) ApiserverRole() awsiam.Role {
	if jsComp.ApiserverTaskRole != nil {
		return jsComp.ApiserverTaskRole
	}
	return jsComp.EcsTaskRole
}

// stackAlarmNames are the names of every CloudWatch alarm the stack may create, with
// the stack's suffix (props.MkId): AddJetStoreAlarms, AddElbAlarms on the UI's load
// balancer, AddRdsAlarms, AddLambdaErrorAlarms for every Lambda it may watch, built or
// not, AddStateMachineAlarms for every state machine it may watch, built or not, and
// the hub's own when the stack is a hub. The publisher reads the states of these
// alarms and no others (jets/hub/publish), because an account may hold the alarms
// of several stacks and only their names tell them apart: with JETS_STACK_SUFFIX unset
// a name has no suffix, so no rule on the name alone would do. A name listed for an
// alarm the deployment did not build reads nothing.
//
// TestStackAlarmNamesNameEveryAlarm holds the list to the alarms a synthesised stack
// has, so an alarm added to the stack without its name here fails.
func (jsComp *JetStoreStackComponents) stackAlarmNames(props *JetstoreOneStackProps, hub bool) []string {
	loader, server := props.FailedRunMetricNames()
	names := []string{*loader, *server}
	// AddElbAlarms(stack, UiElbAlarmPrefix, ...) in jetstore_one.go.
	elb := []string{"TargetResponseTimeAlarm", "ServerErrorsAlarm", "UnHealthyHostCountAlarm"}
	for _, n := range elb {
		names = append(names, *props.MkId(UiElbAlarmPrefix + n))
	}
	rds := []string{"DiskQueueDepthAlarm", "CPUUtilizationAlarm", "ServerlessDatabaseCapacityAlarm", "FreeableMemoryAlarm"}
	for _, n := range rds {
		names = append(names, *props.MkId(n))
	}
	for _, la := range jsComp.lambdaErrorAlarms() {
		names = append(names, *props.MkId(la.Field + "Errors"))
	}
	names = append(names, jsComp.stateMachineAlarmNames(props)...)
	if hub {
		for _, a := range hubAlarms {
			names = append(names, *props.MkId("hub" + a.metric))
		}
	}
	return names
}

// principalAccount is IAM's policy variable for the account of the request's
// principal, which S3 fills in when it evaluates the hub's bucket policy.
const principalAccount = "${aws:PrincipalAccount}"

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

	// Every spoke's account may write its own account's telemetry/, acks/ and results/,
	// and read and list its own account's requests/: three statements for every spoke,
	// since one statement gives its actions on all its resources. Each names the spokes'
	// accounts as its principals and the caller's own account in its resource, with the
	// policy variable ${aws:PrincipalAccount}, which S3 fills in with the account of the
	// request's principal: the account cannot be forged, and one account holds one spoke
	// (transport.ParseSpokesJSON), so each spoke reaches its own prefix and no other's,
	// and the policy grows by one principal per statement and spoke, not by statements.
	// A key under the account that names another stack_id is the ingestion's to refuse
	// (sweepStrays, jets/hub/ingest). Nothing grants a delete, and a write must be
	// conditional (the statement after these), so a spoke can neither remove nor
	// overwrite an object, its own included.
	bucketArn := jsComp.HubBucket.BucketArn()
	accounts := make([]awsiam.IPrincipal, 0, len(hub.Spokes))
	for _, spoke := range hub.Spokes {
		accounts = append(accounts, awsiam.NewAccountPrincipal(jsii.String(spoke.Account)))
	}
	own := func(f transport.Folder) string {
		return transport.SpokesPrefix + principalAccount + "/*/" + string(f) + "/*"
	}
	jsComp.HubBucket.AddToResourcePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Sid:        jsii.String("SpokesWrite"),
		Principals: &accounts,
		Actions:    jsii.Strings("s3:PutObject"),
		Resources: &[]*string{
			jsComp.HubBucket.ArnForObjects(jsii.String(own(transport.Telemetry))),
			jsComp.HubBucket.ArnForObjects(jsii.String(own(transport.Acks))),
			jsComp.HubBucket.ArnForObjects(jsii.String(own(transport.Results))),
		},
	}))
	jsComp.HubBucket.AddToResourcePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Sid:        jsii.String("SpokesReadRequests"),
		Principals: &accounts,
		Actions:    jsii.Strings("s3:GetObject"),
		Resources:  &[]*string{jsComp.HubBucket.ArnForObjects(jsii.String(own(transport.Requests)))},
	}))
	jsComp.HubBucket.AddToResourcePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Sid:        jsii.String("SpokesListRequests"),
		Principals: &accounts,
		Actions:    jsii.Strings("s3:ListBucket"),
		Resources:  &[]*string{bucketArn},
		Conditions: &map[string]any{
			"StringLike": map[string]any{"s3:prefix": own(transport.Requests)},
		},
	}))
	// A write without If-None-Match is refused (S3's s3:if-none-match condition key),
	// so the refusal to overwrite does not rest on the spoke's code. It is refused to
	// every principal, so the statement does not list the spokes again: the hub's own
	// apiserver writes with If-None-Match too (s3store.Store.Put), and nothing under
	// spokes/ is ever overwritten.
	jsComp.HubBucket.AddToResourcePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Sid:        jsii.String("SpokesWriteOnlyNewObjects"),
		Effect:     awsiam.Effect_DENY,
		Principals: &[]awsiam.IPrincipal{awsiam.NewAnyPrincipal()},
		Actions:    jsii.Strings("s3:PutObject"),
		Resources:  &[]*string{jsComp.HubBucket.ArnForObjects(jsii.String(transport.SpokesPrefix + "*"))},
		Conditions: &map[string]any{
			"Null": map[string]any{"s3:if-none-match": "true"},
		},
	}))

	// The hub's apiserver reads every spoke's objects and writes the requests: the
	// three actions the transport calls (s3store.Store), and no delete, on the
	// apiserver's own role.
	jsComp.grantApiserver(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("s3:GetObject", "s3:PutObject"),
		Resources: &[]*string{jsComp.HubBucket.ArnForObjects(jsii.String("*"))},
	}))
	jsComp.grantApiserver(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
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
				Namespace:  jsii.String(transport.HubMetricNamespace),
				MetricName: jsii.String(transport.HubMetricName(a.metric, props.StackSuffix)),
				Period:     awscdk.Duration_Minutes(jsii.Number(transport.HubAlarmPeriodMin)),
				Statistic:  jsii.String("Maximum"),
			}),
		})
		if alarmAction != nil {
			alarm.AddAlarmAction(alarmAction)
		}
	}

	jsComp.passSet(transport.HubSettingNames())
	jsComp.HubUiEnvironment[transport.EnvHubSelfBucket] = jsComp.HubBucket.BucketName()
	// The ingestion writes its metrics with the stack's suffix, as the alarms above
	// watch them; unset when the stack has none.
	if props.StackSuffix != "" {
		jsComp.HubUiEnvironment[transport.EnvHubMetricSuffix] = jsii.String(props.StackSuffix)
	}

	// The spokes' deployments name this bucket in JETS_HUB_BUCKET.
	awscdk.NewCfnOutput(stack, jsii.String("HubBucketName"), &awscdk.CfnOutputProps{
		Value:       jsComp.HubBucket.BucketName(),
		Description: jsii.String("The hub's bucket, which each spoke names in JETS_HUB_BUCKET"),
	})
}

func (jsComp *JetStoreStackComponents) buildSpokeSide(stack awscdk.Stack, spoke *transport.SpokeSettings) {
	// The parent's bucket is in another stack, and usually another account, so it is
	// named rather than referenced. The grant is on the apiserver's own role, as the
	// hub side's is, and on this spoke's own prefix only: this stack's account, which
	// the parent's bucket policy grants the same, and S3 needs both.
	addr := transport.Address{Account: *stack.Account(), StackID: spoke.StackID}
	bucketArn := "arn:aws:s3:::" + spoke.Bucket
	prefix := func(f transport.Folder) string {
		// The account may be a token here, which transport's validation would refuse:
		// the layout is SpokesPrefix, the account, the stack_id and the folder.
		return transport.SpokesPrefix + addr.Account + "/" + addr.StackID + "/" + string(f) + "/"
	}
	objects := func(f transport.Folder) *string {
		return jsii.String(bucketArn + "/" + prefix(f) + "*")
	}
	jsComp.grantApiserver(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("s3:PutObject"),
		Resources: &[]*string{objects(transport.Telemetry), objects(transport.Acks), objects(transport.Results)},
	}))
	jsComp.grantApiserver(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("s3:GetObject"),
		Resources: &[]*string{objects(transport.Requests)},
	}))
	jsComp.grantApiserver(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("s3:ListBucket"),
		Resources: jsii.Strings(bucketArn),
		Conditions: &map[string]any{
			"StringLike": map[string]any{"s3:prefix": prefix(transport.Requests) + "*"},
		},
	}))
	// The publisher reports the states of this stack's alarms, so it reads them: this
	// account and region's alarms, and nothing else of CloudWatch.
	jsComp.grantApiserver(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("cloudwatch:DescribeAlarms"),
		Resources: jsii.Strings(fmt.Sprintf("arn:aws:cloudwatch:%s:%s:alarm:*", *stack.Region(), *stack.Account())),
	}))
	jsComp.passSet(transport.SpokeSettingNames())
	// The first segment of the spoke's keys, which the apiserver does not ask STS for.
	jsComp.HubUiEnvironment[transport.EnvHubSelfAccount] = stack.Account()
}
