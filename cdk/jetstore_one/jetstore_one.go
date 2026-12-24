package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"

	jetstorestack "github.com/artisoft-io/jetstore/cdk/jetstore_one/stack"
	hubtransport "github.com/artisoft-io/jetstore/jets/hub/transport"
	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awscloudwatch"
	"github.com/aws/aws-cdk-go/awscdk/v2/awscloudwatchactions"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsec2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsecr"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsecs"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslogs"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsrds"
	"github.com/aws/aws-cdk-go/awscdk/v2/awss3"
	"github.com/aws/aws-cdk-go/awscdk/v2/awssecretsmanager"
	"github.com/aws/aws-cdk-go/awscdk/v2/awssns"
	awslambdago "github.com/aws/aws-cdk-go/awscdklambdagoalpha/v2"
	"github.com/aws/aws-sdk-go-v2/aws"
	constructs "github.com/aws/constructs-go/constructs/v10"
	jsii "github.com/aws/jsii-runtime-go"
)

type DbClusterVisitor struct {
	DbMinCapacity *float64
	DbMaxCapacity *float64
}

func (ma DbClusterVisitor) Visit(node constructs.IConstruct) {
	res, ok := node.(awsrds.CfnDBCluster)
	if ok {
		res.SetServerlessV2ScalingConfiguration(&awsrds.CfnDBCluster_ServerlessV2ScalingConfigurationProperty{
			MinCapacity: ma.DbMinCapacity,
			MaxCapacity: ma.DbMaxCapacity,
		})
	}
}

var phiTagName, piiTagName, descriptionTagName *string

