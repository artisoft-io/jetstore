// The custom resource that sets the expiration rules of JETS_S3_LIFECYCLE_JSON on
// a bucket the stack imports (JETS_BUCKET_NAME), which CloudFormation cannot
// configure itself. A bucket the stack creates carries the same rules in its own
// LifecycleRules and has no such resource (stack/s3_lifecycle.go).
//
// CloudFormation calls it only during a deployment, and only when the resource's
// properties change: Create on the first deployment that sets the variable,
// Update when its value (or the bucket, or the stack's rule prefix) changes, and
// Delete when the variable is unset or the stack is destroyed.
//
// PutBucketLifecycleConfiguration replaces a bucket's whole configuration, so
// each call reads the configuration and writes it back with only this stack's
// rules changed (jets/s3lifecycle): the rules whose ID is the stack's rule prefix
// followed by digits. Every other rule, the client's own and another stack's, is
// written back as it was read. The read and the write are not conditional: a rule
// edited by hand between the two is lost.
//
// Resource properties:
//
//	BucketName  the bucket
//	RulePrefix  the IDs of this stack's rules, jetstore<JETS_STACK_SUFFIX>-
//	Rules       the rules, as JETS_S3_LIFECYCLE_JSON in canonical form
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/artisoft-io/jetstore/jets/s3lifecycle"
	"github.com/aws/aws-lambda-go/cfn"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// s3API is the part of the S3 client the handler uses.
type s3API interface {
	GetBucketLifecycleConfiguration(context.Context, *s3.GetBucketLifecycleConfigurationInput, ...func(*s3.Options)) (*s3.GetBucketLifecycleConfigurationOutput, error)
	PutBucketLifecycleConfiguration(context.Context, *s3.PutBucketLifecycleConfigurationInput, ...func(*s3.Options)) (*s3.PutBucketLifecycleConfigurationOutput, error)
	DeleteBucketLifecycle(context.Context, *s3.DeleteBucketLifecycleInput, ...func(*s3.Options)) (*s3.DeleteBucketLifecycleOutput, error)
}

// responseMargin is kept from the Lambda's deadline so that a call to S3 that
// hangs still leaves the time to answer CloudFormation, which otherwise waits
// for the custom resource's ServiceTimeout.
const responseMargin = 15 * time.Second

func main() {
	cfg, err := config.LoadDefaultConfig(context.Background())
	if err != nil {
		log.Fatalf("loading the AWS configuration: %v", err)
	}
	client := s3.NewFromConfig(cfg)
	lambda.Start(cfn.LambdaWrap(func(ctx context.Context, event cfn.Event) (string, map[string]any, error) {
		if deadline, ok := ctx.Deadline(); ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, deadline.Add(-responseMargin))
			defer cancel()
		}
		return handle(ctx, client, event)
	}))
}

type properties struct {
	bucket, rulePrefix, rules string
}

func propertiesOf(p map[string]any) (properties, error) {
	var out properties
	var missing []string
	get := func(name string, into *string) {
		if v, ok := p[name].(string); ok && v != "" {
			*into = v
		} else {
			missing = append(missing, name)
		}
	}
	get("BucketName", &out.bucket)
	get("RulePrefix", &out.rulePrefix)
	get("Rules", &out.rules)
	if len(missing) > 0 {
		return out, fmt.Errorf("the custom resource is missing the properties %v", missing)
	}
	return out, nil
}

// physicalID is stable for a bucket and a rule prefix, so an Update that keeps
// both keeps the resource: a new id would make CloudFormation send a Delete for
// the old one after the Update, which would remove the rules just written. When
// the bucket or the prefix changes, the id changes, and the Delete that follows
// removes this stack's rules from the old bucket, or the rules of the old prefix.
func physicalID(p properties) string {
	return fmt.Sprintf("s3-lifecycle:%s:%s", p.bucket, p.rulePrefix)
}

