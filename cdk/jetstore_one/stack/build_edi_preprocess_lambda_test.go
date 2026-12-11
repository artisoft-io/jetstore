package stack

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/assertions"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsec2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awss3"
	"github.com/aws/jsii-runtime-go"
)

// newEdiTestStack is a stack holding what BuildEdiPreprocessLambda reads: a bucket, a VPC with
// isolated subnets and the endpoints security group. unsetEnv is build_cpipes_lambdas_test.go's.
func newEdiTestStack(t *testing.T) (awscdk.Stack, *JetStoreStackComponents) {
	t.Helper()
	app := awscdk.NewApp(nil)
	stack := awscdk.NewStack(app, jsii.String("EdiTestStack"), &awscdk.StackProps{
		Env: &awscdk.Environment{Account: jsii.String("111111111111"), Region: jsii.String("us-east-2")},
	})
	vpc := awsec2.NewVpc(stack, jsii.String("Vpc"), &awsec2.VpcProps{
		MaxAzs: jsii.Number(2),
		SubnetConfiguration: &[]*awsec2.SubnetConfiguration{
			{Name: jsii.String("isolated"), SubnetType: awsec2.SubnetType_PRIVATE_ISOLATED},
		},
	})
	jsComp := &JetStoreStackComponents{
		SourceBucket:            awss3.NewBucket(stack, jsii.String("Bucket"), nil),
		Vpc:                     vpc,
		IsolatedSubnetSelection: &awsec2.SubnetSelection{SubnetType: awsec2.SubnetType_PRIVATE_ISOLATED},
		VpcEndpointsSg:          awsec2.NewSecurityGroup(stack, jsii.String("EndpointsSg"), &awsec2.SecurityGroupProps{Vpc: vpc}),
	}
	return stack, jsComp
}

func templateJSON(t *testing.T, stack awscdk.Stack) string {
	t.Helper()
	b, err := json.Marshal(assertions.Template_FromStack(stack, nil).ToJSON())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// With JETS_EDI_LAYOUTS_DIR unset, the builder adds nothing: the template is byte for byte the
// one the stack had without the call, which is every deployment that does not set it.
func TestEdiPreprocessLambdaUnsetBuildsNothing(t *testing.T) {
	for _, empty := range []bool{false, true} {
		if empty {
			t.Setenv(ediLayoutsDirVariable, "")
		} else {
			unsetEnv(t, ediLayoutsDirVariable)
		}
		before, _ := newEdiTestStack(t)
		want := templateJSON(t, before)
		after, jsComp := newEdiTestStack(t)
		jsComp.BuildEdiPreprocessLambda(after, after, nil)
		if got := templateJSON(t, after); got != want {
			t.Errorf("empty=%v: the template changed:\n%s\nwant:\n%s", empty, got, want)
		}
	}
}

func TestEdiPreprocessLambdaSetBuildsTheLambdaAndItsNotification(t *testing.T) {
	t.Setenv(ediLayoutsDirVariable, "/edi_layouts")
	t.Setenv("CPIPES_LAMBDA_ECR_REPO_ARN", "arn:aws:ecr:us-east-2:111111111111:repository/cpipes-lambda")
	t.Setenv("CPIPES_IMAGE_TAG", "test-tag")
	t.Setenv("JETS_s3_INPUT_PREFIX", "jetstore/input")
	unsetEnv(t, "JETS_s3_EDI_PREFIX")
	unsetEnv(t, "JETS_s3_EDI_ERROR_PREFIX")
	unsetEnv(t, "JETS_s3_SCHEMA_TRIGGERS")
	stack, jsComp := newEdiTestStack(t)
	jsComp.BuildEdiPreprocessLambda(stack, stack, nil)
	template := assertions.Template_FromStack(stack, nil)
	fns := template.FindResources(jsii.String("AWS::Lambda::Function"), map[string]any{
		"Properties": map[string]any{"ImageConfig": map[string]any{"EntryPoint": []any{ediPreprocessEntrypoint}}},
	})
	if len(*fns) != 1 {
		t.Fatalf("found %d pre-processor Lambdas, want 1", len(*fns))
	}
	for _, fn := range *fns {
		b, _ := json.Marshal(fn)
		for _, want := range []string{`"JETS_EDI_LAYOUTS_DIR":"/edi_layouts"`, `"JETS_s3_EDI_PREFIX":"jetstore/edi_input"`,
			`"JETS_s3_EDI_ERROR_PREFIX":"jetstore/edi_error"`, `"EphemeralStorage":{"Size":10240}`} {
			if !strings.Contains(string(b), want) {
				t.Errorf("the Lambda has no %s:\n%s", want, b)
			}
		}
	}
	if got := templateJSON(t, stack); !strings.Contains(got, `{"Name":"prefix","Value":"jetstore/edi_input/"}`) {
		t.Errorf("no notification on jetstore/edi_input/:\n%s", got)
	}
}

func TestEdiLayoutsDirFromEnv(t *testing.T) {
	for v, want := range map[string]string{"/edi_layouts": "/edi_layouts", "/edi_layouts/": "/edi_layouts"} {
		t.Setenv(ediLayoutsDirVariable, v)
		if got, ok, err := EdiLayoutsDirFromEnv(); err != nil || !ok || got != want {
			t.Errorf("%q: %q %v %v", v, got, ok, err)
		}
	}
	t.Setenv(ediLayoutsDirVariable, "edi_layouts")
	if _, _, err := EdiLayoutsDirFromEnv(); err == nil {
		t.Error("a relative path was accepted")
	}
}

func TestEdiPrefixesMustNotOverlap(t *testing.T) {
	ok := map[string]string{"edi": "jetstore/edi_input", "error": "jetstore/edi_error", "input": "jetstore/input", "schema": "jetstore/schema_triggers"}
	if err := checkEdiPrefixes(ok); err != nil {
		t.Errorf("the defaults: %v", err)
	}
	for name, edit := range map[string][2]string{
		"edi under input":           {"edi", "jetstore/input/edi"},
		"edi sharing input's start": {"edi", "jetstore/input_edi"},
		"input under edi":           {"input", "jetstore/edi_input/input"},
		"no derivation":             {"edi", "jetstore/input"},
		"empty":                     {"error", ""},
	} {
		named := map[string]string{}
		for k, v := range ok {
			named[k] = v
		}
		named[edit[0]] = edit[1]
		if checkEdiPrefixes(named) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
