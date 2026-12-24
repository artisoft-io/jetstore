package stack

import (
	"fmt"
	"log"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsapigateway"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsautoscaling"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsec2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsecs"
	awselb "github.com/aws/aws-cdk-go/awscdk/v2/awselasticloadbalancingv2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	"github.com/aws/aws-cdk-go/awscdk/v2/awskms"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslambda"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsrds"
	"github.com/aws/aws-cdk-go/awscdk/v2/awss3"
	awssm "github.com/aws/aws-cdk-go/awscdk/v2/awssecretsmanager"
	sfn "github.com/aws/aws-cdk-go/awscdk/v2/awsstepfunctions"
	"github.com/aws/aws-cdk-go/awscdk/v2/awswafv2"
	awslambdago "github.com/aws/aws-cdk-go/awscdklambdagoalpha/v2"
	jsii "github.com/aws/jsii-runtime-go"
)

type JetstoreOneStackProps struct {
	awscdk.StackProps
	StackId       string
	StackSuffix   string
	DbMinCapacity *float64
	DbMaxCapacity *float64
	// DbEngineVersion is the Aurora PostgreSQL engine version the cluster declares,
	// from ResolveDbVersion: JETS_DB_VERSION, or the deployed cluster's when higher.
	DbEngineVersion DbVersion
	// DbMaintenanceWindow is JETS_DB_MAINTENANCE_WINDOW; empty leaves the window to RDS.
	DbMaintenanceWindow          string
	CpuUtilizationAlarmThreshold *float64
	SnsAlarmTopicArn             *string
	MaxConcurrency               float64
}

// PipelineHoldParameterName is the Systems Manager parameter that holds the
// stack's pipeline starts while it exists (jets/pipelinehold), one per stack:
// /jetstore/pipelineHold with JETS_STACK_SUFFIX appended. The stack does not
// create it: the apiserver and scripts/upgrade_db_platform.sh create and
// delete it. The components that start pipelines read it, named by
// JETS_PIPELINE_HOLD_PARAMETER. **The script builds the same name**, so a
// change here is a change there too.
func (props *JetstoreOneStackProps) PipelineHoldParameterName() string {
	return "/jetstore/" + *props.MkId("pipelineHold")
}

// PipelineHoldParameterArn is that parameter's ARN, for the IAM grants.
func (props *JetstoreOneStackProps) PipelineHoldParameterArn() string {
	return fmt.Sprintf("arn:aws:ssm:%s:%s:parameter%s",
		os.Getenv("AWS_REGION"), os.Getenv("AWS_ACCOUNT"), props.PipelineHoldParameterName())
}

func (props *JetstoreOneStackProps) MkId(name string) *string {
	if props.StackSuffix == "" {
		return &name
	}
	id := fmt.Sprintf("%s%s", name, props.StackSuffix)
	return &id
}

// Proxy policy document struct
type ApiGatewayProxyPolicyDocument struct {
	Version   string                           `json:"Version"`
	Statement []ApiGatewayProxyPolicyStatement `json:"Statement"`
}

type ApiGatewayProxyPolicyStatement struct {
	Effect    string `json:"Effect"`
	Principal string `json:"Principal"`
	Action    string `json:"Action"`
	Resource  string `json:"Resource"`
}