// Main Function
// =====================================================================================================
func NewJetstoreOneStack(scope constructs.Construct, id string, props *jetstorestack.JetstoreOneStackProps) awscdk.Stack {
	var sprops awscdk.StackProps
	if props != nil {
		sprops = props.StackProps
	}
	stack := awscdk.NewStack(scope, &id, &sprops)
	// The alarm topic: JETS_SNS_ALARM_TOPIC_ARN, read here rather than by main so that a
	// test synthesising the stack (synthRealStack) reaches it; props.SnsAlarmTopicArn, when a
	// caller sets it, is taken as it is.
	if props.SnsAlarmTopicArn == nil && os.Getenv("JETS_SNS_ALARM_TOPIC_ARN") != "" {
		props.SnsAlarmTopicArn = jsii.String(os.Getenv("JETS_SNS_ALARM_TOPIC_ARN"))
	}
	var alarmAction awscloudwatch.IAlarmAction
	var alarmTopic awssns.ITopic
	if props.SnsAlarmTopicArn != nil {
		alarmTopic = awssns.Topic_FromTopicArn(stack, jsii.String("JetStoreSnsAlarmTopic"), props.SnsAlarmTopicArn)
		alarmAction = awscloudwatchactions.NewSnsAction(alarmTopic)
	}

	// ---------------------------------------
	// Define the JetStore State Machines ARNs
	// ---------------------------------------
	jsComp := &jetstorestack.JetStoreStackComponents{
		CpipesSmArn: fmt.Sprintf("arn:aws:states:%s:%s:stateMachine:%s",
			os.Getenv("AWS_REGION"), os.Getenv("AWS_ACCOUNT"), *props.MkId("cpipesSM")),
		DeployCpipesNative: strings.ToUpper(os.Getenv("DEPLOY_CPIPES_NATIVE")) == "TRUE" || strings.ToUpper(os.Getenv("DEPLOY_CPIPES_NATIVE")) == "1",
		// Read through a function rather than inline, so that the unset case -- which is the
		// whole of the claim that the Python arm changes nothing when off -- is reachable by a test in the stack
		// package. See DeployCpipesPythonFromEnv.
		DeployCpipesPython: jetstorestack.DeployCpipesPythonFromEnv(),
		SkipReportsSM:      jetstorestack.SkipReportsSMFromEnv(),
	}
	if jsComp.DeployCpipesPython {
		log.Println("Deploying CPIPES Python Node Image")
	}
	if jsComp.SkipReportsSM {
		// JETS_REPORTS_SM_ARN is then empty, so starting a reportsSM process fails right away
		log.Println("Skipping the reports state machine (JETS_SKIP_REPORTS_SM)")
	} else {
		jsComp.ReportsSmArn = fmt.Sprintf("arn:aws:states:%s:%s:stateMachine:%s",
			os.Getenv("AWS_REGION"), os.Getenv("AWS_ACCOUNT"), *props.MkId("reportsSM"))
	}
	if jsComp.DeployCpipesNative {
		log.Println("Deploying CPIPES Native Image")
		jsComp.CpipesNativeSmArn = fmt.Sprintf("arn:aws:states:%s:%s:stateMachine:%s",
			os.Getenv("AWS_REGION"), os.Getenv("AWS_ACCOUNT"), *props.MkId("cpipesNativeSM"))
	}
	// Identify external buckets for exchanging data with external systems
	jsComp.ResolveExternalBuckets(stack)
	jsComp.ResolveExternalKmsKey(stack)

	// Build Secrets
	//	- ApiSecret
	//	- AdminPwdSecret
	//	- EncryptionKeySecret
	jsComp.BuildSecrets(scope, stack, props)

	// JetStore Bucket
	// ----------------------------------------------------------------------------------------------
	// The code that defines your stack goes here
	// Create a bucket that, when something is added to it, it causes the Lambda function to fire, which starts a container running.
	// typescript example
	// const bucket = new s3.Bucket(this, 'example-bucket', {
	// 	accessControl: s3.BucketAccessControl.BUCKET_OWNER_FULL_CONTROL,
	// 	encryption: s3.BucketEncryption.S3_MANAGED,
	// 	blockPublicAccess: s3.BlockPublicAccess.BLOCK_ALL
	// });
	// The expiration rules of JETS_S3_LIFECYCLE_JSON, refused here when they do not parse.
	// Unset, there are none and neither kind of bucket changes (stack/s3_lifecycle.go).
	lifecycleRules, err := jetstorestack.S3LifecycleRulesFromEnv()
	if err != nil {
		log.Panicf("Terminated due to an invalid env variable: %v", err)
	}
	bucketName := os.Getenv("JETS_BUCKET_NAME")
	if bucketName == "" {
		sb := awss3.NewBucket(stack, props.MkId("JetStoreBucket"), &awss3.BucketProps{
			RemovalPolicy:     awscdk.RemovalPolicy_DESTROY,
			AutoDeleteObjects: jsii.Bool(true),
			BlockPublicAccess: awss3.BlockPublicAccess_BLOCK_ALL(),
			Versioned:         jsii.Bool(true),
			// AccessControl: awss3.BucketAccessControl_BUCKET_OWNER_FULL_CONTROL,
			ServerAccessLogsPrefix: jsii.String("AccessLogs/"),
			LifecycleRules:         jetstorestack.CreatedBucketLifecycleRules(props.LifecycleRulePrefix(), lifecycleRules),
		})
		if phiTagName != nil {
			awscdk.Tags_Of(sb).Add(phiTagName, jsii.String("true"), nil)
		}
		if piiTagName != nil {
			awscdk.Tags_Of(sb).Add(piiTagName, jsii.String("true"), nil)
		}
		if descriptionTagName != nil {
			awscdk.Tags_Of(sb).Add(descriptionTagName, jsii.String("Bucket to input/output data to/from JetStore"), nil)
		}
		sb.DisallowPublicAccess()
		jsComp.SourceBucket = sb
	} else {
		jsComp.SourceBucket = awss3.Bucket_FromBucketName(stack, jsii.String("ExistingBucket"), jsii.String(bucketName))
		jsComp.BuildImportedBucketLifecycle(stack, props, lifecycleRules)
	}
	awscdk.NewCfnOutput(stack, jsii.String("JetStoreBucketName"), &awscdk.CfnOutputProps{
		Value: jsComp.SourceBucket.BucketName(),
	})

	// Create or lookup a VPC to run tasks in.
	// ----------------------------------------------------------------------------------------------
	jsComp.PublicSubnetSelection = &awsec2.SubnetSelection{
		SubnetType: awsec2.SubnetType_PUBLIC,
	}
	jsComp.PrivateSubnetSelection = &awsec2.SubnetSelection{
		SubnetType: awsec2.SubnetType_PRIVATE_WITH_EGRESS,
	}
	jsComp.IsolatedSubnetSelection = &awsec2.SubnetSelection{
		SubnetType: awsec2.SubnetType_PRIVATE_ISOLATED,
	}

	// Lookup VPC by id if provided otherwise create a new one
	if os.Getenv("JETS_VPC_ID") != "" {
		// Lookup existing VPC by id
		jsComp.Vpc = jetstorestack.LookupJetStoreVPC(stack, os.Getenv("JETS_VPC_ID"))
		// Lookup the vpc endpoints security group by id to use for ecs tasks and lambdas
		jsComp.VpcEndpointsSg = jetstorestack.LookupVpcEndpointsSecurityGroup(stack, os.Getenv("JETS_VPC_ENDPOINTS_SG_ID"))
		// Lookup the vpc endpoint for API Gateway
		jsComp.ApiGatewayVpcEndpoint = jetstorestack.LookupApiGatewayVpcEndpoint(stack,
			os.Getenv("JETS_API_GATEWAY_VPC_ENDPOINT_ID"), jsComp.VpcEndpointsSg)
	} else {
		// Create a new VPC
		jsComp.Vpc = jetstorestack.CreateJetStoreVPC(stack)

		// Add Endpoints on private subnets and return the security group to use in ecs tasks
		jsComp.VpcEndpointsSg = jsComp.AddVpcEndpoints(stack, jsComp.Vpc, jsComp.PrivateSubnetSelection)
	}

	// Add VPC ID as outputs
	awscdk.NewCfnOutput(stack, jsii.String("JetStoreVpcID"), &awscdk.CfnOutputProps{
		Value: jsComp.Vpc.VpcId(),
	})

	// Add VpcEndpointsSg ID to outputs
	awscdk.NewCfnOutput(stack, jsii.String("VpcEndpointsSGID"), &awscdk.CfnOutputProps{
		Value: jsComp.VpcEndpointsSg.SecurityGroupId(),
	})

	// Create security groups
	jsComp.RdsAccessSg = awsec2.NewSecurityGroup(stack, jsii.String("RdsAccessSg"), &awsec2.SecurityGroupProps{
		Vpc:              jsComp.Vpc,
		Description:      jsii.String("Allow access to RDS"),
		AllowAllOutbound: jsii.Bool(false),
	})
	jsComp.InternetAccessSg = awsec2.NewSecurityGroup(stack, jsii.String("InternetAccessSg"), &awsec2.SecurityGroupProps{
		Vpc:              jsComp.Vpc,
		Description:      jsii.String("Allow access to internet"),
		AllowAllOutbound: jsii.Bool(true),
	})

	// Database Cluster
	// ----------------------------------------------------------------------------------------------
	// Create Serverless v2 Aurora Cluster -- Postgresql Server
	// Create username and password secret for DB Cluster
	username := jsii.String("postgres")
	jsComp.RdsSecret = awsrds.NewDatabaseSecret(stack, props.MkId("rdsSecret"), &awsrds.DatabaseSecretProps{
		Username: username,
	})

	// The engine version is resolved in main (jetstorestack.ResolveDbVersion): JETS_DB_VERSION,
	// or the deployed cluster's version when Aurora has upgraded it past JETS_DB_VERSION.
	// Any major.minor is accepted; the S3 features are those every version from 14.5 on has,
	// and the cluster needs them for S3ExportBuckets and S3ImportBuckets.
	dbVersion := awsrds.AuroraPostgresEngineVersion_Of(
		jsii.String(props.DbEngineVersion.String()),
		jsii.String(props.DbEngineVersion.MajorString()),
		&awsrds.AuroraPostgresEngineFeatures{
			S3Import: jsii.Bool(true),
			S3Export: jsii.Bool(true),
		})
	var dbMaintenanceWindow *string
	if props.DbMaintenanceWindow != "" {
		dbMaintenanceWindow = jsii.String(props.DbMaintenanceWindow)
	}

	jsComp.RdsCluster = awsrds.NewDatabaseCluster(stack, jsii.String("pgCluster"), &awsrds.DatabaseClusterProps{
		Engine: awsrds.DatabaseClusterEngine_AuroraPostgres(&awsrds.AuroraPostgresClusterEngineProps{
			Version: dbVersion,
		}),
		Credentials:                awsrds.Credentials_FromSecret(jsComp.RdsSecret, username),
		ClusterIdentifier:          props.MkId(jetstorestack.DbClusterName),
		PreferredMaintenanceWindow: dbMaintenanceWindow,
		DefaultDatabaseName:        jsii.String("postgres"),
		Port:                       jsii.Number(5432),
		DeletionProtection:         jsii.Bool(true),
		Writer: awsrds.ClusterInstance_ServerlessV2(jsii.String("ClusterInstance"), &awsrds.ServerlessV2ClusterInstanceProps{
			AllowMajorVersionUpgrade:   jsii.Bool(true),
			AutoMinorVersionUpgrade:    jsii.Bool(true),
			PubliclyAccessible:         jsii.Bool(false),
			PreferredMaintenanceWindow: dbMaintenanceWindow,
		}),
		Parameters:              &map[string]*string{"rds.force_ssl": aws.String("1")},
		ServerlessV2MinCapacity: props.DbMinCapacity,
		ServerlessV2MaxCapacity: props.DbMaxCapacity,
		Vpc:                     jsComp.Vpc,
		VpcSubnets:              jsComp.IsolatedSubnetSelection,
		S3ExportBuckets: &[]awss3.IBucket{
			jsComp.SourceBucket,
		},
		S3ImportBuckets: &[]awss3.IBucket{
			jsComp.SourceBucket,
		},
		StorageEncrypted: jsii.Bool(true),
		// Enable CloudWatch Logs exports
		CloudwatchLogsExports:   &[]*string{jsii.String("postgresql")},
		CloudwatchLogsRetention: awslogs.RetentionDays_THREE_MONTHS,
	})
	if phiTagName != nil {
		awscdk.Tags_Of(jsComp.RdsCluster).Add(phiTagName, jsii.String("true"), nil)
	}
	if piiTagName != nil {
		awscdk.Tags_Of(jsComp.RdsCluster).Add(piiTagName, jsii.String("true"), nil)
	}
	if descriptionTagName != nil {
		awscdk.Tags_Of(jsComp.RdsCluster).Add(descriptionTagName, jsii.String("Database cluster for JetStore Platform"), nil)
	}
	awscdk.NewCfnOutput(stack, jsii.String("JetStore_RDS_Cluster_ID"), &awscdk.CfnOutputProps{
		Value: jsComp.RdsCluster.ClusterIdentifier(),
	})

	// Grant Database access to ECS Tasks and lambdas
	jsComp.RdsAccessSg.Connections().AllowTo(jsComp.RdsCluster, awsec2.Port_Tcp(jsii.Number(5432)), jsii.String("Allow connection from RdsAccessSg"))

	// Create role for lambda functions requiring access to external buckets
	// Create Lambda execution role with VPC access and assume role permissions
	jsComp.LambdaExecutionRole = awsiam.NewRole(stack, jsii.String("LambdaExecutionRole"), &awsiam.RoleProps{
		AssumedBy: awsiam.NewServicePrincipal(jsii.String("lambda.amazonaws.com"), nil),
		ManagedPolicies: &[]awsiam.IManagedPolicy{
			awsiam.ManagedPolicy_FromAwsManagedPolicyName(jsii.String("service-role/AWSLambdaBasicExecutionRole")),
			awsiam.ManagedPolicy_FromAwsManagedPolicyName(jsii.String("service-role/AWSLambdaVPCAccessExecutionRole")),
		},
	})
	jsComp.RdsSecret.GrantRead(jsComp.LambdaExecutionRole, nil)
	jsComp.SourceBucket.GrantReadWrite(jsComp.LambdaExecutionRole, nil)
	jsComp.GrantReadWriteFromExternalBuckets(stack, jsComp.LambdaExecutionRole)
	jsComp.GrantEncryptDecryptExternalKmsKey(jsComp.LambdaExecutionRole)

	// Create the jsComp.EcsCluster.
	// ==============================================================================================================
	jsComp.EcsCluster = awsecs.NewCluster(stack, props.MkId("ecsCluster"), &awsecs.ClusterProps{
		Vpc:                 jsComp.Vpc,
		ContainerInsightsV2: awsecs.ContainerInsights_ENABLED,
	})
	if phiTagName != nil {
		awscdk.Tags_Of(jsComp.EcsCluster).Add(phiTagName, jsii.String("true"), nil)
	}
	if piiTagName != nil {
		awscdk.Tags_Of(jsComp.EcsCluster).Add(piiTagName, jsii.String("true"), nil)
	}
	if descriptionTagName != nil {
		awscdk.Tags_Of(jsComp.EcsCluster).Add(descriptionTagName, jsii.String("Compute cluster for JetStore Platform"), nil)
	}

	// The task needs two roles -- for simplicity we use the same roles for all ecsTasks...
	//   1. A task execution role (jsComp.EcsTaskExecutionRole) which is used to start the task, and needs to load the containers from ECR etc.
	//   2. A task role (jsComp.EcsTaskRole) which is used by the container when it's executing to access AWS resources.

	// Task execution role.
	// See https://docs.aws.amazon.com/AmazonECS/latest/developerguide/task_execution_IAM_role.html
	// While there's a managed role that could be used, that CDK type doesn't have the handy GrantPassRole helper on it.
	jsComp.EcsTaskExecutionRole = awsiam.NewRole(stack, jsii.String("taskExecutionRole"), &awsiam.RoleProps{
		AssumedBy: awsiam.NewServicePrincipal(jsii.String("ecs-tasks.amazonaws.com"), &awsiam.ServicePrincipalOpts{}),
	})
	jsComp.EcsTaskExecutionRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("ecr:BatchCheckLayerAvailability", "ecr:GetDownloadUrlForLayer", "ecr:BatchGetImage", "logs:CreateLogStream", "logs:PutLogEvents", "ecr:GetAuthorizationToken"),
		Resources: jsii.Strings("*"),
	}))

	// Task role, which needs to write to CloudWatch and read from the bucket.
	// The Task Role needs access to the bucket to receive events.
	jsComp.EcsTaskRole = awsiam.NewRole(stack, jsii.String("taskRole"), &awsiam.RoleProps{
		AssumedBy: awsiam.NewServicePrincipal(jsii.String("ecs-tasks.amazonaws.com"), &awsiam.ServicePrincipalOpts{}),
	})
	jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"),
		Resources: jsii.Strings("*"),
	}))
	jsComp.SourceBucket.GrantReadWrite(jsComp.EcsTaskRole, nil)
	jsComp.GrantReadWriteFromExternalBuckets(stack, jsComp.EcsTaskRole)
	jsComp.GrantEncryptDecryptExternalKmsKey(jsComp.EcsTaskRole)

	// Provide access to the secrets
	jsComp.RdsSecret.GrantRead(jsComp.EcsTaskRole, nil)
	jsComp.ApiSecret.GrantRead(jsComp.EcsTaskRole, nil)
	jsComp.AdminPwdSecret.GrantRead(jsComp.EcsTaskRole, nil)
	jsComp.EncryptionKeySecret.GrantRead(jsComp.EcsTaskRole, nil)

	// JetStore Image from ecr -- referenced in most legacy tasks:
	// - ui service
	// - run reports task
	// ----------------------------------------------------------------------------------------------
	jsComp.JetStoreImage = awsecs.AssetImage_FromEcrRepository(
		//* example: arn:aws:ecr:us-east-1:470601442608:repository/jetstore_test_ws
		awsecr.Repository_FromRepositoryArn(stack, jsii.String("jetstore-image"), jsii.String(os.Getenv("JETS_ECR_REPO_ARN"))),
		jsii.String(os.Getenv("JETS_IMAGE_TAG")))

	// JetStore Cpipes Image from ecr -- referenced in most tasks
	jsComp.CpipesImage = awsecs.AssetImage_FromEcrRepository(
		awsecr.Repository_FromRepositoryArn(stack, jsii.String("jetstore-cpipes-image"), jsii.String(os.Getenv("CPIPES_ECR_REPO_ARN"))),
		jsii.String(os.Getenv("CPIPES_IMAGE_TAG")))

	// Build ECS Tasks
	// ---------------------------------------------
	//	- RunreportTaskDefinition
	//	- CpipesTaskDefinition
	jsComp.BuildEcsTasks(scope, stack, props)

	// Build the scheduled agentic detection task, when JETS_AGENTIC_DETECT_HOUR_UTC is set
	// ---------------------------------------------
	//	- AgenticDetectTaskDefinition, and its daily rule
	jsComp.BuildAgenticDetect(scope, stack, props)

	// Build the hub's bucket, its policy and its alarms, when JETS_HUB_ENABLED=true, and
	// grant the apiserver its parent hub's bucket, when JETS_HUB_BUCKET is set
	// ---------------------------------------------
	//	- HubBucket, and HubUiEnvironment for BuildUiService
	jsComp.BuildHub(scope, stack, props, alarmAction)

	// Build JetStore general prupose Lambdas:
	// ---------------------------------------------
	//	- StatusUpdateLambda
	//	- SecretRotationLambda
	//	- RunReportsLambda
	//	- PurgeDataLambda
	jsComp.BuildLambdas(scope, stack, props)

	// Build the Api Gateway Lambda and REST API
	// ---------------------------------------------
	//	- ApiGatewayLambda
	//	- JetsApi
	jsComp.BuildApiLambdas(scope, stack, props)

	// Build Run Reports State Machine
	// ---------------------------------------------
	if !jsComp.SkipReportsSM {
		jsComp.BuildRunReportsSM(scope, stack, props)
	}

	// Build lambdas used by cpipesSM/cpipesNativeSM:
	//	- CpipesNodeLambda
	//	- CpipesStartShardingLambda
	//	- CpipesStartReducingLambda
	// --------------------------------------------------------------------------------------------------------------
	jsComp.BuildCpipesLambdas(scope, stack, props)
	if jsComp.DeployCpipesNative {
		jsComp.BuildCpipesNativeSM(scope, stack, props)
	}
	// Build the cpipes State Machine (cpipesSM)
	jsComp.BuildCpipesSM(scope, stack, props)

	// Build the infer State Machine (inferSM)
	if jsComp.DoBuildInferServer() {
		// Infer Image from ecr -- Ollama + cbooter, built from dockerfiles/Dockerfile.infer_service.
		// Resolved here rather than alongside JetStoreImage so the ECR repo lookup construct is
		// only created when the infer server is actually being built.
		jsComp.InferImage = awsecs.AssetImage_FromEcrRepository(
			awsecr.Repository_FromRepositoryArn(stack, jsii.String("jetstore-infer-image"),
				jsii.String(jsComp.InferEcrRepoArn())),
			jsii.String(jsComp.InferImageTag()))

		if jsComp.BuildInferEc2(scope, stack, props) != nil {
			jsComp.BuildInferService(scope, stack, props)
		}
	}

	// RegisterKey Lambda
	jsComp.BuildRegisterKeyLambdas(scope, stack, props)

	// The segmented EDI pre-processor Lambda, when JETS_EDI_LAYOUTS_DIR is set
	jsComp.BuildEdiPreprocessLambda(scope, stack, props)

	// ---------------------------------------
	// Allow JetStore Tasks Running in JetStore Container
	// permission to execute the StateMachines
	// These execution are performed in code so must give permission explicitly
	// ---------------------------------------
	resources := []*string{
		jsComp.CpipesSM.StateMachineArn(),
	}
	if jsComp.ReportsSM != nil {
		resources = append(resources, jsComp.ReportsSM.StateMachineArn())
	}
	if jsComp.DeployCpipesNative {
		resources = append(resources, jsComp.CpipesNativeSM.StateMachineArn())
	}

	jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("states:StartExecution"),
		Resources: &resources,
	}))

	// ---------------------------------------
	// Allow JetStore Tasks to start and stop the Infer Server
	// ---------------------------------------
	// Used by awsi.StartInferServer / StopInferServer, called from the UI service. The task
	// and its GPU instance scale independently, so this covers both the ECS service and the
	// auto scaling group behind it. These land on the shared EcsTaskRole -- the convention
	// stated where the role is created -- so the cpipes and run-reports tasks receive them
	// too, which is what would be wanted if a pipeline step ever needs inference.
	//
	// Guarded on the components rather than DoBuildInferServer() so this cannot reference a
	// nil resource if the infer build above was skipped for any other reason.
	if jsComp.EcsInferService != nil && jsComp.InferAutoScalingGroup != nil {
		jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
			Actions:   jsii.Strings("ecs:DescribeServices", "ecs:UpdateService"),
			Resources: &[]*string{jsComp.EcsInferService.ServiceArn()},
		}))
		jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
			Actions:   jsii.Strings("autoscaling:SetDesiredCapacity"),
			Resources: &[]*string{jsComp.InferAutoScalingGroup.AutoScalingGroupArn()},
		}))
		jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
			// Autoscaling Describe* actions have no resource types, so this cannot be scoped.
			Actions:   jsii.Strings("autoscaling:DescribeAutoScalingGroups"),
			Resources: jsii.Strings("*"),
		}))
		// The remaining two are only for awsi's fallback path, which discovers the auto
		// scaling group through the cluster's capacity provider when JETS_INFER_ASG_NAME is
		// absent. The UI container always has that variable set, so this is here to keep the
		// fallback from failing with a confusing AccessDenied rather than because the normal
		// path needs it. DescribeCapacityProviders has no resource types either.
		jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
			Actions:   jsii.Strings("ecs:DescribeClusters"),
			Resources: &[]*string{jsComp.EcsCluster.ClusterArn()},
		}))
		jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
			Actions:   jsii.Strings("ecs:DescribeCapacityProviders"),
			Resources: jsii.Strings("*"),
		}))
	}

	// Also to the shared Lambda role & register key lambda. The status update Lambda's own
	// role names the state machines it starts (newStatusUpdateLambdaRole); the shared role
	// keeps the statement it carried while the status update Lambda shared it, for its
	// Lambdas that start a pipeline (SqsRegisterKeyLambda, an installation-specific entry).
	// It names the same ARNs, the ones those Lambdas' environment carries: a pipeline is
	// started on the ARN of JETS_CPIPES_SM_ARN, JETS_CPIPES_NATIVE_SM_ARN or
	// JETS_REPORTS_SM_ARN (startStateMachine, jets/datatable/pipeline_execution.go). They are
	// the ARN strings rather than the state machines' attributes: the state machines invoke
	// Lambdas of this role, so naming the attributes would be a circular dependency. Until
	// 2026-12-20 the statement was on "*" for that reason.
	startableArns := jsComp.StateMachineArns()
	jsComp.LambdaExecutionRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("states:StartExecution"),
		Resources: &startableArns,
	}))
	// The register-key Lambda's own role names the same ARNs: a registration starts its
	// pipelines through startStateMachine, from the three variables of its environment, and
	// so does a site entry of JETS_REGISTER_KEY_LAMBDA_ENTRY, which wraps the stock handler
	// (registerkey.Run). It was on "*" until 2026-12-20, for the circular dependency the ARN
	// strings avoid.
	jsComp.RegisterKeyV2Lambda.AddToRolePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("states:StartExecution"),
		Resources: &startableArns,
	}))

	// ---------------------------------------
	// The pipeline hold (jets/pipelinehold): a Systems Manager parameter that
	// exists while pipeline starts are held. Every component that starts a
	// pipeline reads it; the UI service also sets and clears it, from the top
	// bar's Pipeline starts dialog. The stack does not create it, so the grant
	// names its ARN rather than a resource of the stack. A component without
	// the read permission is not held (a failed read is logged and fails open).
	// ---------------------------------------
	holdParameterArn := jsii.String(props.PipelineHoldParameterArn())
	jsComp.EcsTaskRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("ssm:GetParameter", "ssm:PutParameter", "ssm:DeleteParameter"),
		Resources: &[]*string{holdParameterArn},
	}))
	holdReaders := []awslambdago.GoFunction{jsComp.StatusUpdateLambda, jsComp.RegisterKeyV2Lambda}
	if jsComp.SqsRegisterKeyLambda != nil {
		holdReaders = append(holdReaders, jsComp.SqsRegisterKeyLambda)
	}
	for _, fn := range holdReaders {
		fn.AddToRolePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
			Actions:   jsii.Strings("ssm:GetParameter"),
			Resources: &[]*string{holdParameterArn},
		}))
	}
	// The shared Lambda role keeps the read it had while the status update Lambda shared it,
	// for a Lambda of an installation-specific entry on it that starts a pipeline. It is the
	// statement SqsRegisterKeyLambda's read adds, when there is one, which CDK merges into it
	jsComp.LambdaExecutionRole.AddToPolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("ssm:GetParameter"),
		Resources: &[]*string{holdParameterArn},
	}))

	// ---------------------------------------
	// Add Secret Rotation Schedules
	// ---------------------------------------
	jsComp.AddSecretRotationSchedules(scope, stack, props)

	// ---------------------------------------
	// Define the JetStore UI Service
	// ---------------------------------------
	jsComp.BuildUiService(scope, stack, props)

	// ---------------------------------------
	// Build the UI ELB
	// ---------------------------------------
	jsComp.BuildELB(scope, stack, props)

	// Attach Web ACL (WAFv2) to ELB
	jsComp.BuildWAFV2(scope, stack, props)

	// Add the ELB alerts
	jetstorestack.AddElbAlarms(stack, jetstorestack.UiElbAlarmPrefix, jsComp.UiLoadBalancer, alarmAction, props)
	jetstorestack.AddJetStoreAlarms(stack, alarmAction, props)

	// Add an Errors alarm on each Lambda that runs unattended, once every Lambda is built
	jsComp.AddLambdaErrorAlarms(stack, alarmAction, props)

	// Add an alarm on each state machine's timed-out and aborted executions, which end before
	// the status update runs
	jsComp.AddStateMachineAlarms(stack, alarmAction, props)

	// Send those same ends of an execution to the status update, which records their runs
	// failed (execution_end_rule.go)
	jsComp.AddExecutionEndRule(stack, props)

	// Send Secrets Manager's RotationFailed events for the four secrets the stack rotates
	// (AddSecretRotationSchedules) to the alarm topic, when there is one: a rotation that fails
	// before the rotation Lambda runs has no Errors datapoint
	jetstorestack.AddSecretRotationFailedRule(stack, alarmTopic, []awssecretsmanager.ISecret{
		jsComp.RdsSecret, jsComp.ApiSecret, jsComp.AdminPwdSecret, jsComp.EncryptionKeySecret,
	}, props)

	// Add the RDS alerts
	jetstorestack.AddRdsAlarms(stack, jsComp.RdsCluster, alarmAction, props)

	// Add jump server
	if os.Getenv("BASTION_HOST_KEYPAIR_NAME") != "" {
		jsComp.BastionHost = awsec2.NewBastionHostLinux(stack, jsii.String("JetstoreJumpServer"), &awsec2.BastionHostLinuxProps{
			Vpc:             jsComp.Vpc,
			InstanceName:    props.MkId("JetstoreJumpServer"),
			SubnetSelection: jsComp.PublicSubnetSelection,
		})
		jsComp.BastionHost.Instance().Instance().AddPropertyOverride(jsii.String("KeyName"), os.Getenv("BASTION_HOST_KEYPAIR_NAME"))
		jsComp.BastionHost.AllowSshAccessFrom(awsec2.Peer_AnyIpv4())
		jsComp.BastionHost.Connections().AllowTo(jsComp.RdsCluster, awsec2.Port_Tcp(jsii.Number(5432)), jsii.String("Allow connection from jsComp.BastionHost"))
		if phiTagName != nil {
			awscdk.Tags_Of(jsComp.BastionHost).Add(phiTagName, jsii.String("false"), nil)
		}
		if piiTagName != nil {
			awscdk.Tags_Of(jsComp.BastionHost).Add(piiTagName, jsii.String("false"), nil)
		}
		if descriptionTagName != nil {
			awscdk.Tags_Of(jsComp.BastionHost).Add(descriptionTagName, jsii.String("Bastion host for JetStore Platform"), nil)
		}
	}
	return stack
}

