package main

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// JETS_S3_LIFECYCLE_JSON on the whole stack: unset, neither kind of bucket has a rule and
// no resource is added; set, a created bucket carries the rules in its own
// LifecycleConfiguration, and an imported one gets one custom resource, its Lambda, the
// Lambda's role and log group, and an S3 grant on the bucket alone.

const lifecycleValue = `{"jetstore/stage/process_name=": 15, "jetstore/output/": 90}`

func resourcesOfType(resources map[string]map[string]any, typ string) []string {
	var ids []string
	for id, r := range resources {
		if r["Type"] == typ {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func bucketLifecycle(t *testing.T, resources map[string]map[string]any) any {
	t.Helper()
	buckets := resourcesOfType(resources, "AWS::S3::Bucket")
	if len(buckets) != 1 {
		t.Fatalf("buckets %v, want one", buckets)
	}
	return resources[buckets[0]]["Properties"].(map[string]any)["LifecycleConfiguration"]
}

func TestTheRealStacksBucketLifecycle(t *testing.T) {
	const imported = "example-jetstore-bucket"
	var createdBase, importedBase map[string]map[string]any
	t.Run("unset, created bucket", func(t *testing.T) {
		createdBase, _ = synthRealStack(t, nil)
		if lc := bucketLifecycle(t, createdBase); lc != nil {
			t.Errorf("the bucket has a lifecycle configuration: %v", lc)
		}
		if cr := resourcesOfType(createdBase, "Custom::S3BucketLifecycle"); cr != nil {
			t.Errorf("custom resources %v", cr)
		}
	})
	t.Run("unset, imported bucket", func(t *testing.T) {
		importedBase, _ = synthRealStack(t, map[string]string{"JETS_BUCKET_NAME": imported})
		if cr := resourcesOfType(importedBase, "Custom::S3BucketLifecycle"); cr != nil {
			t.Errorf("custom resources %v", cr)
		}
	})
	if createdBase == nil || importedBase == nil {
		t.FailNow()
	}

	t.Run("{} is unset", func(t *testing.T) {
		for _, set := range []map[string]string{
			{"JETS_S3_LIFECYCLE_JSON": " {} "},
			{"JETS_S3_LIFECYCLE_JSON": "{}", "JETS_BUCKET_NAME": imported},
		} {
			got, _ := synthRealStack(t, set)
			base := createdBase
			if set["JETS_BUCKET_NAME"] != "" {
				base = importedBase
			}
			if d := differing(t, base, got); len(d) > 0 {
				t.Errorf("%v changes %v", set, d)
			}
		}
	})

	t.Run("created bucket", func(t *testing.T) {
		got, _ := synthRealStack(t, map[string]string{"JETS_S3_LIFECYCLE_JSON": lifecycleValue})
		added, removed, changed := changes(t, createdBase, got)
		if len(added) > 0 || len(removed) > 0 || len(changed) != 1 || !strings.HasPrefix(changed[0], "JetStoreBucket") {
			t.Fatalf("added %v, removed %v, changed %v; want the bucket changed alone", added, removed, changed)
		}
		want := map[string]any{"Rules": []any{
			map[string]any{
				"Id": "jetstore-1", "Prefix": "jetstore/output/", "Status": "Enabled", "ExpirationInDays": float64(90),
				"NoncurrentVersionExpiration":    map[string]any{"NoncurrentDays": float64(1)},
				"AbortIncompleteMultipartUpload": map[string]any{"DaysAfterInitiation": float64(7)},
			},
			map[string]any{
				"Id": "jetstore-2", "Prefix": "jetstore/stage/process_name=", "Status": "Enabled", "ExpirationInDays": float64(15),
				"NoncurrentVersionExpiration":    map[string]any{"NoncurrentDays": float64(1)},
				"AbortIncompleteMultipartUpload": map[string]any{"DaysAfterInitiation": float64(7)},
			},
		}}
		if lc := bucketLifecycle(t, got); !reflect.DeepEqual(lc, want) {
			t.Fatalf("lifecycle configuration\n%s\nwant\n%s", jsonText(t, lc), jsonText(t, want))
		}
	})

	t.Run("imported bucket", func(t *testing.T) {
		got, _ := synthRealStack(t, map[string]string{"JETS_S3_LIFECYCLE_JSON": lifecycleValue, "JETS_BUCKET_NAME": imported})
		added, removed, changed := changes(t, importedBase, got)
		if len(removed) > 0 || len(changed) > 0 {
			t.Fatalf("removed %v, changed %v; want resources added only", removed, changed)
		}
		if p, w := prefixesOf(added, "S3LifecycleLambda", "JetStoreBucketLifecycle"),
			sorted("S3LifecycleLambda", "S3LifecycleLambda", "S3LifecycleLambda", "S3LifecycleLambda", "JetStoreBucketLifecycle"); !reflect.DeepEqual(p, w) {
			t.Fatalf("added %v", added)
		}

		crs := resourcesOfType(got, "Custom::S3BucketLifecycle")
		if len(crs) != 1 {
			t.Fatalf("custom resources %v, want one", crs)
		}
		props := got[crs[0]]["Properties"].(map[string]any)
		if props["BucketName"] != imported || props["RulePrefix"] != "jetstore-" ||
			props["Rules"] != `{"jetstore/output/":90,"jetstore/stage/process_name=":15}` || props["ServiceTimeout"] != "300" {
			t.Fatalf("custom resource properties %s", jsonText(t, props))
		}
		token := jsonText(t, props["ServiceToken"])
		fns := resourcesOfType(got, "AWS::Lambda::Function")
		var fn string
		for _, id := range fns {
			if strings.HasPrefix(id, "S3LifecycleLambda") {
				fn = id
			}
		}
		if fn == "" || !strings.Contains(token, fn) {
			t.Fatalf("service token %s does not name the Lambda (%s)", token, fn)
		}
		if _, inVpc := got[fn]["Properties"].(map[string]any)["VpcConfig"]; inVpc {
			t.Error("the Lambda is in the VPC")
		}

		// The Lambda's role: the S3 grant, on the bucket's ARN alone, and nothing else in its policy.
		var policies []string
		for _, id := range resourcesOfType(got, "AWS::IAM::Policy") {
			if strings.HasPrefix(id, "S3LifecycleLambda") {
				policies = append(policies, id)
			}
		}
		if len(policies) != 1 {
			t.Fatalf("policies %v, want one", policies)
		}
		doc := got[policies[0]]["Properties"].(map[string]any)["PolicyDocument"].(map[string]any)
		wantArn := fmt.Sprintf(`{"Fn::Join":["",["arn:",{"Ref":"AWS::Partition"},":s3:::%s"]]}`, imported)
		wantStmt := fmt.Sprintf(`[{"Action":["s3:GetLifecycleConfiguration","s3:PutLifecycleConfiguration"],"Effect":"Allow","Resource":%s}]`, wantArn)
		if s := jsonText(t, doc["Statement"]); s != wantStmt {
			t.Fatalf("statements %s\nwant %s", s, wantStmt)
		}
		// The custom resource waits for the grant: the Lambda depends on its role's policy.
		if deps := jsonText(t, got[fn]["DependsOn"]); !strings.Contains(deps, policies[0]) {
			t.Errorf("the Lambda depends on %s, not on %s", deps, policies[0])
		}
	})

	// The rule prefix with JETS_STACK_SUFFIX is held in stack/s3_lifecycle_test.go: the
	// synth harness gives NewJetstoreOneStack no StackSuffix, which main reads.

	t.Run("an invalid value stops the synth", func(t *testing.T) {
		for _, value := range []string{`{"jetstore/stage/": 1.5}`, `not json`, `{"/jetstore/": 3}`, `{"jetstore/": 0}`} {
			func() {
				defer func() {
					r := recover()
					if r == nil || !strings.Contains(fmt.Sprint(r), "JETS_S3_LIFECYCLE_JSON") {
						t.Errorf("%s: recovered %v, want a panic naming the variable", value, r)
					}
				}()
				synthRealStack(t, map[string]string{"JETS_S3_LIFECYCLE_JSON": value})
			}()
		}
	})
}

// Bundled, the custom resource's Lambda is built from its own entry: its S3Key is the
// hash of code no other Lambda of the stack is built from.
func TestTheRealStacksBucketLifecycleLambdaBundles(t *testing.T) {
	if testing.Short() {
		t.Skip("bundles the stack's Go Lambdas")
	}
	got, _ := synthRealStackWith(t, map[string]string{"JETS_S3_LIFECYCLE_JSON": lifecycleValue, "JETS_BUCKET_NAME": "example-jetstore-bucket"},
		synthOptions{bundle: true})
	fn := lambdaByPrefix(t, got, "S3LifecycleLambda")
	key := s3Key(t, got, fn)
	for _, id := range resourcesOfType(got, "AWS::Lambda::Function") {
		if id == fn {
			continue
		}
		if code, ok := got[id]["Properties"].(map[string]any)["Code"].(map[string]any); ok && code["S3Key"] == key {
			t.Errorf("%s has the S3Key of %s", id, fn)
		}
	}
	if p := assetPath(t, got, fn); p == "" {
		t.Error("no asset path")
	}
}
