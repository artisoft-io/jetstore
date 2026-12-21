package stack

// Build JetStore One Stack Lambdas

import (
	"fmt"
	"os"

	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsec2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsevents"
	"github.com/aws/aws-cdk-go/awscdk/v2/awseventstargets"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslambda"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslogs"
	awslambdago "github.com/aws/aws-cdk-go/awscdklambdagoalpha/v2"
	constructs "github.com/aws/constructs-go/constructs/v10"
	jsii "github.com/aws/jsii-runtime-go"
)

func (jsComp *JetStoreStackComponents) BuildLambdas(scope constructs.Construct, stack awscdk.Stack, props *JetstoreOneStackProps) {
	// -----------------------------------------------
	// Define the Status Update lambda, used in jsComp.CpipesSM, jsComp.CpipesNativeSM and jsComp.ReportsSM
	// Status Update Lambda Definition
	// --------------------------------------------------------------------------------------------------------------
	// Define the log group
	statusUpdateLambdaLogGroup := awslogs.NewLogGroup(stack, jsii.String("StatusUpdateLambdaLogGroup"), &awslogs.LogGroupProps{
		Retention: awslogs.RetentionDays_THREE_MONTHS,
	})
	// The names of the failed-run metrics it writes, which the pipeline alarms watch
	loaderFailedMetric, serverFailedMetric := props.FailedRunMetricNames()
	// Its own role, holding what it does (status_update_role.go)
	jsComp.StatusUpdateLambdaRole = jsComp.newStatusUpdateLambdaRole(stack)
	// Define the lambda
	jsComp.StatusUpdateLambda = awslambdago.NewGoFunction(stack, jsii.String("StatusUpdateLambda"), &awslambdago.GoFunctionProps{
		Description: jsii.String("Lambda function to update job status with jetstore db"),
		Runtime:     awslambda.Runtime_PROVIDED_AL2023(),
		Entry:       jsii.String("lambdas/status_update"),
		Bundling: &awslambdago.BundlingOptions{
			GoBuildFlags: &[]*string{jsii.String(`-buildvcs=false -ldflags "-s -w"`)},
		},
		Environment: &map[string]*string{
			"JETS_BUCKET":                              jsComp.SourceBucket.BucketName(),
			"JETS_DOMAIN_KEY_HASH_ALGO":                jsii.String(os.Getenv("JETS_DOMAIN_KEY_HASH_ALGO")),
			"JETS_DOMAIN_KEY_HASH_SEED":                jsii.String(os.Getenv("JETS_DOMAIN_KEY_HASH_SEED")),
			"JETS_DSN_SECRET":                          jsComp.RdsSecret.SecretName(),
			"JETS_PIPELINE_HOLD_PARAMETER":             jsii.String(props.PipelineHoldParameterName()),
			"JETS_REGION":                              jsii.String(os.Getenv("AWS_REGION")),
			"JETS_PIVOT_YEAR_TIME_PARSING":             jsii.String(os.Getenv("JETS_PIVOT_YEAR_TIME_PARSING")),
			"JETS_s3_INPUT_PREFIX":                     jsii.String(os.Getenv("JETS_s3_INPUT_PREFIX")),
			"JETS_s3_OUTPUT_PREFIX":                    jsii.String(os.Getenv("JETS_s3_OUTPUT_PREFIX")),
			"JETS_s3_STAGE_PREFIX":                     jsii.String(GetS3StagePrefix()),
			"JETS_s3_RUN_MANIFEST_PREFIX":              jsii.String(GetS3RunManifestPrefix()),
			"JETS_s3_SCHEMA_TRIGGERS":                  jsii.String(GetS3SchemaTriggersPrefix()),
			"JETS_S3_KMS_KEY_ARN":                      jsii.String(os.Getenv("JETS_S3_KMS_KEY_ARN")),
			"JETS_SENTINEL_FILE_NAME":                  jsii.String(os.Getenv("JETS_SENTINEL_FILE_NAME")),
			"JETS_DOMAIN_KEY_SEPARATOR":                jsii.String(os.Getenv("JETS_DOMAIN_KEY_SEPARATOR")),
			"JETS_PIPELINE_THROTTLING_JSON":            jsii.String(os.Getenv("JETS_PIPELINE_THROTTLING_JSON")),
			"JETS_CPIPES_SM_TIMEOUT_MIN":               jsii.String(os.Getenv("JETS_CPIPES_SM_TIMEOUT_MIN")),
			"JETS_CPIPES_SM_ARN":                       jsii.String(jsComp.CpipesSmArn),
			"JETS_CPIPES_NATIVE_SM_ARN":                jsii.String(jsComp.CpipesNativeSmArn),
			"JETS_REPORTS_SM_ARN":                      jsii.String(jsComp.ReportsSmArn),
			"CPIPES_STATUS_NOTIFICATION_ENDPOINT":      jsii.String(os.Getenv("CPIPES_STATUS_NOTIFICATION_ENDPOINT")),
			"CPIPES_STATUS_NOTIFICATION_ENDPOINT_JSON": jsii.String(os.Getenv("CPIPES_STATUS_NOTIFICATION_ENDPOINT_JSON")),
			"CPIPES_CUSTOM_FILE_KEY_NOTIFICATION":      jsii.String(os.Getenv("CPIPES_CUSTOM_FILE_KEY_NOTIFICATION")),
			"CPIPES_START_NOTIFICATION_JSON":           jsii.String(os.Getenv("CPIPES_START_NOTIFICATION_JSON")),
			"CPIPES_COMPLETED_NOTIFICATION_JSON":       jsii.String(os.Getenv("CPIPES_COMPLETED_NOTIFICATION_JSON")),
			"CPIPES_FAILED_NOTIFICATION_JSON":          jsii.String(os.Getenv("CPIPES_FAILED_NOTIFICATION_JSON")),
			"ENVIRONMENT":                              jsii.String(os.Getenv("ENVIRONMENT")),
			"JETS_ADMIN_EMAIL":                         jsii.String(os.Getenv("JETS_ADMIN_EMAIL")),
			"WORKSPACES_HOME":                          jsii.String("/tmp/workspaces"),
			"WORKSPACE":                                jsii.String(os.Getenv("WORKSPACE")),
			// The failed-run metrics the pipeline alarms watch (jetstore_alarms.go)
			"JETS_LOADER_FAILED_METRIC": loaderFailedMetric,
			"JETS_SERVER_FAILED_METRIC": serverFailedMetric,
		},
		MemorySize:     jsii.Number(256),
		Timeout:        awscdk.Duration_Minutes(jsii.Number(15)),
		Role:           jsComp.StatusUpdateLambdaRole,
		Vpc:            jsComp.Vpc,
		VpcSubnets:     jsComp.PrivateSubnetSelection,
		SecurityGroups: &[]awsec2.ISecurityGroup{jsComp.VpcEndpointsSg, jsComp.RdsAccessSg, jsComp.InternetAccessSg},
		LogGroup:       statusUpdateLambdaLogGroup,
	})
	if phiTagName != nil {
		awscdk.Tags_Of(jsComp.StatusUpdateLambda).Add(phiTagName, jsii.String("false"), nil)
	}
	if piiTagName != nil {
		awscdk.Tags_Of(jsComp.StatusUpdateLambda).Add(piiTagName, jsii.String("false"), nil)
	}
	if descriptionTagName != nil {
		awscdk.Tags_Of(jsComp.StatusUpdateLambda).Add(descriptionTagName, jsii.String("JetStore lambda to update the pipeline status upon completion"), nil)
	}

	// -----------------------------------------------
	// Define the Secret Rotation lambda,rotating all secrets that require rotation
	// Secret Rotation Lambda Definition
	// --------------------------------------------------------------------------------------------------------------
	// Define the log group
	secretRotationLambdaLogGroup := awslogs.NewLogGroup(stack, jsii.String("SecretRotationLambdaLogGroup"), &awslogs.LogGroupProps{
		Retention: awslogs.RetentionDays_THREE_MONTHS,
	})
	// Define the lambda
	jsComp.SecretRotationLambda = awslambdago.NewGoFunction(stack, jsii.String("SecretRotationLambda"), &awslambdago.GoFunctionProps{
		Description: jsii.String("Lambda function to rotate JetStore secrets"),
		Runtime:     awslambda.Runtime_PROVIDED_AL2023(),
		Entry:       jsii.String("lambdas/rotate_secret"),
		Bundling: &awslambdago.BundlingOptions{
			GoBuildFlags: &[]*string{jsii.String(`-buildvcs=false -ldflags "-s -w"`)},
		},
		Environment: &map[string]*string{
			"JETS_DSN_SECRET":              jsComp.RdsSecret.SecretName(),
			"AWS_API_SECRET":               jsComp.ApiSecret.SecretName(),
			"AWS_JETS_ADMIN_PWD_SECRET":    jsComp.AdminPwdSecret.SecretName(),
			"JETS_ENCRYPTION_KEY_SECRET":   jsComp.EncryptionKeySecret.SecretName(),
			"JETS_REGION":                  jsii.String(os.Getenv("AWS_REGION")),
			"JETS_PIVOT_YEAR_TIME_PARSING": jsii.String(os.Getenv("JETS_PIVOT_YEAR_TIME_PARSING")),
			"ENVIRONMENT":                  jsii.String(os.Getenv("ENVIRONMENT")),
			"JETS_ADMIN_EMAIL":             jsii.String(os.Getenv("JETS_ADMIN_EMAIL")),
			"WORKSPACES_HOME":              jsii.String("/tmp/workspaces"),
			"WORKSPACE":                    jsii.String(os.Getenv("WORKSPACE")),
		},
		MemorySize:     jsii.Number(128),
		Timeout:        awscdk.Duration_Minutes(jsii.Number(3)),
		Vpc:            jsComp.Vpc,
		VpcSubnets:     jsComp.PrivateSubnetSelection,
		SecurityGroups: &[]awsec2.ISecurityGroup{jsComp.VpcEndpointsSg, jsComp.RdsAccessSg},
		LogGroup:       secretRotationLambdaLogGroup,
	})
	if phiTagName != nil {
		awscdk.Tags_Of(jsComp.SecretRotationLambda).Add(phiTagName, jsii.String("false"), nil)
	}
	if piiTagName != nil {
		awscdk.Tags_Of(jsComp.SecretRotationLambda).Add(piiTagName, jsii.String("false"), nil)
	}
	if descriptionTagName != nil {
		awscdk.Tags_Of(jsComp.SecretRotationLambda).Add(descriptionTagName, jsii.String("JetStore lambda to rotate JetStore secrets"), nil)
	}
	jsComp.RdsSecret.GrantRead(jsComp.SecretRotationLambda, nil)
	jsComp.RdsSecret.GrantWrite(jsComp.SecretRotationLambda)
	// Add permissions for secrets rotation
	jsComp.SecretRotationLambda.AddToRolePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions: jsii.Strings("secretsmanager:DescribeSecret",
			"secretsmanager:GetSecretValue",
			"secretsmanager:PutSecretValue",
			"secretsmanager:UpdateSecretVersionStage"),
		Resources: jsii.Strings(*jsComp.AdminPwdSecret.ArnForPolicies(),
			*jsComp.ApiSecret.ArnForPolicies(),
			*jsComp.RdsSecret.ArnForPolicies(),
			*jsComp.EncryptionKeySecret.ArnForPolicies()),
	}))
	jsComp.SecretRotationLambda.AddToRolePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("secretsmanager:GetRandomPassword"),
		Resources: jsii.Strings("*"),
	}))
	jsComp.SecretRotationLambda.AddToRolePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions: jsii.Strings("ec2:CreateNetworkInterface",
			"ec2:DeleteNetworkInterface",
			"ec2:DescribeNetworkInterfaces",
			"ec2:DetachNetworkInterface"),
		Resources: jsii.Strings("*"),
	}))

	// -----------------------------------------------
	// Define the Run Reports lambda, used in jsComp.CpipesSM and jsComp.CpipesNativeSM (buildCpipesSMInternal)
	// Run Reports Lambda Definition. JETS_SKIP_REPORTS_SM leaves it out only when
	// JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY gives cpipesSM CpipesRunReportsLambda instead
	if !jsComp.SkipReportsSM || len(os.Getenv("JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY")) == 0 {
		// --------------------------------------------------------------------------------------------------------------
		// Define the log group
		runReportsLambdaLogGroup := awslogs.NewLogGroup(stack, jsii.String("RunReportsLambdaLogGroup"), &awslogs.LogGroupProps{
			Retention: awslogs.RetentionDays_THREE_MONTHS,
		})
		// Define the lambda
		jsComp.RunReportsLambda = awslambdago.NewGoFunction(stack, jsii.String("RunReportsLambda"), &awslambdago.GoFunctionProps{
			Description: jsii.String("Lambda function to run JetStore Workspace reports"),
			Runtime:     awslambda.Runtime_PROVIDED_AL2023(),
			Entry:       jsii.String("lambdas/run_reports"),
			Bundling: &awslambdago.BundlingOptions{
				GoBuildFlags: &[]*string{jsii.String(`-buildvcs=false -ldflags "-s -w"`)},
			},
			Environment: &map[string]*string{
				"JETS_IDE_CODE_GUARD":           jsii.String(os.Getenv("JETS_IDE_CODE_GUARD")), // runs dblogin.Ensure when a restricted login is missing; "off" keeps the guard off
				"JETS_BUCKET":                   jsComp.SourceBucket.BucketName(),
				"JETS_DOMAIN_KEY_HASH_ALGO":     jsii.String(os.Getenv("JETS_DOMAIN_KEY_HASH_ALGO")),
				"JETS_DOMAIN_KEY_HASH_SEED":     jsii.String(os.Getenv("JETS_DOMAIN_KEY_HASH_SEED")),
				"JETS_DSN_SECRET":               jsComp.RdsSecret.SecretName(),
				"JETS_REGION":                   jsii.String(os.Getenv("AWS_REGION")),
				"JETS_PIVOT_YEAR_TIME_PARSING":  jsii.String(os.Getenv("JETS_PIVOT_YEAR_TIME_PARSING")),
				"JETS_s3_INPUT_PREFIX":          jsii.String(os.Getenv("JETS_s3_INPUT_PREFIX")),
				"JETS_s3_OUTPUT_PREFIX":         jsii.String(os.Getenv("JETS_s3_OUTPUT_PREFIX")),
				"JETS_s3_STAGE_PREFIX":          jsii.String(GetS3StagePrefix()),
				"JETS_s3_SCHEMA_TRIGGERS":       jsii.String(GetS3SchemaTriggersPrefix()),
				"JETS_S3_KMS_KEY_ARN":           jsii.String(os.Getenv("JETS_S3_KMS_KEY_ARN")),
				"JETS_SENTINEL_FILE_NAME":       jsii.String(os.Getenv("JETS_SENTINEL_FILE_NAME")),
				"JETS_DOMAIN_KEY_SEPARATOR":     jsii.String(os.Getenv("JETS_DOMAIN_KEY_SEPARATOR")),
				"JETS_PIPELINE_THROTTLING_JSON": jsii.String(os.Getenv("JETS_PIPELINE_THROTTLING_JSON")),
				"JETS_CPIPES_SM_TIMEOUT_MIN":    jsii.String(os.Getenv("JETS_CPIPES_SM_TIMEOUT_MIN")),
				"JETS_CPIPES_SM_ARN":            jsii.String(jsComp.CpipesSmArn),
				"JETS_CPIPES_NATIVE_SM_ARN":     jsii.String(jsComp.CpipesNativeSmArn),
				"JETS_REPORTS_SM_ARN":           jsii.String(jsComp.ReportsSmArn),
				"ENVIRONMENT":                   jsii.String(os.Getenv("ENVIRONMENT")),
				"JETS_ADMIN_EMAIL":              jsii.String(os.Getenv("JETS_ADMIN_EMAIL")),
				"WORKSPACE":                     jsii.String(os.Getenv("WORKSPACE")),
				"WORKSPACES_HOME":               jsii.String("/tmp/workspaces"),
			},
			MemorySize:           jsii.Number(3072),
			Timeout:              awscdk.Duration_Minutes(jsii.Number(15)),
			Role:                 jsComp.LambdaExecutionRole,
			Vpc:                  jsComp.Vpc,
			VpcSubnets:           jsComp.IsolatedSubnetSelection,
			SecurityGroups:       &[]awsec2.ISecurityGroup{jsComp.VpcEndpointsSg, jsComp.RdsAccessSg},
			EphemeralStorageSize: awscdk.Size_Mebibytes(jsii.Number(4096)),
			LogGroup:             runReportsLambdaLogGroup,
		})
		if phiTagName != nil {
			awscdk.Tags_Of(jsComp.RunReportsLambda).Add(phiTagName, jsii.String("false"), nil)
		}
		if piiTagName != nil {
			awscdk.Tags_Of(jsComp.RunReportsLambda).Add(piiTagName, jsii.String("false"), nil)
		}
		if descriptionTagName != nil {
			awscdk.Tags_Of(jsComp.RunReportsLambda).Add(descriptionTagName, jsii.String("JetStore lambda to run reports"), nil)
		}
		jsComp.RunReportsLambda.AddToRolePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
			Actions: jsii.Strings("s3:GetObjectAttributes"),
			Resources: jsii.Strings(
				*jsComp.SourceBucket.BucketArn(),
				fmt.Sprintf("arn:aws:s3:::%s/*", *jsComp.SourceBucket.BucketName()),
			),
		}))
	}

	// Lambda Function for installation-specific integration for Run Reports
	lambdaEntry := os.Getenv("JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY")
	if len(lambdaEntry) > 0 {
		// Define the log group
		cpipesRunReportsLambdaLogGroup := awslogs.NewLogGroup(stack, jsii.String("CpipesRunReportsLambdaLogGroup"), &awslogs.LogGroupProps{
			Retention: awslogs.RetentionDays_THREE_MONTHS,
		})
		// Define the lambda
		jsComp.CpipesRunReportsLambda = awslambdago.NewGoFunction(stack, jsii.String("CpipesRunReportsLambda"), &awslambdago.GoFunctionProps{
			Description: jsii.String("Lambda function to run JetStore Workspace reports using instalation specific function"),
			Runtime:     awslambda.Runtime_PROVIDED_AL2023(),
			Entry:       jsii.String(lambdaEntry),
			Bundling: &awslambdago.BundlingOptions{
				GoBuildFlags: &[]*string{jsii.String(`-buildvcs=false -ldflags "-s -w"`)},
			},
			Environment: &map[string]*string{
				"JETS_IDE_CODE_GUARD":           jsii.String(os.Getenv("JETS_IDE_CODE_GUARD")), // runs dblogin.Ensure when a restricted login is missing; "off" keeps the guard off
				"JETS_BUCKET":                   jsComp.SourceBucket.BucketName(),
				"JETS_DOMAIN_KEY_HASH_ALGO":     jsii.String(os.Getenv("JETS_DOMAIN_KEY_HASH_ALGO")),
				"JETS_DOMAIN_KEY_HASH_SEED":     jsii.String(os.Getenv("JETS_DOMAIN_KEY_HASH_SEED")),
				"JETS_DSN_SECRET":               jsComp.RdsSecret.SecretName(),
				"JETS_REGION":                   jsii.String(os.Getenv("AWS_REGION")),
				"JETS_s3_INPUT_PREFIX":          jsii.String(os.Getenv("JETS_s3_INPUT_PREFIX")),
				"JETS_s3_OUTPUT_PREFIX":         jsii.String(os.Getenv("JETS_s3_OUTPUT_PREFIX")),
				"JETS_s3_STAGE_PREFIX":          jsii.String(GetS3StagePrefix()),
				"JETS_s3_SCHEMA_TRIGGERS":       jsii.String(GetS3SchemaTriggersPrefix()),
				"JETS_S3_KMS_KEY_ARN":           jsii.String(os.Getenv("JETS_S3_KMS_KEY_ARN")),
				"JETS_SENTINEL_FILE_NAME":       jsii.String(os.Getenv("JETS_SENTINEL_FILE_NAME")),
				"JETS_DOMAIN_KEY_SEPARATOR":     jsii.String(os.Getenv("JETS_DOMAIN_KEY_SEPARATOR")),
				"JETS_PIPELINE_THROTTLING_JSON": jsii.String(os.Getenv("JETS_PIPELINE_THROTTLING_JSON")),
				"JETS_CPIPES_SM_TIMEOUT_MIN":    jsii.String(os.Getenv("JETS_CPIPES_SM_TIMEOUT_MIN")),
				"JETS_CPIPES_SM_ARN":            jsii.String(jsComp.CpipesSmArn),
				"JETS_CPIPES_NATIVE_SM_ARN":     jsii.String(jsComp.CpipesNativeSmArn),
				"JETS_REPORTS_SM_ARN":           jsii.String(jsComp.ReportsSmArn),
				"ENVIRONMENT":                   jsii.String(os.Getenv("ENVIRONMENT")),
				"JETS_ADMIN_EMAIL":              jsii.String(os.Getenv("JETS_ADMIN_EMAIL")),
				"WORKSPACE":                     jsii.String(os.Getenv("WORKSPACE")),
				"WORKSPACES_HOME":               jsii.String("/tmp/workspaces"),
			},
			MemorySize:           jsii.Number(3072),
			Timeout:              awscdk.Duration_Minutes(jsii.Number(15)),
			Role:                 jsComp.LambdaExecutionRole,
			Vpc:                  jsComp.Vpc,
			VpcSubnets:           jsComp.IsolatedSubnetSelection,
			SecurityGroups:       &[]awsec2.ISecurityGroup{jsComp.VpcEndpointsSg, jsComp.RdsAccessSg},
			EphemeralStorageSize: awscdk.Size_Mebibytes(jsii.Number(4096)),
			LogGroup:             cpipesRunReportsLambdaLogGroup,
		})
		if phiTagName != nil {
			awscdk.Tags_Of(jsComp.CpipesRunReportsLambda).Add(phiTagName, jsii.String("false"), nil)
		}
		if piiTagName != nil {
			awscdk.Tags_Of(jsComp.CpipesRunReportsLambda).Add(piiTagName, jsii.String("false"), nil)
		}
		if descriptionTagName != nil {
			awscdk.Tags_Of(jsComp.CpipesRunReportsLambda).Add(descriptionTagName, jsii.String("JetStore installation-specific lambda to run reports"), nil)
		}
		jsComp.CpipesRunReportsLambda.AddToRolePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
			Actions: jsii.Strings("s3:GetObjectAttributes"),
			Resources: jsii.Strings(
				*jsComp.SourceBucket.BucketArn(),
				fmt.Sprintf("arn:aws:s3:::%s/*", *jsComp.SourceBucket.BucketName()),
			),
		}))
	}

	// Purge Data lambda function
	// --------------------------------------------------------------------------------------------------------------
	if len(os.Getenv("RETENTION_DAYS")) > 0 {
		purgeDataHours := os.Getenv("PURGE_DATA_SCHEDULED_HOUR_UTC")
		if len(purgeDataHours) == 0 {
			purgeDataHours = "7"
		}
		// Define the log group
		purgeDataLambdaLogGroup := awslogs.NewLogGroup(stack, jsii.String("PurgeDataLambdaLogGroup"), &awslogs.LogGroupProps{
			Retention: awslogs.RetentionDays_THREE_MONTHS,
		})
		// Define the lambda
		jsComp.PurgeDataLambda = awslambdago.NewGoFunction(stack, jsii.String("PurgeDataLambda"), &awslambdago.GoFunctionProps{
			Description: jsii.String("Lambda function to purge historical data in jetstore db"),
			Runtime:     awslambda.Runtime_PROVIDED_AL2023(),
			Entry:       jsii.String("lambdas/purge_data"),
			Bundling: &awslambdago.BundlingOptions{
				GoBuildFlags: &[]*string{jsii.String(`-buildvcs=false -ldflags "-s -w"`)},
			},
			Environment:    purgeDataLambdaEnvironment(jsComp.RdsSecret.SecretName()),
			MemorySize:     jsii.Number(128),
			Timeout:        awscdk.Duration_Millis(jsii.Number(60000 * 15)),
			Vpc:            jsComp.Vpc,
			VpcSubnets:     jsComp.IsolatedSubnetSelection,
			SecurityGroups: &[]awsec2.ISecurityGroup{jsComp.VpcEndpointsSg, jsComp.RdsAccessSg},
			LogGroup:       purgeDataLambdaLogGroup,
		})
		jsComp.RdsSecret.GrantRead(jsComp.PurgeDataLambda, nil)
		if phiTagName != nil {
			awscdk.Tags_Of(jsComp.PurgeDataLambda).Add(phiTagName, jsii.String("false"), nil)
		}
		if piiTagName != nil {
			awscdk.Tags_Of(jsComp.PurgeDataLambda).Add(piiTagName, jsii.String("false"), nil)
		}
		if descriptionTagName != nil {
			awscdk.Tags_Of(jsComp.PurgeDataLambda).Add(descriptionTagName, jsii.String("Lambda to purge historical data from JetStore Platform"), nil)
		}
		// Run the Lambda daily at 2 am eastern (7 am UTC) Mon thu Fri
		awsevents.NewRule(stack, jsii.String("RunPurgeDataLambdaDaily"), &awsevents.RuleProps{
			Description: jsii.String("Cron rule to run PurgeDataLambda daily"),
			Targets: &[]awsevents.IRuleTarget{
				awseventstargets.NewLambdaFunction(jsComp.PurgeDataLambda, &awseventstargets.LambdaFunctionProps{}),
			},
			Schedule: awsevents.Schedule_Cron(&awsevents.CronOptions{
				Hour:   jsii.String(purgeDataHours),
				Minute: jsii.String("0"),
			}),
		})
	}
}

