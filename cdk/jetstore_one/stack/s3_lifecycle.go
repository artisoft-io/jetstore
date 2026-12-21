package stack

import (
	"fmt"
	"os"

	"github.com/artisoft-io/jetstore/jets/s3lifecycle"
	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	awslambda "github.com/aws/aws-cdk-go/awscdk/v2/awslambda"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslogs"
	"github.com/aws/aws-cdk-go/awscdk/v2/awss3"
	awslambdago "github.com/aws/aws-cdk-go/awscdklambdagoalpha/v2"
	jsii "github.com/aws/jsii-runtime-go"
)

// S3LifecycleEnv names the expiration rules the deployment sets on the JetStore
// bucket: a JSON object from an object-key prefix to an expiration in whole
// days (jets/s3lifecycle, ParseRules). Unset, empty or {}, the deployment sets
// no rule and the template is what it was before the variable existed.
const S3LifecycleEnv = "JETS_S3_LIFECYCLE_JSON"

// S3LifecycleRulesFromEnv reads S3LifecycleEnv. No rules is a nil map; a value
// that does not parse is an error naming the variable, which stops the synth.
func S3LifecycleRulesFromEnv() (map[string]int32, error) {
	rules, err := s3lifecycle.ParseRules(os.Getenv(S3LifecycleEnv))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", S3LifecycleEnv, err)
	}
	if len(rules) == 0 {
		return nil, nil
	}
	return rules, nil
}

// LifecycleRulePrefix is what the IDs of this stack's lifecycle rules start
// with, jetstore followed by JETS_STACK_SUFFIX and a hyphen, the rule's position
// after it. A rule belongs to the stack when its ID is this prefix and digits
// only (s3lifecycle.OwnsRule), so two stacks on one bucket keep each other's.
func (props *JetstoreOneStackProps) LifecycleRulePrefix() string {
	return *props.MkId("jetstore") + "-"
}

// CreatedBucketLifecycleRules are the rules for a bucket the stack creates,
// which CloudFormation sets with the bucket: the same IDs and content the
// custom resource writes on an imported bucket (s3lifecycle.Rule). Nil when
// there are none, so the bucket's properties are unchanged.
func CreatedBucketLifecycleRules(rulePrefix string, rules map[string]int32) *[]*awss3.LifecycleRule {
	if len(rules) == 0 {
		return nil
	}
	var out []*awss3.LifecycleRule
	for _, e := range s3lifecycle.Entries(rulePrefix, rules) {
		out = append(out, &awss3.LifecycleRule{
			Id:                                  jsii.String(e.ID),
			Enabled:                             jsii.Bool(true),
			Prefix:                              jsii.String(e.Prefix),
			Expiration:                          awscdk.Duration_Days(jsii.Number(float64(e.Days))),
			NoncurrentVersionExpiration:         awscdk.Duration_Days(jsii.Number(s3lifecycle.NoncurrentDays)),
			AbortIncompleteMultipartUploadAfter: awscdk.Duration_Days(jsii.Number(s3lifecycle.AbortIncompleteMultipartUploadDays)),
		})
	}
	return &out
}

// BuildImportedBucketLifecycle sets the rules on a bucket the stack imports
// (JETS_BUCKET_NAME), whose lifecycle configuration CloudFormation cannot
// declare: a custom resource backed by the Go Lambda lambdas/s3_lifecycle, which
// reads the bucket's configuration and writes it back with only this stack's
// rules changed. Nothing is built when there are no rules.
//
// CloudFormation calls the Lambda only during a deployment, and only when the
// resource's properties change. Rules is the canonical JSON of the rules, so a
// value written with other spacing or key order is the same property and a
// redeployment runs nothing. There is deliberately no property that changes on
// every deployment: a rule of this stack's edited by hand stays edited until
// the value changes.
//
// The Lambda is outside the VPC: it calls S3's API and the URL CloudFormation
// gives for its answer, and needs nothing in the VPC.
func (jsComp *JetStoreStackComponents) BuildImportedBucketLifecycle(stack awscdk.Stack, props *JetstoreOneStackProps, rules map[string]int32) {
	if len(rules) == 0 {
		return
	}
	logGroup := awslogs.NewLogGroup(stack, jsii.String("S3LifecycleLambdaLogGroup"), &awslogs.LogGroupProps{
		Retention: awslogs.RetentionDays_THREE_MONTHS,
	})
	fn := awslambdago.NewGoFunction(stack, jsii.String("S3LifecycleLambda"), &awslambdago.GoFunctionProps{
		Description: jsii.String("Custom resource setting the stack's lifecycle rules on the imported JetStore bucket"),
		Runtime:     awslambda.Runtime_PROVIDED_AL2023(),
		Entry:       jsii.String("lambdas/s3_lifecycle"),
		Bundling: &awslambdago.BundlingOptions{
			GoBuildFlags: &[]*string{jsii.String(`-buildvcs=false -ldflags "-s -w"`)},
		},
		MemorySize: jsii.Number(128),
		Timeout:    awscdk.Duration_Minutes(jsii.Number(2)),
		LogGroup:   logGroup,
	})
	// DeleteBucketLifecycle is authorised by s3:PutLifecycleConfiguration.
	fn.AddToRolePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings("s3:GetLifecycleConfiguration", "s3:PutLifecycleConfiguration"),
		Resources: jsii.Strings(*jsComp.SourceBucket.BucketArn()),
	}))
	if phiTagName != nil {
		awscdk.Tags_Of(fn).Add(phiTagName, jsii.String("false"), nil)
	}
	if piiTagName != nil {
		awscdk.Tags_Of(fn).Add(piiTagName, jsii.String("false"), nil)
	}
	if descriptionTagName != nil {
		awscdk.Tags_Of(fn).Add(descriptionTagName, jsii.String("Lambda setting the lifecycle rules of the imported JetStore bucket"), nil)
	}
	awscdk.NewCustomResource(stack, jsii.String("JetStoreBucketLifecycle"), &awscdk.CustomResourceProps{
		ServiceToken: fn.FunctionArn(),
		ResourceType: jsii.String("Custom::S3BucketLifecycle"),
		// Bounds how long CloudFormation waits for an answer that never comes;
		// the Lambda answers within its own two minutes.
		ServiceTimeout: awscdk.Duration_Minutes(jsii.Number(5)),
		Properties: &map[string]any{
			"BucketName": jsComp.SourceBucket.BucketName(),
			"RulePrefix": props.LifecycleRulePrefix(),
			"Rules":      s3lifecycle.CanonicalJSON(rules),
		},
	})
}