// Expected Env Variables
// ----------------------
// ACTIVE_WORKSPACE_URI source of active workspace
// AWS_ACCOUNT (required)
// AWS_PREFIX_LIST_ROUTE53_HEALTH_CHECK (required) region specific aws prefix list for endpoint access
// AWS_PREFIX_LIST_S3 (required) region specific aws prefix list for endpoint access
// AWS_REGION (required)
// BASTION_HOST_KEYPAIR_NAME (optional, no keys deployed if not defined)
// ENVIRONMENT (used by run_report)
// EXTERNAL_BUCKETS (optional, comma-separated list of third party buckets to read/write file for cpipes;
//   an empty name, the jetstore_bucket sentinel or a name S3 would not accept stops the synth)
// EXTERNAL_S3_KMS_KEY_ARN (optional, additional kms keys for reading external buckets)
// EXTERNAL_SQS_ARN (optional, sqs queue for sqs register key lambda)
// JETS_PIVOT_YEAR_TIME_PARSING (optional, pivot year used in date_util.ParseDateTime function)
// JETS_ADMIN_EMAIL (optional, email of build-in admin, default: admin)
// JETS_BUCKET_NAME (optional, use existing bucket by name, create new bucket if empty)
// JETS_S3_LIFECYCLE_JSON (optional, default none) expiration rules for the JetStore bucket, a JSON
//   object from object-key prefix to whole days, e.g. {"jetstore/stage/process_name=": 15, "jetstore/output/": 90}.
//   Keys are taken verbatim, so a folder's prefix ends in "/" ("jetstore/in" also matches "jetstore/input/").
//   Each rule, with ID jetstore<JETS_STACK_SUFFIX>-<n> by sorted prefix, expires current versions after the
//   days given, noncurrent versions after 1 day and incomplete multipart uploads after 7. A created bucket
//   takes them in its LifecycleRules; an imported one (JETS_BUCKET_NAME) gets them from a custom resource
//   (lambdas/s3_lifecycle), which keeps every rule it did not write, and runs during cdk deploy only, when
//   the value changes. Unset, empty or {}: no rule and no resource. A value that is not an object of
//   positive whole days, has a key that is empty, starts with "/" or is given twice, or has more than 1000
//   entries stops the synth (S3LifecycleRulesFromEnv, stack/s3_lifecycle.go).
// JETS_CERT_ARN (not required unless JETS_ELB_MODE==public)
// JETS_CPIPES_TASK_CPU allocated cpu in vCPU units
// JETS_CPIPES_TASK_MEM_LIMIT_MB memory limit, based on fargate table
// JETS_CPIPES_LAMBDA_MEM_LIMIT_MB memory limit for cpipes execution node lambda
//
//	JETS_CPIPES_NODE_LAMBDA_ENTRY (optional, path to handler code for the cpipes execution
//	node lambda, default lambdas/compute_pipes/cp_node) Points the node lambda at a site
//	main -- the stock one plus a compute_pipes operator registration -- typically in a
//	client workspace repo's go/lambdas/. Unlike the three JETS_*_LAMBDA_ENTRY variables that
//	gate a lambda out of the stack altogether, leaving this unset does not skip a lambda: it
//	builds the stock entry, so a stack that never sets it synthesises what it synthesised
//	before. It is one of two such defaulting entries as of 2026-09-16, the other being
//	JETS_REGISTER_KEY_LAMBDA_ENTRY below -- so "the three below" is no longer a way to name
//	the gating ones, and they are JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY,
//	JETS_API_GATEWAY_LAMBDA_ENTRY and JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY. See
//	stack/build_cpipes_lambdas.go and cpipesNodeLambdaDefaultEntry there.
//
// JETS_CPIPES_SM_TIMEOUT_MIN (optional) state machine timeout for CPIPES_SM, default 60 min
// JETS_TEMP_DATA (optional) JetStore temp directory for containers, default /jetsdata
// TMPDIR (optional) temp directory for containers, default ${JETS_TEMP_DATA}/tmp
// CPIPES_STATUS_NOTIFICATION_ENDPOINT api gateway endpoint to send start and end notifications
// CPIPES_STATUS_NOTIFICATION_ENDPOINT_JSON api gateway endpoints based on file key component to send start and end notifications
// CPIPES_START_NOTIFICATION_JSON template for the cpipes start notification
// CPIPES_COMPLETED_NOTIFICATION_JSON template for the cpipes completed notification
// CPIPES_FAILED_NOTIFICATION_JSON template for the cpipes failed notification
// JETS_CPU_UTILIZATION_ALARM_THRESHOLD (optional, threshold of the database CPUUtilization alarm, in percent, default 60)
// JETS_CUSTOM_BUTTONS_CONFIG_JSON (optional) the deployment's own buttons on the UI's Pipeline
//	Status table, as a JSON array in the shape the Flutter UI read: each entry has a type
//	(fetch_stage_to_clipboard), a key, a label, fsk_params, a file_path under the stage prefix
//	with {{column}} placeholders, and an optional replace_text/replace_with pair. Passed through
//	unchanged to the UI service's environment, where the apiserver serves it to a signed-in user
//	and the React app appends the buttons to the table's last action row. It is a deployment
//	setting rather than a workspace one on purpose: a workspace document cannot name these
//	buttons (fromConfigRowActions is unauthorable), so a workspace file cannot configure a
//	deployment. Unset, or empty, means no custom buttons. A value that is not valid JSON is
//	reported below as a warning and still passed through; the apiserver is the party that
//	refuses it, by serving no buttons rather than failing the login.
//	Until 2026-10-01 nothing read this variable: it was a compile-time constant of the Flutter
//	app, and its Docker build argument was removed with that app. This synth-time half landed
//	first. The apiserver serves it at sign-in (jets/apiserver/custom_buttons.go, 2026-10-01),
//	and the React app draws the buttons on the Pipeline Status table from the same day
//	(jetsclient_ide/src/actions/customButtons.ts).
// JETS_DB_MAX_CAPACITY (required, Aurora Serverless v2 max capacity in ACU units, default 6)
// JETS_DB_MIN_CAPACITY (required, Aurora Serverless v2 min capacity in ACU units, default 0.5)
// JETS_DOMAIN_KEY_HASH_ALGO (values: md5, sha1, none (default))
// JETS_DOMAIN_KEY_HASH_SEED (required for md5 and sha1. MUST be a valid uuid )
// JETS_DOMAIN_KEY_SEPARATOR used as separator to domain key elements
// JETS_USERFLOW_STRICT_REACHABILITY (optional, values: 1/true/yes/on; anything else, including
//	unset, is off) refuse to save a .uf.json user flow that contains a state nothing
//	transitions to, instead of reporting it as a warning. Off by default because the workspace
//	flows shipped today include one such state; see jets/userflow/validate.go.
// JETS_ECR_REPO_ARN (required)
// CPIPES_ECR_REPO_ARN (required for cpipes server)
// CPIPES_LAMBDA_ECR_REPO_ARN (required for cpipes native lambdas)
// JETS_ELB_INTERNET_FACING (not required unless JETS_ELB_MODE==public, values: true, false)
// JETS_ELB_MODE (defaults private)
// JETS_ELB_NO_ALL_INCOMING UI ELB SG w/o all incoming traffic (not required unless JETS_ELB_INTERNET_FACING==true, default false, values: true, false)
// JETS_GIT_ACCESS (optional) value is list of SCM e.g. 'github,bitbucket'. **Synth-time only:
//	no container receives it.** It is read once, by NewGitAccessSecurityGroup
//	(stack/jetstore_github.go:147), to add egress rules to those providers' address ranges: one
//	os.Getenv in the whole CDK app besides the synth log below, measured 2026-09-07, and no
//	task definition's environment map carries the name -- so the apiserver cannot read it and
//	does not change what it does when it is unset. This is worth stating because "deployed
//	without JETS_GIT_ACCESS" reads as a statement about the runtime and is a statement about
//	the network: it decides whether a git operation could reach a host, not whether one is
//	attempted. The runtime switch is JETS_NO_GIT_ACCESS below.
// GITHUB_TOKEN (optional, synth-time only) with JETS_GIT_ACCESS naming github, authenticates the
//	GET https://api.github.com/meta that lists GitHub's git CIDRs. Unauthenticated, that request is
//	limited to 60 an hour per IP address, which a shared CI runner can exhaust; the synth then stops
//	with GitHub's 403 message and when the limit resets. Its value is never logged.
// JETS_HUB_ENABLED (optional, true makes the stack a hub of other stacks: the hub's bucket, its
//	policy, its three alarms in the namespace JetStore/Hub; requires JETS_HUB_SPOKES_JSON). See
//	stack/build_hub.go and jets/hub/transport, which reads and refuses every JETS_HUB_* setting.
// JETS_HUB_SPOKES_JSON (required on a hub, [{"stack_id": "...", "account": "123456789012",
//	"group": "..."}]: the spokes allowed to write, each account once)
// JETS_HUB_SILENT_AFTER_MIN (optional on a hub, minutes without a batch before a spoke is silent,
//	default 180)
// JETS_HUB_FORWARD_KINDS (optional on a hub that is a spoke, the record kinds it forwards to its
//	parent, comma-separated; unset forwards all)
// JETS_HUB_INGEST_INTERVAL_MIN (optional on a hub, minutes between the ingestion's cycles, 1 to
//	15, the hub's alarms' period; default 5)
// JETS_HUB_STACK_ID, JETS_HUB_BUCKET (optional, together make the stack a spoke: its stack_id in its
//	parent hub's fleet, and the parent's bucket, the HubBucketName output of the hub's stack)
// JETS_HUB_BUCKET_REGION (optional on a spoke, the bucket's region when it is not AWS_REGION)
// JETS_HUB_PUBLISH_INTERVAL_MIN, JETS_HUB_POLL_INTERVAL_MIN (optional on a spoke, turn on the
//	publisher and the poll for requests, every so many minutes)
// JETS_HUB_NO_ACO_DATA (optional on a spoke, true turns off small-count suppression; unset suppresses)
//	Every JETS_HUB_* setting reaches the UI service's environment only when it is set; with none
//	set the stack builds nothing for the hub. A wrong value stops the synth.
// JETS_IMAGE_TAG (required)
// CPIPES_IMAGE_TAG (required for cpipes server)
// DEPLOY_CPIPES_NATIVE (optional, values: TRUE, 1, case-insensitive) builds cpipesNativeSM and its
//
//	node lambda CpipesNativeNodeLambda, read from CPIPES_LAMBDA_ECR_REPO_ARN at CPIPES_IMAGE_TAG. Read at
//	synth only; it is not passed to the containers or lambdas.
//
// DEPLOY_CPIPES_PYTHON (optional, values: TRUE, 1, case-insensitive; anything else including
//
//	unset and empty leaves it off) builds the Python compute pipes node -- the
//	container-image Lambda CpipesPythonNodeLambda, from
//	dockerfiles/Dockerfile.cpipes_python_lambda -- and adds the third arm of
//	ecsOrLambdaChoice that routes a reducing iteration to it, in **both** cpipes state
//	machines. Requires CPIPES_PYTHON_LAMBDA_ECR_REPO_ARN and CPIPES_PYTHON_LAMBDA_IMAGE_TAG.
//	**With it unset nothing changes**: the two blocks it gates are the whole of the change,
//	so the synthesised template is the one a deployment gets today (measured as a byte
//	comparison rather than claimed). It is a separate gate from
//	DEPLOY_CPIPES_NATIVE and not a value of one selector, because the two are not
//	alternatives -- a deployment can want the native node for jetrules steps and the Python
//	node for its own operators.
//
// CPIPES_PYTHON_LAMBDA_ECR_REPO_ARN (required when DEPLOY_CPIPES_PYTHON, the ECR repository
//
//	holding the cpipes_python_lambda image)
//
// CPIPES_PYTHON_LAMBDA_IMAGE_TAG (required when DEPLOY_CPIPES_PYTHON, the tag or digest of
//
//	that image). Named for the lambda, as CPIPES_PYTHON_LAMBDA_ECR_REPO_ARN above is:
//	the two describe one image and are read together, so they carry one prefix.
// JETS_NBR_NAT_GATEWAY (optional, default to 0), set to 1 to be able to reach out to github for git integration
// JETS_NO_GIT_ACCESS (optional, values: 1/true/yes/on, case-insensitive and trimmed; anything
//	else, including unset and including the empty string, leaves git integration on) turns the
//	workspace's git operations into logged no-ops. The Workspace Registry screen then reports
//	its status from the file system without shelling out to git, and the update, commit and
//	push actions return a notice saying which variable produced the silence instead of acting.
//	Two deployments want it: a site with no route to a source-control host, whose image
//	carries a workspace with no .git in it, and a developer workstation, where WORKSPACES_HOME
//	is a tree of submodules of the developer's own checkout and a button in the UI would
//	otherwise run switch, pull, add -A and push against it.
//	The value is tested rather than the presence, and that is mechanical rather than a
//	preference: build_ui_service.go sets this entry from os.Getenv unconditionally, so an
//	operator who never set it still gets it in the task definition, empty. See
//	jets/datatable/git/no_git_access.go. Distinct from JETS_GIT_ACCESS above, which is a
//	synth-time network control the runtime cannot read.
// JETS_IDE_CODE_GUARD (optional, value: off, case-insensitive and trimmed; anything else,
//	including unset and the empty string, leaves the guard on) turns off the IDE code guard,
//	the event trigger jets_ide_code_guard that refuses functions, triggers, policies and the
//	like from the jets_ide login (jets/dblogin/codeguard.go). At its next start the apiserver
//	drops the trigger as its own database user. It is the way out of a guard that refuses DDL
//	it should not, on an installation whose database only the application reaches; while it is
//	off, SQL run as jets_ide can create code that runs as the apiserver's user. Passed to every
//	component that can call dblogin.Ensure, so none re-installs the guard: the apiserver (and
//	the update_db it starts), the run_reports task and Lambdas, and the compute-pipes nodes
//	(the ECS task and the Go and native node Lambdas).
// JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY (optional, path to handler code for run_reports lambda in cpipes pipelines)
// JETS_SKIP_REPORTS_SM (optional, values: TRUE, FALSE, default FALSE) set to TRUE to leave out the
// reports state machine (reportsSM) and its run reports ECS task, for installations where no
// process_config row uses reportsSM. When JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY is also set, the
// stock RunReportsLambda it replaces in cpipesSM is left out too.
//
//	JETS_REGISTER_KEY_LAMBDA_ENTRY (optional, path to handler code for the register key
//	lambda, default lambdas/register_keys/register_keys_v2) Points registerKeyV2 at a site
//	main -- the stock handler plus site-specific logic before registration -- typically in a
//	client workspace repo's go/lambdas/. Leaving this unset does not skip a lambda: it builds
//	the stock entry, so a stack that never sets it synthesises what it synthesised before.
//	Empty counts as unset. It is the second of the two defaulting entries, the other being
//	JETS_CPIPES_NODE_LAMBDA_ENTRY above; the three that gate a lambda out of the stack
//	altogether are JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY, JETS_API_GATEWAY_LAMBDA_ENTRY and
//	JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY. Both defaulting variables resolve through
//	lambdaEntryOrDefault (stack/stack_model.go). See
//	stack/build_registerkey_lambdas.go and registerKeyLambdaDefaultEntry there.
//
// JETS_s3_INPUT_PREFIX (required)
// JETS_s3_OUTPUT_PREFIX (required)
// JETS_s3_STAGE_PREFIX (optional) required for cpipes, default replace '/input' with '/stage' in JETS_s3_INPUT_PREFIX
// JETS_s3_SCHEMA_TRIGGERS (optional) required for cpipes using schema managers, default replace '/input' with '/schema_triggers' in JETS_s3_INPUT_PREFIX
// JETS_s3_RUN_MANIFEST_PREFIX (optional) where a completed run's manifest is written, default replace '/input' with
//   '/run_manifests' in JETS_s3_INPUT_PREFIX; must not overlap the input, stage or schema triggers prefix, or the synth
//   stops (CheckRunManifestPrefix, stack/stack_model.go)
// JETS_S3_KMS_KEY_ARN (optional, default to account default KMS key) Server side encryption of s3 objects
// JETS_SECRETS_ROTATION_DAYS (required, nbr of days to trigger secret rotation, default 30 days)
// JETS_SENTINEL_FILE_NAME (optional, fixed file name for multipart sentinel file - file of size 0)
// JETS_EDI_LAYOUTS_DIR (optional, absolute path in the cpipes Lambda image of the segmented EDI layouts, /edi_layouts
//   as dockerfiles/Dockerfile.compile_ws installs them; unset builds no pre-processor Lambda)
// JETS_s3_EDI_PREFIX (optional) where raw segmented EDI files land, default replace '/input' with '/edi_input' in JETS_s3_INPUT_PREFIX
// JETS_s3_EDI_ERROR_PREFIX (optional) where a rejected one goes with its report, default replace '/input' with '/edi_error'
// JETS_EDI_MAX_FILE_MB (optional, default 2048) the size above which the pre-processor refuses a file unread
// JETS_SNS_ALARM_TOPIC_ARN (optional but recommended, sns topic every alarm sends to, the Lambda Errors
//   alarms included, and the target of the secretRotationFailed EventBridge rule, which only exists
//   when it is set; unset, the alarms exist and notify nobody)
// JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY (optional, path to handler code for sqs register key lambda)
// JETS_API_GATEWAY_LAMBDA_ENTRY (optional, path to handler code for api gateway lambda)
// JETS_API_GATEWAY_EXEC_ROLE_NAME (optional, exec role of api gateway, required when api gateway is deployed)
//	used verbatim as the role's name, so it must be a name IAM takes (1 to 64 letters, digits and
//	+ = , . @ _ -), or the synth stops (apiGatewayExecRoleName, stack/build_api_lambdas.go). A role's
//	name is the account's, in every region: two stacks of one account, in one region or in two, need
//	two names, or the second deployment fails with EntityAlreadyExists. The stack does not derive it
//	from JETS_STACK_SUFFIX, since a trust outside the stack may name the role.
// JETS_API_GATEWAY_EXTERNAL_ROLES_ARN (optional, list of external roles that can assume the exec role of api gateway)
// JETS_API_GATEWAY_DEPLOY_TEST_LAMBDA (optional, set to TRUE to deploy test lambda for api gateway)
// JETS_API_GATEWAY_RESOURCE_POLICY_JSON (optional, api gateway resource policy in json format)
// JETS_SQS_REGISTER_KEY_VPC_ID (optional, external vpc to attached the sqs register key lambda)
// JETS_SQS_REGISTER_KEY_SG_ID (optional, external security group for the sqs register key vpc)
// JETS_STACK_ID (optional, stack id, default: JetstoreOneStack)
// JETS_STACK_SUFFIX (optional, component suffix (when JETS_STACK_ID is not part of component id), default no suffix)
// JETS_STACK_TAGS_JSON (optional, stack-level tags name/value as json)
// JETS_TAG_NAME_DESCRIPTION (optional, resource-level tag name for description of the resource)
// JETS_TAG_NAME_OWNER (optional, stack-level tag name for owner)
// JETS_TAG_NAME_PHI (optional, resource-level tag name for indicating if resource contains PHI data, value true/false)
// JETS_TAG_NAME_PII (optional, resource-level tag name for indicating if resource contains PII data, value true/false)
// JETS_TAG_NAME_PROD (optional, stack-level tag name for prod indicator)
// JETS_TAG_VALUE_OWNER (optional, stack-level tag value for owner)
// JETS_TAG_VALUE_PROD (optional, stack-level tag value for indicating it's a production env)
// JETS_UI_PORT (defaults 8080)
// JETS_UI_HEALTH_CHECK_GRACE_PERIOD_SEC (optional, default CDK's 60) seconds the UI service ignores
// load balancer health checks after a task starts. Set it above the slowest apiserver start-up
// (migrations, then the workspace compile when overrides apply), or the deployment circuit
// breaker rolls back a start-up that was only slow. Synth fails on a value that is not a
// non-negative integer.
// JETS_VPC_ID (optional, use existing vpc by id, must be in the same region as AWS_REGION)
// when JETS_VPC_ID is set the following env vars must be set as well:
//   - JETS_VPC_ID
//   - JETS_VPC_ENDPOINTS_SG_ID
//   - JETS_API_GATEWAY_VPC_ENDPOINT_ID (needed when using the api gateway)
//
// and the following env vars are ignored:
//   - JETS_NBR_NAT_GATEWAY
//   - JETS_VPC_INTERNET_GATEWAY
//   - JETS_VPC_CIDR
//   - AWS_PREFIX_LIST_ROUTE53_HEALTH_CHECK
//   - AWS_PREFIX_LIST_S3
//
// JETS_VPC_ENDPOINTS_SG_ID (optional, security group id to use for ecs tasks, required if JETS_VPC_ID is set)
// JETS_VPC_ENDPOINTS_EXCLUDE (optional, ignored when JETS_VPC_ID is set) comma separated list of
// interface endpoints not to create, by service short name (the <name> in com.amazonaws.<region>.<name>):
// ecr.dkr, ecr.api, config, kms, sns, sqs, ecs-agent, ecs-telemetry, ecs, lambda, secretsmanager,
// git-codecommit, sync-states, states, logs, monitoring, events. The api gateway endpoint
// (execute-api) cannot be excluded. Default creates them all. Workloads in the isolated subnets
// have no NAT route, so ecr.dkr, ecr.api, secretsmanager, states and logs must stay.
// JETS_API_GATEWAY_VPC_ENDPOINT_ID (optional, API gateway VPC endpoint id, required if JETS_VPC_ID is set)
// JETS_API_GATEWAY_CODECOMMIT_REPO_ARN (optional, API gateway codecommit repo arn, required for lmm endpoint)
// JETS_API_GATEWAY_LAMBDA_ASSUME_ROLE_ARN (optional, API gateway lambda assume role arn, required for cross account access)
// JETS_VPC_CIDR VPC cidr block, default 10.10.0.0/16
// JETS_VPC_INTERNET_GATEWAY (optional, default to false), set to true to create VPC with internet gateway, if false JETS_NBR_NAT_GATEWAY is set to 0
// JETS_DB_VERSION (optional, default 15.10) Aurora PostgreSQL engine version, major.minor (14.5, 15.10, 16.4, ...), the minimum the
// cluster declares: when the deployed cluster runs a higher version (Aurora upgrades minor versions on its own), that version is
// declared instead, read at synth with rds:DescribeDBClusters. Raise it to upgrade the cluster, minor or major.
// JETS_DB_MAINTENANCE_WINDOW (optional) weekly window for the database's maintenance (minor version and platform upgrades),
// ddd:hh24:mi-ddd:hh24:mi in UTC, at least 30 minutes, such as sun:07:00-sun:07:30; unset leaves the window RDS assigned
// JETS_DB_POOL_SIZE (optional, read by cpipes_native_server in the compute pipes ecs task, default 3, never less than 3)
// CPIPES_DB_POOL_SIZE (optional, default is 3, used for cpipes node, may run jetrules as cpipes operator)
// JETS_PIPELINE_THROTTLING_JSON json configuration ThrottlingSpec
// RETENTION_DAYS site global rentention days, delete sessions if > 0; with DOMAIN_TABLES_RETENTION_DAYS and AGENT_AUDIT_RETENTION_DAYS, also given to the apiserver for the Session Registry's Preview Purge (stack/purge_settings.go)
// PURGE_DATA_SCHEDULED_HOUR_UTC hour of day to run purge_data, default 7 UTC
// PURGE_DRY_RUN the purge lambda deletes only when exactly "false"; unset or anything else is a dry run
// DOMAIN_TABLES_RETENTION_DAYS (optional) days a session's rows in the domain tables and process_errors are kept, the session itself kept to RETENTION_DAYS; unset, RETENTION_DAYS; capped to it
// JETS_AGENTIC_DETECT_HOUR_UTC (optional) hour of day, 0 to 23 UTC, to run the agentic detection task (anomaly_detect, feed_detect, then shadow_triage); unset builds neither the task nor its schedule
// TASK_MAX_CONCURRENCY (defaults to 1)
// JETS_DEFAULT_ERROR_REPORTING (optional, defaults to on) false/off/0/no stops giving operators that name no error_channel a default one writing to jetsapi.process_errors; read by the two cpipes starter lambdas only
// JETS_DEFAULT_ERROR_MAX_COUNT (optional) max_error_count written onto the operators that get a default error channel, bounding what the default costs without turning it off; unset leaves each operator its own (20, or 50 for infer)
// WORKSPACE (required, indicate active workspace)
// WORKSPACE_BRANCH to indicate the active workspace
// WORKSPACE_URI (optional, if set it will lock the workspace uri and will not take the ui value)
// WORKSPACES_HOME  this is taken from container env (dockerfile) or hardcoded in lambda definition
// WORKSPACE_FILE_KEY_LABEL_RE (optional) regex to extract label from file_key in UI
// === New Entries for Infer Task ===
// BUILD_INFER_SERVICE (optional) set to TRUE to build the infer state machine, default FALSE
// JETS_INFER_PORT (optional) port for infer server, default 11434
// INFER_AMI_NAME (optional) escape hatch to pin a custom AMI; when unset the stock ECS
// GPU-optimized Amazon Linux 2023 AMI is used (NVIDIA driver + ECS agent preinstalled)
// INFER_AMI_OWNER (optional) owner of the custom AMI, default "self"; ignored unless INFER_AMI_NAME is set
// INFER_AMI_ROOT_DEVICE (optional) root device name of the custom AMI, default "/dev/xvda"
// INFER_ECR_REPO_ARN (required when BUILD_INFER_SERVICE) ECR repo holding the infer image
// INFER_IMAGE_TAG (required when BUILD_INFER_SERVICE) tag of the infer image
// INFER_MEM_LIMIT_MB (optional) memory limit in MB for infer task, default 1024 * 51 = 51 GB (80% of g6e.2xlarge's 64 GiB)
// INFER_DESIRED_COUNT (optional) desired task count for the infer service. Leave unset: a
// deploy then creates a new infer service stopped and leaves an existing one as it is
// (stack.InferDesiredCount reads the deployed stack to tell which)
// INFER_EC2_INSTANCE_TYPE (optional) EC2 instance type for infer task, default g6e.2xlarge
// INFER_ROOT_VOLUME_GB (optional) size of the infer instance root volume in GB, default 50
// OLLAMA_NUM_PARALLEL, OLLAMA_MAX_LOADED_MODELS, OLLAMA_KEEP_ALIVE, OLLAMA_CONTEXT_LENGTH
// (optional) Ollama tuning passed through to the infer container, defaults 4 / 1 / 30m / 32768
// (see docs/src/content/docs/install/planning/infer-server-memory.md before changing the last two — they are GPU-memory bound)
// INFER_BACKEND (optional) which model server the infer service runs, "ollama" (default) or
// "vllm". It must agree with the image INFER_IMAGE_TAG names — Dockerfile.infer_service builds
// the first, Dockerfile.infer_service_vllm the second — and nothing checks that it does.
// It decides two things and nothing else: the container's environment block and the load
// balancer's health-check path. The service, the ASG, the capacity provider, the target group,
// port 11434 and JETS_INFER_URL are the same either way, so switching arms is a task-definition
// revision rather than a second deployment
// JETS_INFER_MODEL (required when INFER_BACKEND=vllm) the model vLLM serves. Required because
// vLLM binds one model at startup where Ollama pulls one per request; changing it is a
// task-definition revision
// JETS_INFER_SERVED_MODEL_NAME, JETS_VLLM_MAX_MODEL_LEN, JETS_VLLM_MAX_NUM_SEQS,
// JETS_VLLM_GPU_MEMORY_UTILIZATION, JETS_VLLM_EXTRA_ARGS (optional, vllm only) passed through to
// the infer container and turned into `vllm serve` arguments by cbooter. **No defaults**, and
// deliberately: the OLLAMA_* figures above were measured on this hardware and the vLLM
// equivalents have not been, so an unset variable means vLLM's own default rather than a number
// invented here. The middle two are the pair that divides VRAM, as OLLAMA_CONTEXT_LENGTH and
// OLLAMA_NUM_PARALLEL are
//XXX JETS_INFER_SSH_KEY_NAME (optional) name of the keypair to use for infer ec2 instance, default none (*for debugging only*)