// Struct to hold the stack components
type JetStoreStackComponents struct {
	CpipesSmArn       string
	CpipesNativeSmArn string
	ReportsSmArn      string

	ApiSecret           awssm.Secret
	AdminPwdSecret      awssm.Secret
	EncryptionKeySecret awssm.Secret

	SourceBucket    awss3.IBucket
	ExternalBuckets []awss3.IBucket
	ExternalKmsKeys []awskms.IKey
	// S3KmsKey is the key of JETS_S3_KMS_KEY_ARN, the one awsi encrypts the objects it
	// writes with, and the first of ExternalKmsKeys; nil when JETS_S3_KMS_KEY_ARN is unset.
	S3KmsKey awskms.IKey

	Vpc                     awsec2.IVpc
	PublicSubnetSelection   *awsec2.SubnetSelection
	PrivateSubnetSelection  *awsec2.SubnetSelection
	IsolatedSubnetSelection *awsec2.SubnetSelection

	VpcEndpointsSg   awsec2.ISecurityGroup
	RdsAccessSg      awsec2.ISecurityGroup
	InternetAccessSg awsec2.ISecurityGroup

	RdsSecret            awsrds.DatabaseSecret
	RdsCluster           awsrds.DatabaseCluster
	EcsCluster           awsecs.Cluster
	EcsTaskExecutionRole awsiam.Role
	EcsTaskRole          awsiam.Role
	JetStoreImage        awsecs.EcrImage
	CpipesImage          awsecs.EcrImage
	InferImage           awsecs.EcrImage

	RunreportTaskDefinition awsecs.FargateTaskDefinition
	RunreportsContainerDef  awsecs.ContainerDefinition

	CpipesTaskDefinition awsecs.FargateTaskDefinition
	CpipesContainerDef   awsecs.ContainerDefinition

	// AgenticDetectTaskDefinition is nil unless JETS_AGENTIC_DETECT_HOUR_UTC is set (build_agentic_detect.go)
	AgenticDetectTaskDefinition awsecs.FargateTaskDefinition
	// AgenticDetectUiEnvironment is what the apiserver needs to start that task; nil without it
	AgenticDetectUiEnvironment map[string]*string

	// HubBucket is nil unless JETS_HUB_ENABLED=true (build_hub.go)
	HubBucket awss3.Bucket
	// HubUiEnvironment is the hub and spoke settings the apiserver reads; nil when no
	// JETS_HUB_* setting is set (build_hub.go)
	HubUiEnvironment map[string]*string
	// ApiserverTaskRole is the apiserver's own task role on a hub or a spoke, holding
	// EcsTaskRole's policy and the hub's grants; nil when no JETS_HUB_* setting is set,
	// and the apiserver runs as EcsTaskRole (build_hub.go, ApiserverRole)
	ApiserverTaskRole awsiam.Role
	// apiserverHubPolicy holds the hub's grants, attached to ApiserverTaskRole alone
	apiserverHubPolicy awsiam.ManagedPolicy

	UiTaskDefinition awsecs.FargateTaskDefinition
	UiTaskContainer  awsecs.ContainerDefinition
	EcsUiService     awsecs.FargateService

	UiLoadBalancer    awselb.ApplicationLoadBalancer
	WebAcl            awswafv2.CfnWebACL
	WebACLAssociation awswafv2.CfnWebACLAssociation

	ApiGatewayVpcEndpoint awsec2.IInterfaceVpcEndpoint
	JetsApi               awsapigateway.RestApi
	JetsApiExecutionRole  awsiam.Role

	DeployCpipesNative bool
	// SkipReportsSM leaves out ReportsSM and RunreportTaskDefinition, and RunReportsLambda
	// when CpipesRunReportsLambda takes its place in cpipesSM (JETS_SKIP_REPORTS_SM)
	SkipReportsSM bool

	// DeployCpipesPython gates the Python compute pipes node: the container-image Lambda
	// built by dockerfiles/Dockerfile.cpipes_python_lambda, and the third arm of
	// ecsOrLambdaChoice that routes a reducing iteration to it.
	//
	// **Unset means the stack that is deployed today, and that is the whole of what
	// this change must keep.** Nothing outside the two `if jsComp.DeployCpipesPython`
	// blocks (build_cpipes_lambdas.go, build_cpipes_sm.go) moves, so a deployment that has
	// never heard of DEPLOY_CPIPES_PYTHON synthesises the template it synthesises now --
	// measured as a byte comparison of the synthesised output rather than claimed; see
	// build_cpipes_python_test.go for what the unit test does and does not establish.
	//
	// It is a separate gate from DeployCpipesNative rather than a value of one selector,
	// because the two are not alternatives: a deployment may want the native node Lambda for
	// its jetrules steps and the Python node for its own operators, and both state machines
	// get the Python arm when this is on (buildCpipesSMInternal is shared, which is the
	// reason for the ECS half being in both).
	DeployCpipesPython bool

	// Lambdas Execution Role
	// applicable to: RunReportsLambda, CpipesRunReportsLambda, CpipesNodeLambda,
	// CpipesNativeNodeLambda, CpipesStartShardingLambda, CpipesStartReducingLambda, SqsRegisterKeyLambda,
	// ApiGatewayLambda.
	// Not applicable to SecretRotationLambda, PurgeDataLambda and RegisterKeyV2Lambda: they set no Role
	// and get a CDK-generated one each, with permissions granted individually.
	// Not applicable to StatusUpdateLambda either, since 2026-12-20: it runs as
	// StatusUpdateLambdaRole (status_update_role.go).
	LambdaExecutionRole awsiam.Role
	// StatusUpdateLambdaRole is StatusUpdateLambda's role, its own (newStatusUpdateLambdaRole).
	StatusUpdateLambdaRole awsiam.Role

	StatusUpdateLambda     awslambdago.GoFunction
	SecretRotationLambda   awslambdago.GoFunction
	RunReportsLambda       awslambdago.GoFunction
	CpipesRunReportsLambda awslambdago.GoFunction
	PurgeDataLambda        awslambdago.GoFunction
	CpipesNodeLambda       awslambdago.GoFunction
	CpipesNativeNodeLambda awslambdago.GoFunction
	// CpipesPythonNodeLambda is nil unless DeployCpipesPython. Typed as the construct it is
	// -- a DockerImageFunction -- rather than as awslambdago.GoFunction, which is what
	// CpipesNativeNodeLambda above is declared as while being assigned a DockerImageFunction
	// too. That compiles because the jsii binding's GoFunction interface adds nothing over
	// Function, so the declaration says something about the field that is not true of its
	// value; a new field has no reason to copy it.
	CpipesPythonNodeLambda    awslambda.DockerImageFunction
	CpipesStartShardingLambda awslambdago.GoFunction
	CpipesStartReducingLambda awslambdago.GoFunction
	RegisterKeyV2Lambda       awslambdago.GoFunction
	SqsRegisterKeyLambda      awslambdago.GoFunction
	ApiGatewayLambda          awslambdago.GoFunction
	ApiGatewayTestLambda      awslambdago.GoFunction

	ReportsSM      sfn.StateMachine
	CpipesSM       sfn.StateMachine
	CpipesNativeSM sfn.StateMachine
	BastionHost    awsec2.BastionHostLinux

	// Infer components
	EcsInferService       awsecs.FargateService
	InferTaskDefinition   awsecs.Ec2TaskDefinition
	InferTaskContainer    awsecs.ContainerDefinition
	PersistentVolume      awsec2.Volume
	InferAutoScalingGroup awsautoscaling.AutoScalingGroup
	// InferLifecycleHookLambda attaches the persistent volume to a new infer instance. Nil
	// unless the infer server is built. Kept here, rather than as a local of BuildInferEc2, so
	// that AddLambdaErrorAlarms can watch it.
	InferLifecycleHookLambda awslambda.Function
}

