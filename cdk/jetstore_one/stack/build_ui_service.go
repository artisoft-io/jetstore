package stack

// Build JetStore Once ECS Tasks

import (
	"os"

	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsec2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsecs"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslogs"
	constructs "github.com/aws/constructs-go/constructs/v10"
	jsii "github.com/aws/jsii-runtime-go"
)

// functions to build the cpipes state machine

func (jsComp *JetStoreStackComponents) BuildUiService(scope constructs.Construct, stack awscdk.Stack, props *JetstoreOneStackProps) {

	// ---------------------------------------
	// Define the JetStore UI Service
	// ---------------------------------------
	jsComp.UiTaskDefinition = awsecs.NewFargateTaskDefinition(stack, jsii.String("uiTaskDefinition"), &awsecs.FargateTaskDefinitionProps{
		MemoryLimitMiB: jsii.Number(1024 * 4),
		Cpu:            jsii.Number(1024),
		ExecutionRole:  jsComp.EcsTaskExecutionRole,
		TaskRole:       jsComp.ApiserverRole(), // its own on a hub or a spoke (build_hub.go)
		RuntimePlatform: &awsecs.RuntimePlatform{
			OperatingSystemFamily: awsecs.OperatingSystemFamily_LINUX(),
			CpuArchitecture:       awsecs.CpuArchitecture_X86_64(),
		},
		Volumes: &[]*awsecs.Volume{
			{
				Name: jsii.String("tmp-volume"),
				// Host is nil because Fargate does not allow host-based volumes
			},
		},
		EphemeralStorageGiB: jsii.Number(40),
	})
	// On a hub or a spoke the role's grants are partly EcsTaskRole's policy, which the
	// service's dependency on its own task role does not reach.
	if jsComp.ApiserverTaskRole != nil {
		jsComp.UiTaskDefinition.Node().AddDependency(jsComp.EcsTaskRole)
	}

	// Define the log group
	uiContainerLogGroup := awslogs.NewLogGroup(stack, jsii.String("UiContainerLogGroup"), &awslogs.LogGroupProps{
		Retention: awslogs.RetentionDays_THREE_MONTHS,
	})
	// Container environment. Built as a variable rather than inline so the infer server
	// identifiers below can be added conditionally.
	uiEnvironment := map[string]*string{
		"JETS_BUCKET":                   jsComp.SourceBucket.BucketName(),
		"JETS_TEMP_DATA":                jsii.String(jsComp.JetsTempData()),
		"TMPDIR":                        jsii.String(jsComp.TempDir()),
		"JETS_DSN_SECRET":               jsComp.RdsSecret.SecretName(),
		"JETS_PIPELINE_HOLD_PARAMETER":  jsii.String(props.PipelineHoldParameterName()),
		"AWS_API_SECRET":                jsComp.ApiSecret.SecretName(),
		"AWS_JETS_ADMIN_PWD_SECRET":     jsComp.AdminPwdSecret.SecretName(),
		"JETS_ENCRYPTION_KEY_SECRET":    jsComp.EncryptionKeySecret.SecretName(),
		"JETS_DOMAIN_KEY_HASH_ALGO":     jsii.String(os.Getenv("JETS_DOMAIN_KEY_HASH_ALGO")),
		"JETS_DOMAIN_KEY_HASH_SEED":     jsii.String(os.Getenv("JETS_DOMAIN_KEY_HASH_SEED")),
		"JETS_REGION":                   jsii.String(os.Getenv("AWS_REGION")),
		"JETS_PIVOT_YEAR_TIME_PARSING":  jsii.String(os.Getenv("JETS_PIVOT_YEAR_TIME_PARSING")),
		"JETS_s3_INPUT_PREFIX":          jsii.String(os.Getenv("JETS_s3_INPUT_PREFIX")),
		"JETS_s3_OUTPUT_PREFIX":         jsii.String(os.Getenv("JETS_s3_OUTPUT_PREFIX")),
		"JETS_s3_STAGE_PREFIX":          jsii.String(GetS3StagePrefix()),
		"JETS_s3_RUN_MANIFEST_PREFIX":   jsii.String(GetS3RunManifestPrefix()),
		"JETS_s3_SCHEMA_TRIGGERS":       jsii.String(GetS3SchemaTriggersPrefix()),
		"JETS_S3_KMS_KEY_ARN":           jsii.String(os.Getenv("JETS_S3_KMS_KEY_ARN")),
		"JETS_SENTINEL_FILE_NAME":       jsii.String(os.Getenv("JETS_SENTINEL_FILE_NAME")),
		"JETS_DOMAIN_KEY_SEPARATOR":     jsii.String(os.Getenv("JETS_DOMAIN_KEY_SEPARATOR")),
		"WORKSPACES_HOME":               jsii.String(jsComp.JetsTempData() + "/workspaces"),
		"WORKSPACE":                     jsii.String(os.Getenv("WORKSPACE")),
		"WORKSPACE_BRANCH":              jsii.String(os.Getenv("WORKSPACE_BRANCH")),
		"WORKSPACE_FILE_KEY_LABEL_RE":   jsii.String(os.Getenv("WORKSPACE_FILE_KEY_LABEL_RE")),
		"WORKSPACE_URI":                 jsii.String(os.Getenv("WORKSPACE_URI")),
		"ACTIVE_WORKSPACE_URI":          jsii.String(os.Getenv("ACTIVE_WORKSPACE_URI")),
		"ENVIRONMENT":                   jsii.String(os.Getenv("ENVIRONMENT")),
		"JETS_PIPELINE_THROTTLING_JSON": jsii.String(os.Getenv("JETS_PIPELINE_THROTTLING_JSON")),
		"JETS_CPIPES_SM_TIMEOUT_MIN":    jsii.String(os.Getenv("JETS_CPIPES_SM_TIMEOUT_MIN")),
		"JETS_CPIPES_SM_ARN":            jsii.String(jsComp.CpipesSmArn),
		"JETS_CPIPES_NATIVE_SM_ARN":     jsii.String(jsComp.CpipesNativeSmArn),
		"JETS_REPORTS_SM_ARN":           jsii.String(jsComp.ReportsSmArn),
		"JETS_ADMIN_EMAIL":              jsii.String(os.Getenv("JETS_ADMIN_EMAIL")),
		// Deployment-time switch for user flow validation on save: turns the
		// unreachable-state warning into a refusal. Off unless set; see
		// jets/userflow/validate.go for why the default is what it is.
		"JETS_USERFLOW_STRICT_REACHABILITY": jsii.String(os.Getenv("JETS_USERFLOW_STRICT_REACHABILITY")),
		// Deployment-time switch turning every git operation on the workspace into a
		// logged no-op: the Workspace Registry screen reports status without shelling out
		// to git, and the update, commit and push actions return a notice instead of
		// acting. It is for a site with no route to a source-control host, and for a
		// developer workstation where WORKSPACES_HOME is a tree of submodules of the
		// developer's own checkout. Off unless the value is 1/true/yes/on; see
		// jets/datatable/git/no_git_access.go, which is the authority on the semantics.
		//
		// **Worth reading before adding the next switch to this map, because it decides
		// how the runtime is allowed to read one.** The entries here that come from the
		// environment are written as jsii.String(os.Getenv(...)) with no test on the
		// result, and nothing drops an empty value, so a variable the operator never set
		// arrives in the task definition present and empty. A runtime that tested
		// presence -- os.LookupEnv -- would therefore read "set" in every deployment from
		// the day its entry landed here, which for this switch would have turned git off
		// everywhere on an unrelated CDK release. The consumer tests the value through
		// utils.IsTruthy for that reason, and no_git_access_test.go covers the empty
		// string explicitly, so adding this line changes nothing for a deployment that
		// does not set the variable.
		"JETS_NO_GIT_ACCESS": jsii.String(os.Getenv("JETS_NO_GIT_ACCESS")),
		// The IDE code guard's off switch (jets/dblogin/codeguard.go): "off", in any
		// case, makes the apiserver, and the update_db it starts, drop the event trigger
		// jets_ide_code_guard at start; empty or anything else keeps it on. Passed to
		// every component that can call dblogin.Ensure (the run_reports task and
		// Lambdas, the compute-pipes nodes), so none re-installs a guard switched off.
		"JETS_IDE_CODE_GUARD": jsii.String(os.Getenv("JETS_IDE_CODE_GUARD")),
		// The deployment's own Pipeline Status buttons, served by the apiserver at login
		// and rendered by the React app after the built-in buttons of the table's last
		// row. A deployment setting so that no workspace document can name them; see the
		// variable's entry in jetstore_one.go. Like every os.Getenv entry above, an unset
		// variable arrives here present and empty, and the apiserver reads empty as "no
		// custom buttons". Added 2026-10-01: nothing had
		// read the variable since the Flutter app that compiled it in was deleted.
		"JETS_CUSTOM_BUTTONS_CONFIG_JSON": jsii.String(os.Getenv("JETS_CUSTOM_BUTTONS_CONFIG_JSON")),
	}

	// Identifiers used by awsi.StartInferServer / StopInferServer, which scale the infer
	// service and its GPU auto scaling group together. Set only when the infer server is
	// part of the stack, so the apiserver can tell "not deployed" from "deployed but
	// stopped". JETS_INFER_ASG_NAME matters beyond convenience: with it set, awsi skips
	// discovering the group through the cluster's capacity provider, which is why the task
	// role needs no capacity-provider read on the normal path.
	//
	// Guarded on the components themselves rather than on DoBuildInferServer(): the infer
	// resources are built conditionally in jetstore_one.go, so a nil check cannot
	// desynchronise from what was actually constructed.
	if jsComp.EcsInferService != nil && jsComp.InferAutoScalingGroup != nil {
		uiEnvironment["JETS_ECS_CLUSTER_NAME"] = jsComp.EcsCluster.ClusterName()
		uiEnvironment["JETS_INFER_SERVICE_NAME"] = jsComp.EcsInferService.ServiceName()
		uiEnvironment["JETS_INFER_ASG_NAME"] = jsComp.InferAutoScalingGroup.AutoScalingGroupName()
	}

	// The agentic detection task, when the stack builds it, so the Detection screen can
	// start it (build_agentic_detect.go). Absent otherwise, which the apiserver reads as
	// "not part of this deployment".
	for k, v := range jsComp.AgenticDetectUiEnvironment {
		uiEnvironment[k] = v
	}

	// The hub and spoke settings, each only when the deployment sets it, and the hub's
	// own bucket on a hub (build_hub.go). Absent otherwise: the apiserver's hub loops
	// start only when their settings are set.
	for k, v := range jsComp.HubUiEnvironment {
		uiEnvironment[k] = v
	}

	// The session purge's settings, for the Session Registry's Preview Purge, which
	// runs the purge Lambda's dry run in the apiserver: the same three the Lambda
	// is given, from the same variables (purge_settings.go). Present whether or
	// not the stack builds the Lambda; unset, the preview says so.
	addPurgeSettings(uiEnvironment)

	// Define the container
	jsComp.UiTaskContainer = jsComp.UiTaskDefinition.AddContainer(jsii.String("uiContainer"), &awsecs.ContainerDefinitionOptions{
		// Use JetStore Image in ecr
		Image:         jsComp.JetStoreImage,
		ContainerName: jsii.String("uiContainer"),
		Essential:     jsii.Bool(true),
		EntryPoint:    jsii.Strings("cbooter", "apiserver"),
		PortMappings: &[]*awsecs.PortMapping{
			{
				Name:          jsii.String("ui-port-mapping"),
				ContainerPort: jsii.Number(8443),
				HostPort:      jsii.Number(8443),
				AppProtocol:   awsecs.AppProtocol_Http(),
			},
		},
		Environment: &uiEnvironment,
		// Secrets: &map[string]awsecs.Secret{
		// 	"API_SECRET":          awsecs.Secret_FromSecretsManager(jsComp.ApiSecret, nil),
		// 	"JETS_ADMIN_PWD":      awsecs.Secret_FromSecretsManager(jsComp.AdminPwdSecret, nil),
		// 	"JETS_ENCRYPTION_KEY": awsecs.Secret_FromSecretsManager(jsComp.EncryptionKeySecret, nil),
		// },
		Logging: awsecs.LogDriver_AwsLogs(&awsecs.AwsLogDriverProps{
			StreamPrefix: jsii.String("task"),
			LogGroup:     uiContainerLogGroup,
		}),
		ReadonlyRootFilesystem: jsii.Bool(true),
	})
	jsComp.UiTaskContainer.AddMountPoints(&awsecs.MountPoint{
		SourceVolume:  jsii.String("tmp-volume"),
		ContainerPath: jsii.String(jsComp.JetsTempData()),
		ReadOnly:      jsii.Bool(false),
	})

	uiServiceProps := &awsecs.FargateServiceProps{
		Cluster:        jsComp.EcsCluster,
		ServiceName:    jsii.String("jetstore-ui"),
		TaskDefinition: jsComp.UiTaskDefinition,
		VpcSubnets:     jsComp.PrivateSubnetSelection,
		AssignPublicIp: jsii.Bool(false),
		DesiredCount:   jsii.Number(1),
		// A new task that never becomes healthy (a failed startup compile, say) stops the
		// deployment and rolls back to the previous task definition, instead of being
		// relaunched until CloudFormation's stabilisation wait fails the stack update.
		// The old task keeps serving either way: minimum healthy is 50%, which ECS rounds up
		// to one task when DesiredCount is 1. A slow start is covered by the grace period
		// below, not by the breaker, whose failure count ECS fixes (3 tasks at this size).
		CircuitBreaker: &awsecs.DeploymentCircuitBreaker{
			Rollback: jsii.Bool(true),
		},
		SecurityGroups: &[]awsec2.ISecurityGroup{
			jsComp.VpcEndpointsSg,
			jsComp.RdsAccessSg,
			// jsComp.ElbInboundSg,
			// Add git access security group to allow outbound access to git providers
			// for pulling workspace definitions
			NewGitAccessSecurityGroup(stack, jsComp.Vpc)},
	}
	if secs := UiHealthCheckGracePeriodSec(); secs != nil {
		// Health check failures are ignored this long after a task starts; unset is CDK's 60s
		uiServiceProps.HealthCheckGracePeriod = awscdk.Duration_Seconds(jsii.Number(float64(*secs)))
	}
	jsComp.EcsUiService = awsecs.NewFargateService(stack, jsii.String("jetstore-ui"), uiServiceProps)
	if phiTagName != nil {
		awscdk.Tags_Of(jsComp.EcsUiService).Add(phiTagName, jsii.String("true"), nil)
	}
	if piiTagName != nil {
		awscdk.Tags_Of(jsComp.EcsUiService).Add(piiTagName, jsii.String("true"), nil)
	}
	if descriptionTagName != nil {
		awscdk.Tags_Of(jsComp.EcsUiService).Add(descriptionTagName, jsii.String("JetStore Platform Microservices and UI service"), nil)
	}
}