func handle(ctx context.Context, client s3API, event cfn.Event) (string, map[string]any, error) {
	props, err := propertiesOf(event.ResourceProperties)
	if err != nil {
		if event.RequestType == cfn.RequestDelete {
			// A resource whose Create failed for want of its properties wrote nothing.
			log.Printf("%s: %v; nothing to remove", event.RequestType, err)
			return event.PhysicalResourceID, nil, nil
		}
		return "", nil, err
	}
	id := physicalID(props)
	log.Printf("%s: bucket %s, rule prefix %s, rules %s", event.RequestType, props.bucket, props.rulePrefix, props.rules)

	switch event.RequestType {
	case cfn.RequestCreate, cfn.RequestUpdate:
		return id, nil, apply(ctx, client, props)
	case cfn.RequestDelete:
		// The id CloudFormation deletes, which is this one unless the Create failed.
		return event.PhysicalResourceID, nil, remove(ctx, client, props)
	}
	return id, nil, fmt.Errorf("unknown request type %q", event.RequestType)
}

// current is the bucket's configuration: its rules, empty when it has none, and
// its default minimum object size for transitions, which a Put must carry over or
// S3 resets it.
func current(ctx context.Context, client s3API, bucket string) ([]types.LifecycleRule, types.TransitionDefaultMinimumObjectSize, error) {
	out, err := client.GetBucketLifecycleConfiguration(ctx, &s3.GetBucketLifecycleConfigurationInput{Bucket: aws.String(bucket)})
	if err != nil {
		if errorCode(err) == "NoSuchLifecycleConfiguration" {
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("reading the lifecycle configuration of bucket %s: %w", bucket, err)
	}
	return out.Rules, out.TransitionDefaultMinimumObjectSize, nil
}

func errorCode(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}

func apply(ctx context.Context, client s3API, props properties) error {
	rules, err := s3lifecycle.ParseRules(props.rules)
	if err != nil {
		return fmt.Errorf("the property Rules: %w", err)
	}
	var own []types.LifecycleRule
	for _, e := range s3lifecycle.Entries(props.rulePrefix, rules) {
		own = append(own, s3lifecycle.Rule(e))
	}
	existing, minSize, err := current(ctx, client, props.bucket)
	if err != nil {
		return err
	}
	plan, err := s3lifecycle.PlanApply(existing, props.rulePrefix, own)
	if err != nil {
		return fmt.Errorf("bucket %s: %w", props.bucket, err)
	}
	return write(ctx, client, props.bucket, existing, minSize, plan)
}

func remove(ctx context.Context, client s3API, props properties) error {
	existing, minSize, err := current(ctx, client, props.bucket)
	if err != nil {
		if errorCode(err) == "NoSuchBucket" {
			log.Printf("bucket %s does not exist; nothing to remove", props.bucket)
			return nil
		}
		return err
	}
	return write(ctx, client, props.bucket, existing, minSize, s3lifecycle.PlanRemove(existing, props.rulePrefix))
}

func write(ctx context.Context, client s3API, bucket string, existing []types.LifecycleRule,
	minSize types.TransitionDefaultMinimumObjectSize, plan s3lifecycle.Plan) error {
	log.Printf("bucket %s: rules %v, plan %v to %v", bucket, ruleIDs(existing), plan.Action, ruleIDs(plan.Rules))
	switch plan.Action {
	case s3lifecycle.Put:
		_, err := client.PutBucketLifecycleConfiguration(ctx, &s3.PutBucketLifecycleConfigurationInput{
			Bucket:                             aws.String(bucket),
			LifecycleConfiguration:             &types.BucketLifecycleConfiguration{Rules: plan.Rules},
			TransitionDefaultMinimumObjectSize: minSize,
		})
		if err != nil {
			return fmt.Errorf("writing the lifecycle configuration of bucket %s: %w", bucket, err)
		}
	case s3lifecycle.Delete:
		if _, err := client.DeleteBucketLifecycle(ctx, &s3.DeleteBucketLifecycleInput{Bucket: aws.String(bucket)}); err != nil {
			return fmt.Errorf("deleting the lifecycle configuration of bucket %s: %w", bucket, err)
		}
	}
	return nil
}

func ruleIDs(rules []types.LifecycleRule) []string {
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		out = append(out, aws.ToString(r.ID))
	}
	return out
}