func (jsComp *JetStoreStackComponents) DoBuildInferServer() bool {
	// Check if BUILD_INFER_SERVICE environment variable is set to "true"
	checkValue := strings.ToUpper(os.Getenv("BUILD_INFER_SERVICE"))
	if checkValue != "TRUE" && checkValue != "1" {
		// Skip building the state machine if the environment variable is not set to "true"
		return false
	}
	return true
}

// DeployCpipesPythonFromEnv reads DEPLOY_CPIPES_PYTHON, the gate on the Python compute
// pipes node and on the third arm of ecsOrLambdaChoice that reaches it.
//
// **A function rather than an expression at the call site, so that the unset case is
// testable.** DeployCpipesNative is computed inline in jetstore_one.go (package main), which
// is why no test holds it; the claim that matters here -- unset synthesises the stack
// deployed today -- is exactly a claim about this function's zero case, so it lives where a
// test in this package can reach it.
//
// The accepted values are DEPLOY_CPIPES_NATIVE's, character for character: upper-cased and
// compared against "TRUE" and "1". Nothing is trimmed, which matches that predicate too --
// and "true" works because of the upper-casing while " 1" does not, which is a property of
// the shape being copied rather than one chosen here. Two gates a deployment sets together
// should not disagree about what "on" looks like.
func DeployCpipesPythonFromEnv() bool {
	v := strings.ToUpper(os.Getenv("DEPLOY_CPIPES_PYTHON"))
	return v == "TRUE" || v == "1"
}