// purgeDataLambdaEnvironment is the purge Lambda's environment. RETENTION_DAYS,
// DOMAIN_TABLES_RETENTION_DAYS and AGENT_AUDIT_RETENTION_DAYS come from
// addPurgeSettings, which gives the apiserver the same three for the Session
// Registry's Preview Purge.
//
// PURGE_DRY_RUN unset, or anything but "false", is a dry run: the purge reports
// what it would delete and deletes nothing (delegate.IsDryRun).
// AGENT_AUDIT_RETENTION_DAYS unset, the agent audit trail is never purged
// (delegate.AuditRetentionDays). DOMAIN_TABLES_RETENTION_DAYS unset, a session's
// table data goes with the session, on RETENTION_DAYS
// (delegate.DomainTablesRetentionDays).
func purgeDataLambdaEnvironment(dsnSecretName *string) *map[string]*string {
	env := addPurgeSettings(map[string]*string{
		"JETS_DSN_SECRET":              dsnSecretName,
		"JETS_REGION":                  jsii.String(os.Getenv("AWS_REGION")),
		"JETS_PIVOT_YEAR_TIME_PARSING": jsii.String(os.Getenv("JETS_PIVOT_YEAR_TIME_PARSING")),
		"PURGE_DRY_RUN":                jsii.String(os.Getenv("PURGE_DRY_RUN")),
		"JETS_s3_INPUT_PREFIX":         jsii.String(os.Getenv("JETS_s3_INPUT_PREFIX")),
		"JETS_s3_OUTPUT_PREFIX":        jsii.String(os.Getenv("JETS_s3_OUTPUT_PREFIX")),
		"JETS_s3_STAGE_PREFIX":         jsii.String(GetS3StagePrefix()),
		"JETS_s3_SCHEMA_TRIGGERS":      jsii.String(GetS3SchemaTriggersPrefix()),
		"WORKSPACES_HOME":              jsii.String("/tmp/workspaces"),
		"WORKSPACE":                    jsii.String(os.Getenv("WORKSPACE")),
	})
	return &env
}
