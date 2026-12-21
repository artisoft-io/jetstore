package main

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/cfn"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// fakeS3 is one bucket's lifecycle configuration; nil rules is no configuration.
type fakeS3 struct {
	rules         []types.LifecycleRule
	minSize       types.TransitionDefaultMinimumObjectSize
	noBucket      bool
	puts, deletes int
}

func (f *fakeS3) GetBucketLifecycleConfiguration(_ context.Context, in *s3.GetBucketLifecycleConfigurationInput, _ ...func(*s3.Options)) (*s3.GetBucketLifecycleConfigurationOutput, error) {
	if f.noBucket {
		return nil, &smithy.GenericAPIError{Code: "NoSuchBucket"}
	}
	if f.rules == nil {
		return nil, &smithy.GenericAPIError{Code: "NoSuchLifecycleConfiguration"}
	}
	return &s3.GetBucketLifecycleConfigurationOutput{Rules: f.rules, TransitionDefaultMinimumObjectSize: f.minSize}, nil
}

func (f *fakeS3) PutBucketLifecycleConfiguration(_ context.Context, in *s3.PutBucketLifecycleConfigurationInput, _ ...func(*s3.Options)) (*s3.PutBucketLifecycleConfigurationOutput, error) {
	f.puts++
	f.rules = in.LifecycleConfiguration.Rules
	f.minSize = in.TransitionDefaultMinimumObjectSize
	return &s3.PutBucketLifecycleConfigurationOutput{}, nil
}

func (f *fakeS3) DeleteBucketLifecycle(_ context.Context, _ *s3.DeleteBucketLifecycleInput, _ ...func(*s3.Options)) (*s3.DeleteBucketLifecycleOutput, error) {
	f.deletes++
	f.rules = nil
	return &s3.DeleteBucketLifecycleOutput{}, nil
}

func event(kind cfn.RequestType, physicalID, rules string) cfn.Event {
	return cfn.Event{
		RequestType:        kind,
		RequestID:          "request-1",
		PhysicalResourceID: physicalID,
		ResourceProperties: map[string]any{
			"ServiceToken": "arn:aws:lambda:us-east-1:111111111111:function:f",
			"BucketName":   "example-bucket",
			"RulePrefix":   "jetstore-",
			"Rules":        rules,
		},
	}
}

func ruleIDsOf(f *fakeS3) string { return strings.Join(ruleIDs(f.rules), ",") }

var clientRule = types.LifecycleRule{
	ID:          aws.String("client-rule"),
	Status:      types.ExpirationStatusEnabled,
	Filter:      &types.LifecycleRuleFilter{Prefix: aws.String("archive/")},
	Transitions: []types.Transition{{Days: aws.Int32(30), StorageClass: types.TransitionStorageClassGlacier}},
}

func TestLifecycleOfOneResource(t *testing.T) {
	ctx := context.Background()
	f := &fakeS3{rules: []types.LifecycleRule{clientRule}, minSize: types.TransitionDefaultMinimumObjectSizeVariesByStorageClass}

	// Create: the client's rule is kept, first and unchanged, and the default size carried over.
	id, _, err := handle(ctx, f, event(cfn.RequestCreate, "", `{"output/":90,"stage/":15}`))
	if err != nil {
		t.Fatal(err)
	}
	if id != "s3-lifecycle:example-bucket:jetstore-" {
		t.Fatalf("physical id %q", id)
	}
	if got := ruleIDsOf(f); got != "client-rule,jetstore-1,jetstore-2" {
		t.Fatalf("after create: %s", got)
	}
	if !reflect.DeepEqual(f.rules[0], clientRule) || f.minSize != types.TransitionDefaultMinimumObjectSizeVariesByStorageClass {
		t.Fatalf("the client's configuration changed: %+v, %q", f.rules[0], f.minSize)
	}
	if aws.ToString(f.rules[2].Filter.Prefix) != "stage/" || aws.ToInt32(f.rules[2].Expiration.Days) != 15 {
		t.Fatalf("jetstore-2 is %+v", f.rules[2])
	}

	// Update: the same physical id, so CloudFormation sends no Delete after it.
	id2, _, err := handle(ctx, f, event(cfn.RequestUpdate, id, `{"stage/":20}`))
	if err != nil || id2 != id {
		t.Fatalf("update: id %q, err %v", id2, err)
	}
	if got := ruleIDsOf(f); got != "client-rule,jetstore-1" || aws.ToInt32(f.rules[1].Expiration.Days) != 20 {
		t.Fatalf("after update: %s", got)
	}

	// Delete: the client's rule stays.
	if _, _, err := handle(ctx, f, event(cfn.RequestDelete, id, `{"stage/":20}`)); err != nil {
		t.Fatal(err)
	}
	if got := ruleIDsOf(f); got != "client-rule" || f.deletes != 0 {
		t.Fatalf("after delete: %s, %d deletes", got, f.deletes)
	}
}

func TestDeleteOfTheLastRulesDeletesTheConfiguration(t *testing.T) {
	ctx := context.Background()
	f := &fakeS3{}
	id, _, err := handle(ctx, f, event(cfn.RequestCreate, "", `{"stage/":15}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := handle(ctx, f, event(cfn.RequestDelete, id, `{"stage/":15}`)); err != nil {
		t.Fatal(err)
	}
	if f.rules != nil || f.deletes != 1 {
		t.Fatalf("rules %v, %d deletes", ruleIDsOf(f), f.deletes)
	}
	// A second Delete finds no configuration and writes nothing.
	if _, _, err := handle(ctx, f, event(cfn.RequestDelete, id, `{"stage/":15}`)); err != nil || f.deletes != 1 || f.puts != 1 {
		t.Fatalf("second delete: err %v, %d deletes, %d puts", err, f.deletes, f.puts)
	}
}

func TestDeleteOfAMissingBucketSucceeds(t *testing.T) {
	f := &fakeS3{noBucket: true}
	if _, _, err := handle(context.Background(), f, event(cfn.RequestDelete, "x", `{"stage/":15}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := handle(context.Background(), f, event(cfn.RequestCreate, "", `{"stage/":15}`)); err == nil {
		t.Fatal("create on a missing bucket succeeded")
	}
}

func TestRefusals(t *testing.T) {
	ctx := context.Background()
	f := &fakeS3{rules: []types.LifecycleRule{clientRule}}
	if _, _, err := handle(ctx, f, event(cfn.RequestCreate, "", `{"stage/":0}`)); err == nil || !strings.Contains(err.Error(), "the property Rules") {
		t.Fatalf("bad rules: %v", err)
	}
	ev := event(cfn.RequestCreate, "", `{"stage/":1}`)
	delete(ev.ResourceProperties, "BucketName")
	if _, _, err := handle(ctx, f, ev); err == nil || !strings.Contains(err.Error(), "BucketName") {
		t.Fatalf("no bucket: %v", err)
	}
	// The Delete after such a failed Create succeeds and touches nothing.
	ev.RequestType = cfn.RequestDelete
	ev.PhysicalResourceID = "request-1"
	if id, _, err := handle(ctx, f, ev); err != nil || id != "request-1" {
		t.Fatalf("delete after a failed create: %q, %v", id, err)
	}
	if f.puts != 0 || f.deletes != 0 || ruleIDsOf(f) != "client-rule" {
		t.Fatalf("the bucket was written: %d puts, %d deletes, %s", f.puts, f.deletes, ruleIDsOf(f))
	}
}