// SkipReportsSMFromEnv reads JETS_SKIP_REPORTS_SM, the opt-out for the reports state machine
// (see SkipReportsSM). It accepts what DeployCpipesPythonFromEnv accepts, "TRUE" or "1" after
// upper-casing, and is a function for the same reason: unset must keep the stack as it is, and
// a test in this package can hold that.
func SkipReportsSMFromEnv() bool {
	v := strings.ToUpper(os.Getenv("JETS_SKIP_REPORTS_SM"))
	return v == "TRUE" || v == "1"
}

func MkCatchProps() *sfn.CatchProps {
	return &sfn.CatchProps{
		Errors:     jsii.Strings("States.ALL"),
		ResultPath: jsii.String("$.errorUpdate.failureDetails"),
	}
}

func GetS3StagePrefix() string {
	stage := os.Getenv("JETS_s3_STAGE_PREFIX")
	if stage != "" {
		return stage
	}
	return strings.Replace(os.Getenv("JETS_s3_INPUT_PREFIX"), "/input", "/stage", 1)
}

// GetS3RunManifestPrefix is where a completed run's manifest is written
// (compute_pipes.WriteRunManifest): JETS_s3_RUN_MANIFEST_PREFIX without a trailing "/", or
// the input prefix with /input replaced by /run_manifests, as GetS3StagePrefix derives the
// stage prefix. It is a sibling of the stage and not a folder of it, so a lifecycle rule
// expiring the stage's working data does not expire the manifest, a published document.
// The runtime resolves an unset variable the same way (awsi.RunManifestPrefix), so a
// component the stack does not give it writes to the same place.
func GetS3RunManifestPrefix() string {
	if p := strings.TrimSuffix(os.Getenv("JETS_s3_RUN_MANIFEST_PREFIX"), "/"); p != "" {
		return p
	}
	return strings.Replace(os.Getenv("JETS_s3_INPUT_PREFIX"), "/input", "/run_manifests", 1)
}