func main() {
	defer jsii.Close()
	var err error
	log.Println("Got following env var")
	log.Println("env ACTIVE_WORKSPACE_URI:", os.Getenv("ACTIVE_WORKSPACE_URI"))
	log.Println("env AWS_ACCOUNT:", os.Getenv("AWS_ACCOUNT"))
	log.Println("env AWS_PREFIX_LIST_ROUTE53_HEALTH_CHECK:", os.Getenv("AWS_PREFIX_LIST_ROUTE53_HEALTH_CHECK"))
	log.Println("env AWS_PREFIX_LIST_S3:", os.Getenv("AWS_PREFIX_LIST_S3"))
	log.Println("env AWS_REGION:", os.Getenv("AWS_REGION"))
	log.Println("env BASTION_HOST_KEYPAIR_NAME:", os.Getenv("BASTION_HOST_KEYPAIR_NAME"))
	log.Println("env ENVIRONMENT:", os.Getenv("ENVIRONMENT"))
	log.Println("env JETS_ADMIN_EMAIL:", os.Getenv("JETS_ADMIN_EMAIL"))
	log.Println("env JETS_BUCKET_NAME:", os.Getenv("JETS_BUCKET_NAME"))
	log.Println("env JETS_S3_LIFECYCLE_JSON:", os.Getenv("JETS_S3_LIFECYCLE_JSON"))
	log.Println("env JETS_CERT_ARN:", os.Getenv("JETS_CERT_ARN"))
	log.Println("env JETS_CPIPES_TASK_CPU:", os.Getenv("JETS_CPIPES_TASK_CPU"))
	log.Println("env JETS_CPIPES_TASK_MEM_LIMIT_MB:", os.Getenv("JETS_CPIPES_TASK_MEM_LIMIT_MB"))
	log.Println("env JETS_CPIPES_LAMBDA_MEM_LIMIT_MB:", os.Getenv("JETS_CPIPES_LAMBDA_MEM_LIMIT_MB"))
	log.Println("env JETS_CPIPES_NODE_LAMBDA_ENTRY:", os.Getenv("JETS_CPIPES_NODE_LAMBDA_ENTRY"))
	log.Println("env JETS_CPIPES_SM_TIMEOUT_MIN:", os.Getenv("JETS_CPIPES_SM_TIMEOUT_MIN"))
	log.Println("env JETS_TEMP_DATA:", os.Getenv("JETS_TEMP_DATA"))
	log.Println("env TMPDIR:", os.Getenv("TMPDIR"))
	log.Println("env CPIPES_STATUS_NOTIFICATION_ENDPOINT:", os.Getenv("CPIPES_STATUS_NOTIFICATION_ENDPOINT"))
	log.Println("env CPIPES_STATUS_NOTIFICATION_ENDPOINT_JSON:", os.Getenv("CPIPES_STATUS_NOTIFICATION_ENDPOINT_JSON"))
	log.Println("env CPIPES_START_NOTIFICATION_JSON:", os.Getenv("CPIPES_START_NOTIFICATION_JSON"))
	log.Println("env CPIPES_COMPLETED_NOTIFICATION_JSON:", os.Getenv("CPIPES_COMPLETED_NOTIFICATION_JSON"))
	log.Println("env CPIPES_FAILED_NOTIFICATION_JSON:", os.Getenv("CPIPES_FAILED_NOTIFICATION_JSON"))
	log.Println("env JETS_CPU_UTILIZATION_ALARM_THRESHOLD:", os.Getenv("JETS_CPU_UTILIZATION_ALARM_THRESHOLD"))
	log.Println("env JETS_CUSTOM_BUTTONS_CONFIG_JSON:", os.Getenv("JETS_CUSTOM_BUTTONS_CONFIG_JSON"))
	log.Println("env JETS_DB_MAX_CAPACITY:", os.Getenv("JETS_DB_MAX_CAPACITY"))
	log.Println("env JETS_DB_MIN_CAPACITY:", os.Getenv("JETS_DB_MIN_CAPACITY"))
	log.Println("env JETS_DB_VERSION:", os.Getenv("JETS_DB_VERSION"))
	log.Println("env JETS_DB_MAINTENANCE_WINDOW:", os.Getenv("JETS_DB_MAINTENANCE_WINDOW"))
	log.Println("env JETS_DB_POOL_SIZE:", os.Getenv("JETS_DB_POOL_SIZE"))
	log.Println("env CPIPES_DB_POOL_SIZE:", os.Getenv("CPIPES_DB_POOL_SIZE"))
	log.Println("env JETS_DOMAIN_KEY_HASH_ALGO:", os.Getenv("JETS_DOMAIN_KEY_HASH_ALGO"))
	log.Println("env JETS_DOMAIN_KEY_HASH_SEED:", os.Getenv("JETS_DOMAIN_KEY_HASH_SEED"))
	log.Println("env JETS_DOMAIN_KEY_SEPARATOR:", os.Getenv("JETS_DOMAIN_KEY_SEPARATOR"))
	log.Println("env JETS_USERFLOW_STRICT_REACHABILITY:", os.Getenv("JETS_USERFLOW_STRICT_REACHABILITY"))
	log.Println("env JETS_ECR_REPO_ARN:", os.Getenv("JETS_ECR_REPO_ARN"))
	log.Println("env CPIPES_ECR_REPO_ARN:", os.Getenv("CPIPES_ECR_REPO_ARN"))
	log.Println("env CPIPES_LAMBDA_ECR_REPO_ARN:", os.Getenv("CPIPES_LAMBDA_ECR_REPO_ARN"))
	log.Println("env JETS_ELB_INTERNET_FACING:", os.Getenv("JETS_ELB_INTERNET_FACING"))
	log.Println("env JETS_ELB_MODE:", os.Getenv("JETS_ELB_MODE"))
	log.Println("env JETS_ELB_NO_ALL_INCOMING:", os.Getenv("JETS_ELB_NO_ALL_INCOMING"))
	log.Println("env JETS_GIT_ACCESS:", os.Getenv("JETS_GIT_ACCESS"))
	log.Println("env GITHUB_TOKEN is set:", os.Getenv("GITHUB_TOKEN") != "")
	log.Println("**** env JETS_IMAGE_TAG:", os.Getenv("JETS_IMAGE_TAG"))
	log.Println("env CPIPES_IMAGE_TAG:", os.Getenv("CPIPES_IMAGE_TAG"))
	log.Println("env DEPLOY_CPIPES_NATIVE:", os.Getenv("DEPLOY_CPIPES_NATIVE"))
	log.Println("env DEPLOY_CPIPES_PYTHON:", os.Getenv("DEPLOY_CPIPES_PYTHON"))
	log.Println("env CPIPES_PYTHON_LAMBDA_ECR_REPO_ARN:", os.Getenv("CPIPES_PYTHON_LAMBDA_ECR_REPO_ARN"))
	log.Println("env CPIPES_PYTHON_LAMBDA_IMAGE_TAG:", os.Getenv("CPIPES_PYTHON_LAMBDA_IMAGE_TAG"))
	log.Println("env JETS_NBR_NAT_GATEWAY:", os.Getenv("JETS_NBR_NAT_GATEWAY"))
	log.Println("env JETS_NO_GIT_ACCESS:", os.Getenv("JETS_NO_GIT_ACCESS"))
	log.Println("env JETS_IDE_CODE_GUARD:", os.Getenv("JETS_IDE_CODE_GUARD"))
	log.Println("env JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY:", os.Getenv("JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY"))
	log.Println("env JETS_SKIP_REPORTS_SM:", os.Getenv("JETS_SKIP_REPORTS_SM"))
	log.Println("env JETS_REGISTER_KEY_LAMBDA_ENTRY:", os.Getenv("JETS_REGISTER_KEY_LAMBDA_ENTRY"))
	log.Println("env JETS_s3_INPUT_PREFIX:", os.Getenv("JETS_s3_INPUT_PREFIX"))
	log.Println("env JETS_s3_OUTPUT_PREFIX:", os.Getenv("JETS_s3_OUTPUT_PREFIX"))
	log.Println("env JETS_s3_STAGE_PREFIX:", os.Getenv("JETS_s3_STAGE_PREFIX"))
	log.Println("env JETS_s3_SCHEMA_TRIGGERS:", os.Getenv("JETS_s3_SCHEMA_TRIGGERS"))
	log.Println("env JETS_s3_RUN_MANIFEST_PREFIX:", os.Getenv("JETS_s3_RUN_MANIFEST_PREFIX"))
	log.Println("env JETS_S3_KMS_KEY_ARN:", os.Getenv("JETS_S3_KMS_KEY_ARN"))
	log.Println("env JETS_SENTINEL_FILE_NAME:", os.Getenv("JETS_SENTINEL_FILE_NAME"))
	log.Println("env JETS_EDI_LAYOUTS_DIR:", os.Getenv("JETS_EDI_LAYOUTS_DIR"))
	log.Println("env JETS_s3_EDI_PREFIX:", os.Getenv("JETS_s3_EDI_PREFIX"))
	log.Println("env JETS_s3_EDI_ERROR_PREFIX:", os.Getenv("JETS_s3_EDI_ERROR_PREFIX"))
	log.Println("env JETS_EDI_MAX_FILE_MB:", os.Getenv("JETS_EDI_MAX_FILE_MB"))
	log.Println("env JETS_SNS_ALARM_TOPIC_ARN:", os.Getenv("JETS_SNS_ALARM_TOPIC_ARN"))
	log.Println("env JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY:", os.Getenv("JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY"))
	log.Println("env JETS_API_GATEWAY_LAMBDA_ENTRY:", os.Getenv("JETS_API_GATEWAY_LAMBDA_ENTRY"))
	log.Println("env JETS_API_GATEWAY_EXTERNAL_ROLES_ARN:", os.Getenv("JETS_API_GATEWAY_EXTERNAL_ROLES_ARN"))
	log.Println("env JETS_API_GATEWAY_RESOURCE_POLICY_JSON:", os.Getenv("JETS_API_GATEWAY_RESOURCE_POLICY_JSON"))
	log.Println("env JETS_API_GATEWAY_EXEC_ROLE_NAME:", os.Getenv("JETS_API_GATEWAY_EXEC_ROLE_NAME"))
	log.Println("env JETS_API_GATEWAY_DEPLOY_TEST_LAMBDA:", os.Getenv("JETS_API_GATEWAY_DEPLOY_TEST_LAMBDA"))
	log.Println("env JETS_SQS_REGISTER_KEY_VPC_ID:", os.Getenv("JETS_SQS_REGISTER_KEY_VPC_ID"))
	log.Println("env JETS_SQS_REGISTER_KEY_SG_ID:", os.Getenv("JETS_SQS_REGISTER_KEY_SG_ID"))
	log.Println("env JETS_STACK_ID:", os.Getenv("JETS_STACK_ID"))
	log.Println("env JETS_STACK_SUFFIX:", os.Getenv("JETS_STACK_SUFFIX"))
	log.Println("env JETS_STACK_TAGS_JSON:", os.Getenv("JETS_STACK_TAGS_JSON"))
	log.Println("env JETS_TAG_NAME_DESCRIPTION:", os.Getenv("JETS_TAG_NAME_DESCRIPTION"))
	log.Println("env JETS_TAG_NAME_OWNER:", os.Getenv("JETS_TAG_NAME_OWNER"))
	log.Println("env JETS_TAG_NAME_PHI:", os.Getenv("JETS_TAG_NAME_PHI"))
	log.Println("env JETS_TAG_NAME_PII:", os.Getenv("JETS_TAG_NAME_PII"))
	log.Println("env JETS_TAG_NAME_PROD:", os.Getenv("JETS_TAG_NAME_PROD"))
	log.Println("env JETS_TAG_VALUE_OWNER:", os.Getenv("JETS_TAG_VALUE_OWNER"))
	log.Println("env JETS_TAG_VALUE_PROD:", os.Getenv("JETS_TAG_VALUE_PROD"))
	log.Println("env JETS_UI_PORT:", os.Getenv("JETS_UI_PORT"))
	log.Println("env JETS_UI_HEALTH_CHECK_GRACE_PERIOD_SEC:", os.Getenv("JETS_UI_HEALTH_CHECK_GRACE_PERIOD_SEC"))
	log.Println("env JETS_VPC_CIDR:", os.Getenv("JETS_VPC_CIDR"))
	log.Println("env JETS_VPC_ID:", os.Getenv("JETS_VPC_ID"))
	log.Println("env JETS_VPC_ENDPOINTS_SG_ID:", os.Getenv("JETS_VPC_ENDPOINTS_SG_ID"))
	log.Println("env JETS_VPC_ENDPOINTS_EXCLUDE:", os.Getenv("JETS_VPC_ENDPOINTS_EXCLUDE"))
	log.Println("env JETS_API_GATEWAY_VPC_ENDPOINT_ID:", os.Getenv("JETS_API_GATEWAY_VPC_ENDPOINT_ID"))
	log.Println("env JETS_API_GATEWAY_CODECOMMIT_REPO_ARN:", os.Getenv("JETS_API_GATEWAY_CODECOMMIT_REPO_ARN"))
	log.Println("env JETS_API_GATEWAY_LAMBDA_ASSUME_ROLE_ARN:", os.Getenv("JETS_API_GATEWAY_LAMBDA_ASSUME_ROLE_ARN"))
	log.Println("env JETS_VPC_INTERNET_GATEWAY:", os.Getenv("JETS_VPC_INTERNET_GATEWAY"))
	log.Println("env JETS_PIPELINE_THROTTLING_JSON:", os.Getenv("JETS_PIPELINE_THROTTLING_JSON"))
	log.Println("env RETENTION_DAYS:", os.Getenv("RETENTION_DAYS"))
	log.Println("env PURGE_DRY_RUN:", os.Getenv("PURGE_DRY_RUN"))
	log.Println("env DOMAIN_TABLES_RETENTION_DAYS:", os.Getenv("DOMAIN_TABLES_RETENTION_DAYS"))
	log.Println("env PURGE_DATA_SCHEDULED_HOUR_UTC:", os.Getenv("PURGE_DATA_SCHEDULED_HOUR_UTC"))
	log.Println("env JETS_AGENTIC_DETECT_HOUR_UTC:", os.Getenv("JETS_AGENTIC_DETECT_HOUR_UTC"))
	for _, name := range append(hubtransport.HubSettingNames(), hubtransport.SpokeSettingNames()...) {
		log.Println("env "+name+":", os.Getenv(name))
	}
	log.Println("env TASK_MAX_CONCURRENCY:", os.Getenv("TASK_MAX_CONCURRENCY"))
	log.Println("env JETS_DEFAULT_ERROR_REPORTING:", os.Getenv("JETS_DEFAULT_ERROR_REPORTING"))
	log.Println("env JETS_DEFAULT_ERROR_MAX_COUNT:", os.Getenv("JETS_DEFAULT_ERROR_MAX_COUNT"))
	log.Println("env WORKSPACE_BRANCH:", os.Getenv("WORKSPACE_BRANCH"))
	log.Println("env WORKSPACE_FILE_KEY_LABEL_RE:", os.Getenv("WORKSPACE_FILE_KEY_LABEL_RE"))
	log.Println("env WORKSPACE_URI:", os.Getenv("WORKSPACE_URI"))
	log.Println("env WORKSPACE:", os.Getenv("WORKSPACE"))
	// WORKSPACES_HOME is taken from the container env var
	log.Println("env EXTERNAL_BUCKETS:", os.Getenv("EXTERNAL_BUCKETS"))
	log.Println("env EXTERNAL_S3_KMS_KEY_ARN:", os.Getenv("EXTERNAL_S3_KMS_KEY_ARN"))
	log.Println("env EXTERNAL_SQS_ARN:", os.Getenv("EXTERNAL_SQS_ARN"))
	log.Println("env JETS_PIVOT_YEAR_TIME_PARSING:", os.Getenv("JETS_PIVOT_YEAR_TIME_PARSING"))
	// Infer Task env vars
	log.Println("env BUILD_INFER_SERVICE:", os.Getenv("BUILD_INFER_SERVICE"))
	log.Println("env JETS_INFER_PORT:", os.Getenv("JETS_INFER_PORT"))
	log.Println("env INFER_AMI_NAME:", os.Getenv("INFER_AMI_NAME"))
	log.Println("env INFER_AMI_OWNER:", os.Getenv("INFER_AMI_OWNER"))
	log.Println("env INFER_AMI_ROOT_DEVICE:", os.Getenv("INFER_AMI_ROOT_DEVICE"))
	log.Println("env INFER_ECR_REPO_ARN:", os.Getenv("INFER_ECR_REPO_ARN"))
	log.Println("env INFER_IMAGE_TAG:", os.Getenv("INFER_IMAGE_TAG"))
	log.Println("env INFER_MEM_LIMIT_MB:", os.Getenv("INFER_MEM_LIMIT_MB"))
	log.Println("env INFER_EC2_INSTANCE_TYPE:", os.Getenv("INFER_EC2_INSTANCE_TYPE"))
	log.Println("env INFER_ROOT_VOLUME_GB:", os.Getenv("INFER_ROOT_VOLUME_GB"))
	log.Println("env INFER_BACKEND:", os.Getenv("INFER_BACKEND"))
	log.Println("env JETS_INFER_MODEL:", os.Getenv("JETS_INFER_MODEL"))
	log.Println("env JETS_INFER_SERVED_MODEL_NAME:", os.Getenv("JETS_INFER_SERVED_MODEL_NAME"))
	log.Println("env JETS_VLLM_MAX_MODEL_LEN:", os.Getenv("JETS_VLLM_MAX_MODEL_LEN"))
	log.Println("env JETS_VLLM_MAX_NUM_SEQS:", os.Getenv("JETS_VLLM_MAX_NUM_SEQS"))
	log.Println("env JETS_VLLM_GPU_MEMORY_UTILIZATION:", os.Getenv("JETS_VLLM_GPU_MEMORY_UTILIZATION"))
	log.Println("env JETS_VLLM_EXTRA_ARGS:", os.Getenv("JETS_VLLM_EXTRA_ARGS"))
	// log.Println("env JETS_INFER_SSH_KEY_NAME:", os.Getenv("JETS_INFER_SSH_KEY_NAME"))

	// Verify that we have all the required env variables
	hasErr := false
	var errMsg []string
	if os.Getenv("AWS_ACCOUNT") == "" || os.Getenv("AWS_REGION") == "" {
		hasErr = true
		errMsg = append(errMsg, "Env variables 'AWS_ACCOUNT' and 'AWS_REGION' are required.")
	}
	if os.Getenv("AWS_PREFIX_LIST_ROUTE53_HEALTH_CHECK") == "" || os.Getenv("AWS_PREFIX_LIST_S3") == "" {
		hasErr = true
		errMsg = append(errMsg, "Env variables 'AWS_PREFIX_LIST_ROUTE53_HEALTH_CHECK' and 'AWS_PREFIX_LIST_S3' are required.")
	}
	if os.Getenv("JETS_ELB_MODE") == "public" && os.Getenv("JETS_CERT_ARN") == "" {
		hasErr = true
		errMsg = append(errMsg, "Env variable 'JETS_CERT_ARN' is required when 'JETS_ELB_MODE'==public.")
	}
	if os.Getenv("JETS_ELB_MODE") == "public" && os.Getenv("JETS_ELB_INTERNET_FACING") == "" {
		hasErr = true
		errMsg = append(errMsg, "Env variable 'JETS_ELB_INTERNET_FACING' is required when 'JETS_ELB_MODE'==public.")
	}
	if os.Getenv("JETS_ELB_INTERNET_FACING") != "" {
		if os.Getenv("JETS_ELB_INTERNET_FACING") != "true" && os.Getenv("JETS_ELB_INTERNET_FACING") != "false" {
			hasErr = true
			errMsg = append(errMsg, "Env variable 'JETS_ELB_INTERNET_FACING' must have value 'true' or 'false' (no quotes)")
		}
	}
	if os.Getenv("JETS_s3_INPUT_PREFIX") == "" || os.Getenv("JETS_s3_OUTPUT_PREFIX") == "" {
		hasErr = true
		errMsg = append(errMsg, "Env variables 'JETS_s3_INPUT_PREFIX' and 'JETS_s3_OUTPUT_PREFIX' are required.")
	} else if err := jetstorestack.CheckRunManifestPrefix(jetstorestack.GetS3RunManifestPrefix(), map[string]string{
		"JETS_s3_INPUT_PREFIX":    os.Getenv("JETS_s3_INPUT_PREFIX"),
		"JETS_s3_STAGE_PREFIX":    jetstorestack.GetS3StagePrefix(),
		"JETS_s3_SCHEMA_TRIGGERS": jetstorestack.GetS3SchemaTriggersPrefix(),
	}); err != nil {
		hasErr = true
		errMsg = append(errMsg, err.Error())
	}
	if os.Getenv("WORKSPACES_HOME") == "" || os.Getenv("WORKSPACE") == "" || os.Getenv("WORKSPACE_BRANCH") == "" {
		hasErr = true
		errMsg = append(errMsg, "Env variables 'WORKSPACES_HOME', 'WORKSPACE' and 'WORKSPACE_BRANCH' are required.")
	}
	if os.Getenv("JETS_ECR_REPO_ARN") == "" || os.Getenv("JETS_IMAGE_TAG") == "" {
		hasErr = true
		errMsg = append(errMsg, "Env variables 'JETS_ECR_REPO_ARN' and 'JETS_IMAGE_TAG' are required.")
		errMsg = append(errMsg, "Env variables 'JETS_ECR_REPO_ARN' is the jetstore image with the workspace.")
	}
	// A warning rather than an error: the value only decorates the UI, and the apiserver
	// already serves no buttons for a value it cannot parse. Saying so here is what lets the
	// operator find out at synth rather than by the button not appearing after a deploy.
	if v := os.Getenv("JETS_CUSTOM_BUTTONS_CONFIG_JSON"); v != "" && !json.Valid([]byte(v)) {
		log.Println("Warning: env var JETS_CUSTOM_BUTTONS_CONFIG_JSON is not valid JSON; it is passed to the UI service unchanged and the apiserver will serve no custom buttons")
	}
	if _, err := jetstorestack.ExternalBucketNames(os.Getenv("EXTERNAL_BUCKETS")); err != nil {
		hasErr = true
		errMsg = append(errMsg, err.Error())
	}
	if _, err := jetstorestack.S3LifecycleRulesFromEnv(); err != nil {
		hasErr = true
		errMsg = append(errMsg, err.Error())
	}
	if os.Getenv("JETS_DOMAIN_KEY_HASH_ALGO") == "" && os.Getenv("JETS_DOMAIN_KEY_HASH_SEED") == "" {
		log.Println("Warning: env var JETS_DOMAIN_KEY_HASH_ALGO and JETS_DOMAIN_KEY_HASH_SEED not provided, no hashing of the domain keys will be applied")
	}
	dBMinCapacity := 0.5
	if os.Getenv("JETS_DB_MIN_CAPACITY") != "" {
		var err error
		dBMinCapacity, err = strconv.ParseFloat(os.Getenv("JETS_DB_MIN_CAPACITY"), 64)
		if err != nil {
			hasErr = true
			errMsg = append(errMsg, fmt.Sprintf("Invalid value for JETS_DB_MIN_CAPACITY: %s", os.Getenv("JETS_DB_MIN_CAPACITY")))
		}
	}
	dBMaxCapacity := 6.0
	if os.Getenv("JETS_DB_MAX_CAPACITY") != "" {
		dBMaxCapacity, err = strconv.ParseFloat(os.Getenv("JETS_DB_MAX_CAPACITY"), 64)
		if err != nil {
			hasErr = true
			errMsg = append(errMsg, fmt.Sprintf("Invalid value for JETS_DB_MAX_CAPACITY: %s", os.Getenv("JETS_DB_MAX_CAPACITY")))
		}
	}
	if _, err := jetstorestack.ParseDbVersion(cmp.Or(os.Getenv("JETS_DB_VERSION"), jetstorestack.DefaultDbVersion)); err != nil {
		hasErr = true
		errMsg = append(errMsg, fmt.Sprintf("Invalid value for JETS_DB_VERSION: %v", err))
	}
	if w := os.Getenv("JETS_DB_MAINTENANCE_WINDOW"); w != "" {
		if err := jetstorestack.ValidateMaintenanceWindow(w); err != nil {
			hasErr = true
			errMsg = append(errMsg, err.Error())
		}
	}
	// 60 when unset: the alarm was the literal 60 before it read this variable.
	CpuUtilizationAlarmThreshold := 60.0
	if os.Getenv("JETS_CPU_UTILIZATION_ALARM_THRESHOLD") != "" {
		CpuUtilizationAlarmThreshold, err = strconv.ParseFloat(os.Getenv("JETS_CPU_UTILIZATION_ALARM_THRESHOLD"), 64)
		if err != nil {
			hasErr = true
			errMsg = append(errMsg, fmt.Sprintf("Invalid value for JETS_CPU_UTILIZATION_ALARM_THRESHOLD: %s", os.Getenv("JETS_CPU_UTILIZATION_ALARM_THRESHOLD")))
		}
	}
	if hasErr {
		for _, msg := range errMsg {
			log.Println("**", msg)
		}
		log.Panic("Terminated due to missing or invalid env variables")
	}
	if os.Getenv("JETS_STACK_ID") == "" && os.Getenv("JETS_STACK_SUFFIX") != "" {
		log.Println("Warning: only one of env var JETS_STACK_ID and JETS_STACK_SUFFIX is provided, expecting both to be provided or none")
	}
	if os.Getenv("JETS_STACK_ID") != "" && os.Getenv("JETS_STACK_SUFFIX") == "" {
		log.Println("Warning: only one of env var JETS_STACK_ID and JETS_STACK_SUFFIX is provided, expecting both to be provided or none")
	}

	app := awscdk.NewApp(nil)

	// Resource-level tag names
	if os.Getenv("JETS_TAG_NAME_PHI") != "" {
		phiTagName = jsii.String(os.Getenv("JETS_TAG_NAME_PHI"))
	}
	if os.Getenv("JETS_TAG_NAME_PII") != "" {
		piiTagName = jsii.String(os.Getenv("JETS_TAG_NAME_PII"))
	}
	if os.Getenv("JETS_TAG_NAME_DESCRIPTION") != "" {
		descriptionTagName = jsii.String(os.Getenv("JETS_TAG_NAME_DESCRIPTION"))
	}
	// Set stack-level tags
	stackDescription := jsii.String("JetStore Platform for Data Onboarding and Clinical Rules Execution")
	if os.Getenv("JETS_TAG_NAME_OWNER") != "" && os.Getenv("JETS_TAG_VALUE_OWNER") != "" {
		awscdk.Tags_Of(app).Add(jsii.String(os.Getenv("JETS_TAG_NAME_OWNER")), jsii.String(os.Getenv("JETS_TAG_VALUE_OWNER")), nil)
	}
	if os.Getenv("JETS_TAG_NAME_PROD") != "" && os.Getenv("JETS_TAG_VALUE_PROD") != "" {
		awscdk.Tags_Of(app).Add(jsii.String(os.Getenv("JETS_TAG_NAME_PROD")), jsii.String(os.Getenv("JETS_TAG_VALUE_PROD")), nil)
	}
	// Set custom tags from JETS_STACK_TAGS_JSON
	if os.Getenv("JETS_STACK_TAGS_JSON") != "" {
		var tags map[string]string
		err := json.Unmarshal([]byte(os.Getenv("JETS_STACK_TAGS_JSON")), &tags)
		if err != nil {
			log.Panic("** Invalid JSON in JETS_STACK_TAGS_JSON:", err)
		}
		for k, v := range tags {
			awscdk.Tags_Of(app).Add(jsii.String(k), jsii.String(v), nil)
		}
	}
	stackId := "JetstoreOneStack"
	if os.Getenv("JETS_STACK_ID") != "" {
		stackId = os.Getenv("JETS_STACK_ID")
	}
	// The database engine version: JETS_DB_VERSION, or the deployed cluster's when higher.
	// Not reading the cluster is a warning: the deployment then declares JETS_DB_VERSION, as it
	// did before the lookup, and CloudFormation refuses it if the cluster is already past it.
	dbClusterId := (&jetstorestack.JetstoreOneStackProps{StackSuffix: os.Getenv("JETS_STACK_SUFFIX")}).MkId(jetstorestack.DbClusterName)
	currentDbVersion, err := jetstorestack.LookupDbEngineVersion(os.Getenv("AWS_REGION"), *dbClusterId)
	if err != nil {
		log.Printf("Warning: could not read the engine version of database cluster %s, declaring JETS_DB_VERSION: %v", *dbClusterId, err)
	} else if currentDbVersion == "" {
		log.Printf("Database cluster %s not found, a new cluster is created", *dbClusterId)
	} else {
		log.Printf("Database cluster %s runs engine version %s", *dbClusterId, currentDbVersion)
	}
	dbEngineVersion, dbMsg, err := jetstorestack.ResolveDbVersion(os.Getenv("JETS_DB_VERSION"), currentDbVersion)
	if err != nil {
		log.Panic("** ", err)
	}
	if dbMsg != "" {
		log.Println("Note:", dbMsg)
	}
	log.Println("Database engine version declared:", dbEngineVersion)
	NewJetstoreOneStack(app, stackId, &jetstorestack.JetstoreOneStackProps{
		StackProps: awscdk.StackProps{
			Env:                   env(),
			Description:           stackDescription,
			TerminationProtection: jsii.Bool(true),
		},
		StackId:                      stackId,
		StackSuffix:                  os.Getenv("JETS_STACK_SUFFIX"),
		DbMinCapacity:                &dBMinCapacity,
		DbMaxCapacity:                &dBMaxCapacity,
		DbEngineVersion:              dbEngineVersion,
		DbMaintenanceWindow:          strings.ToLower(os.Getenv("JETS_DB_MAINTENANCE_WINDOW")),
		CpuUtilizationAlarmThreshold: &CpuUtilizationAlarmThreshold,
	})

	app.Synth(nil)
}

// env determines the AWS environment (account+region) in which our stack is to
// be deployed. For more information see: https://docs.aws.amazon.com/cdk/latest/guide/environments.html
func env() *awscdk.Environment {
	// If unspecified, this stack will be "environment-agnostic".
	// Account/Region-dependent features and context lookups will not work, but a
	// single synthesized template can be deployed anywhere.
	//---------------------------------------------------------------------------
	// return nil

	// Uncomment if you know exactly what account and region you want to deploy
	// the stack to. This is the recommendation for production stacks.
	//---------------------------------------------------------------------------
	return &awscdk.Environment{
		Account: jsii.String(os.Getenv("AWS_ACCOUNT")),
		Region:  jsii.String(os.Getenv("AWS_REGION")),
	}

	// Uncomment to specialize this stack for the AWS Account and Region that are
	// implied by the current CLI configuration. This is recommended for dev
	// stacks.
	//---------------------------------------------------------------------------
	// return &awscdk.Environment{
	//  Account: jsii.String(os.Getenv("CDK_DEFAULT_ACCOUNT")),
	//  Region:  jsii.String(os.Getenv("CDK_DEFAULT_REGION")),
	// }
}