// CheckRunManifestPrefix refuses a run manifest prefix that overlaps, as a string, one of
// the prefixes named: is one of them, starts with one, or is the start of one. S3 lifecycle
// filters and event notification filters are string prefixes, so a manifest prefix
// starting with the stage prefix would take the stage's expiration with it, and one
// starting with the input prefix would notify the register-key Lambda of every manifest.
// An input prefix with no /input in it derives every prefix to itself, which this refuses
// too. The cdk app calls it with the input, stage and schema triggers prefixes.
func CheckRunManifestPrefix(manifest string, named map[string]string) error {
	if manifest == "" {
		return fmt.Errorf("the run manifest prefix (JETS_s3_RUN_MANIFEST_PREFIX) is empty")
	}
	var msgs []string
	for name, p := range named {
		if p != "" && (strings.HasPrefix(manifest, p) || strings.HasPrefix(p, manifest)) {
			msgs = append(msgs, fmt.Sprintf("%s %q", name, p))
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	sort.Strings(msgs)
	return fmt.Errorf("the run manifest prefix (JETS_s3_RUN_MANIFEST_PREFIX) %q overlaps %s: set it, "+
		"or the input prefix, so that it is apart from each", manifest, strings.Join(msgs, " and "))
}

func GetS3SchemaTriggersPrefix() string {
	prefix := os.Getenv("JETS_s3_SCHEMA_TRIGGERS")
	if prefix != "" {
		return prefix
	}
	return strings.Replace(os.Getenv("JETS_s3_INPUT_PREFIX"), "/input", "/schema_triggers", 1)
}

// lambdaEntryOrDefault resolves a Lambda source path from the synth environment, falling
// back to the entry baked into the stack when the variable is unset or empty.
//
// It is the *defaulting* form, and the three JETS_*_LAMBDA_ENTRY variables that predate it
// are not: JETS_API_GATEWAY_LAMBDA_ENTRY (BuildApiLambdas, build_api_lambdas.go),
// JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY (BuildRegisterKeyLambdas,
// build_registerkey_lambdas.go) and JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY (BuildLambdas,
// build_lambdas.go) each gate a Lambda that is not built at all when the variable is
// absent. Those three name a component that only a site has; a caller of this helper
// names an alternative source for a component every deployment already runs, so absent
// has to mean "the stock entry" rather than "nothing".
//
// There are two such callers, and they are the whole set: JETS_CPIPES_NODE_LAMBDA_ENTRY
// (build_cpipes_lambdas.go, cpipesNodeLambdaDefaultEntry) and, as of 2026-09-16,
// JETS_REGISTER_KEY_LAMBDA_ENTRY (build_registerkey_lambdas.go,
// registerKeyLambdaDefaultEntry). The second arrived on main as an inline default, because a
// second definition of this name on that branch would not have compiled after the release
// merge, and was collapsed onto this helper when the two branches met.
//
// Empty is treated as unset, matching the len(...) == 0 test all three gating variables use,
// so that `export JETS_CPIPES_NODE_LAMBDA_ENTRY=` in a deploy script means the same thing as
// never having written the line. Nothing here trims: a path with a stray space is a path, and
// silently repairing one would hide the typo until bundling failed.
func lambdaEntryOrDefault(name, defaultEntry string) string {
	if entry := os.Getenv(name); entry != "" {
		return entry
	}
	return defaultEntry
}

func (jsComp *JetStoreStackComponents) JetsTempData() string {
	var jetsTempData string
	jetsTempData = os.Getenv("JETS_TEMP_DATA")
	if jetsTempData == "" {
		jetsTempData = "/jetsdata"
	}
	return jetsTempData
}

// InferImageTag is the ECR tag of the infer image — cbooter plus one model server, built
// from dockerfiles/Dockerfile.infer_service (Ollama) or Dockerfile.infer_service_vllm.
// **Which of the two this tag names has to agree with INFER_BACKEND**; nothing checks it
// here, and a disagreement is a container that starts and cannot exec its server.
//
// Required, not defaulted. The infer image shares no content with the JetStore image,
// so there is no value of JETS_IMAGE_TAG that would produce a working infer task:
// falling back to it deploys an image with no ollama binary, and the failure only
// surfaces in the container log as
//
//	exec: "ollama": executable file not found in $PATH
//
// long after synth and deploy have both reported success. Note that the tags are never
// interchangeable anyway -- JETS_IMAGE_TAG is derived from the workspaces repo while the
// infer image is built from this repo, so the sha and timestamp differ.
func (jsComp *JetStoreStackComponents) InferImageTag() string {
	inferImageTag := os.Getenv("INFER_IMAGE_TAG")
	if inferImageTag == "" {
		log.Fatal("INFER_IMAGE_TAG must be provided when BUILD_INFER_SERVICE is true")
	}
	return inferImageTag
}

// InferEcrRepoArn is the ECR repo holding the infer image. Required rather than
// defaulted, for the same reason as InferImageTag above.
func (jsComp *JetStoreStackComponents) InferEcrRepoArn() string {
	arn := os.Getenv("INFER_ECR_REPO_ARN")
	if arn == "" {
		log.Fatal("INFER_ECR_REPO_ARN must be provided when BUILD_INFER_SERVICE is true")
	}
	return arn
}

// The inference backends the infer service can run, and the values INFER_BACKEND takes.
// They match the JETS_INFER_BACKEND values cbooter dispatches on
// (jets/cmds/cbooter/main.go); the two are separate constants because the stack and the
// container are separate Go modules, and a mismatch is a container that starts and cannot
// exec its server.
const (
	InferBackendOllama = "ollama"
	InferBackendVllm   = "vllm"
)

// InferBackend selects which model server the infer service runs, and therefore which of
// the two infer images INFER_IMAGE_TAG is expected to name:
// dockerfiles/Dockerfile.infer_service (Ollama) or Dockerfile.infer_service_vllm.
//
// Ollama is the default, so a stack that has never heard of this variable synthesises the
// container definition it synthesised before — byte for byte, since the vLLM branch adds
// its keys only when selected. Whether vLLM is ever promoted to the default is a separate
// decision and is deliberately not taken here.
//
// It decides two things and only two: which block of environment the container definition
// carries, and which path the load balancer health-checks. Everything else about the arm
// is the image — the service, the capacity provider, the ASG, the target group, the port
// and JETS_INFER_URL are the same in both.
//
// An unknown value is fatal at synth rather than defaulted, because defaulting would
// deploy Ollama under a vLLM tag and report its numbers as vLLM's.
func (jsComp *JetStoreStackComponents) InferBackend() string {
	backend := strings.ToLower(os.Getenv("INFER_BACKEND"))
	switch backend {
	case "":
		return InferBackendOllama
	case InferBackendOllama, InferBackendVllm:
		return backend
	default:
		log.Fatalf("INFER_BACKEND must be %q or %q, got %q", InferBackendOllama, InferBackendVllm, backend)
		return ""
	}
}

// InferModel is the model the vLLM backend serves, from JETS_INFER_MODEL.
//
// Required for that backend and meaningless for Ollama, which is the asymmetry the whole
// of this pair turns on: vLLM binds one model at startup, Ollama chooses one per request
// and pulls it on demand. So changing model under vLLM is a task-definition revision, and
// there is nothing for the infer admin screen's pull_model action to call.
//
// Required rather than defaulted, for the reason InferImageTag is: a default would name a
// model this deployment may not want and the mistake would surface only in the container
// log, several GB of download later.
func (jsComp *JetStoreStackComponents) InferModel() string {
	model := os.Getenv("JETS_INFER_MODEL")
	if model == "" {
		log.Fatalf("JETS_INFER_MODEL must be provided when INFER_BACKEND is %q: vLLM serves the single model it is started with", InferBackendVllm)
	}
	return model
}

// InferEnvOrDefault reads an Ollama tuning variable from the synth environment,
// falling back to the value baked into the stack.
func (jsComp *JetStoreStackComponents) InferEnvOrDefault(name, defaultValue string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return defaultValue
}

// uiHealthCheckGracePeriodVariable gives the UI service time to start before ECS acts on the
// load balancer's health checks: the apiserver opens its port only after the database
// migrations and the workspace check, which compiles when overrides are applied.
const uiHealthCheckGracePeriodVariable = "JETS_UI_HEALTH_CHECK_GRACE_PERIOD_SEC"

// UiHealthCheckGracePeriodSec reads JETS_UI_HEALTH_CHECK_GRACE_PERIOD_SEC. nil, for unset or
// empty, leaves the property to CDK, whose default for a service behind a load balancer is
// 60 seconds, so the template does not change. Synth fails on anything but a non-negative
// integer: a typo must not leave a deployment on the default it was meant to replace.
func UiHealthCheckGracePeriodSec() *int {
	secs, err := parseUiHealthCheckGracePeriod(os.Getenv(uiHealthCheckGracePeriodVariable))
	if err != nil {
		log.Fatalf("%s: %v", uiHealthCheckGracePeriodVariable, err)
	}
	return secs
}

func parseUiHealthCheckGracePeriod(value string) (*int, error) {
	if value == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return nil, fmt.Errorf("%q is not a number of seconds", value)
	}
	return &n, nil
}

func (jsComp *JetStoreStackComponents) InferMemLimitMB() float64 {
	var memLimit float64
	memLimitStr := os.Getenv("INFER_MEM_LIMIT_MB")
	if memLimitStr != "" {
		if memLimitInt, err := strconv.Atoi(memLimitStr); err == nil {
			memLimit = float64(memLimitInt)
		}
	} else {
		// 80% of the instance's host RAM, which is 64 GiB on g6e.2xlarge. This is a
		// cgroup limit on *host* RAM and Ollama's memory planner cannot see it, so it
		// protects the instance from the container rather than the container from
		// itself - see the OLLAMA_CONTEXT_LENGTH comment in build_infer_service.go.
		// Was 12 GB, derived from g5.xlarge's 16 GiB.
		memLimit = 1024 * 51 // 51 GB, 80% of 64 GiB
	}
	return memLimit
}

func (jsComp *JetStoreStackComponents) TempDir() string {
	var tmpDir string
	tmpDir = os.Getenv("TMPDIR")
	if tmpDir == "" {
		tmpDir = path.Join(jsComp.JetsTempData(), "tmp")
	}
	return tmpDir
}

// jetStoreBucketSentinel is the name a pipeline document writes to mean the
// deployment's own bucket (awsi.JetStoreBucketSentinel; the stack package does
// not import awsi, and a test holds the two equal). It is resolved at run time
// and is never the name of a bucket, so granting IAM on it grants nothing.
const jetStoreBucketSentinel = "jetstore_bucket"

// externalBucketName matches a bucket name as S3 accepts it, including the
// legacy names an older bucket may still carry (upper case and underscores, up
// to 255 characters): letters, digits, dots, hyphens and underscores only, with
// no whitespace, no scheme and no path.
var externalBucketName = regexp.MustCompile(`^[A-Za-z0-9._-]{3,255}$`)

// ExternalBucketNames splits EXTERNAL_BUCKETS on commas and checks each name.
// It refuses an empty name (",," or a trailing comma), the jetstore_bucket
// sentinel, and a name S3 would not accept, rather than granting IAM on it:
// each of those was passed to Bucket_FromBucketName as a literal bucket name.
// Names are not trimmed, because a name with a space in it was never a bucket.
// The error lists every name refused.
func ExternalBucketNames(value string) ([]string, error) {
	if value == "" {
		return nil, nil
	}
	names := strings.Split(value, ",")
	var refused []string
	for i, name := range names {
		switch {
		case name == "":
			refused = append(refused, fmt.Sprintf("name %d is empty", i+1))
		case name == jetStoreBucketSentinel:
			refused = append(refused, fmt.Sprintf(
				"name %d is %q, which means the deployment's own bucket in a pipeline document and is not a bucket name; leave it out",
				i+1, name))
		case !externalBucketName.MatchString(name):
			refused = append(refused, fmt.Sprintf("name %d, %q, is not a bucket name", i+1, name))
		}
	}
	if len(refused) > 0 {
		return nil, fmt.Errorf("EXTERNAL_BUCKETS=%q: %s", value, strings.Join(refused, "; "))
	}
	return names, nil
}

func (jsComp *JetStoreStackComponents) ResolveExternalBuckets(stack awscdk.Stack) {
	bucketNames, err := ExternalBucketNames(os.Getenv("EXTERNAL_BUCKETS"))
	if err != nil {
		log.Panicf("Terminated due to an invalid env variable: %v", err)
	}
	if len(bucketNames) == 0 {
		return
	}
	jsComp.ExternalBuckets = make([]awss3.IBucket, 0)
	for i, bucketName := range bucketNames {
		b := awss3.Bucket_FromBucketName(stack, jsii.String(fmt.Sprintf("ExternalBucket%d", i)), jsii.String(bucketName))
		if b != nil {
			jsComp.ExternalBuckets = append(jsComp.ExternalBuckets, b)
			log.Printf("Resolved external bucket '%s'\n", *b.BucketArn())
		} else {
			log.Printf("WARNING: External bucket '%s' not found, skipping\n", bucketName)
		}
	}
}

func (jsComp *JetStoreStackComponents) ResolveExternalKmsKey(stack awscdk.Stack) {
	kmsArn := os.Getenv("JETS_S3_KMS_KEY_ARN")
	if len(kmsArn) > 0 {
		// Provide the ability to use the kms key
		jsComp.S3KmsKey = awskms.Key_FromKeyArn(stack, jsii.String("existingKmsKey"), jsii.String(kmsArn))
		jsComp.ExternalKmsKeys = append(jsComp.ExternalKmsKeys, jsComp.S3KmsKey)
		log.Printf("Resolved main external KMS key '%s'\n", kmsArn)
	}
	keysArn := os.Getenv("EXTERNAL_S3_KMS_KEY_ARN")
	if keysArn == "" {
		return
	}
	for key := range strings.SplitSeq(keysArn, ",") {
		if key != "" {
			jsComp.ExternalKmsKeys = append(jsComp.ExternalKmsKeys,
				awskms.Key_FromKeyArn(stack, jsii.String(fmt.Sprintf("ExternalKmsKey%d", len(jsComp.ExternalKmsKeys))), jsii.String(key)))
			log.Printf("Resolved external KMS key '%s'\n", key)
		}
	}
}

func (jsComp *JetStoreStackComponents) GrantEncryptDecryptExternalKmsKey(grantee awsiam.IGrantable) {
	for _, key := range jsComp.ExternalKmsKeys {
		key.GrantEncryptDecrypt(grantee)
	}
}

func (jsComp *JetStoreStackComponents) GrantReadWriteFromExternalBuckets(stack awscdk.Stack, identity awsiam.IGrantable) {
	if len(jsComp.ExternalBuckets) == 0 {
		return
	}
	for _, ibucket := range jsComp.ExternalBuckets {
		ibucket.GrantReadWrite(identity, nil)
	}
}
