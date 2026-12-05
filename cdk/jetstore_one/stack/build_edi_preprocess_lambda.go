package stack

// Build the optional segmented EDI pre-processor Lambda

import (
	"fmt"
	"log"
	"os"
	"path"
	"sort"
	"strings"

	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsec2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsecr"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslambda"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslogs"
	"github.com/aws/aws-cdk-go/awscdk/v2/awss3"
	awss3n "github.com/aws/aws-cdk-go/awscdk/v2/awss3notifications"
	constructs "github.com/aws/constructs-go/constructs/v10"
	jsii "github.com/aws/jsii-runtime-go"
)

// ediLayoutsDirVariable gates the Lambda: unset or empty builds nothing, and the stack is the
// one it was before the Lambda existed. Set, it is the absolute path in the image of the
// directory the image build installs the layouts in (dockerfiles/Dockerfile.compile_ws, its
// EDI_LAYOUTS_DIR step, which installs them at /edi_layouts).
const ediLayoutsDirVariable = "JETS_EDI_LAYOUTS_DIR"

// ediPreprocessEntrypoint is the binary dockerfiles/Dockerfile.cpipes_native_lambda copies
// into the cpipes Lambda image, built by dockerfiles/Dockerfile.cpipes_builder from
// cdk/jetstore_one/lambdas/edi_preprocess. The image is the one CpipesNativeNodeLambda runs,
// so the layouts travel with the workspace that names them and no other image is built.
const ediPreprocessEntrypoint = "/var/runtime/edi_preprocess"

// EdiLayoutsDirFromEnv reads JETS_EDI_LAYOUTS_DIR. ok is false when it is unset or empty. Any
// other value must be an absolute path, and anything else stops the synth: the Lambda reads it
// inside its image, where a relative path names nothing.
func EdiLayoutsDirFromEnv() (dir string, ok bool, err error) {
	v := os.Getenv(ediLayoutsDirVariable)
	if v == "" {
		return "", false, nil
	}
	if !path.IsAbs(v) {
		return "", false, fmt.Errorf("%s=%q is not an absolute path in the image", ediLayoutsDirVariable, v)
	}
	return path.Clean(v), true, nil
}

// GetS3EdiPrefix is where raw segmented EDI files land: JETS_s3_EDI_PREFIX, or the input
// prefix with /input replaced by /edi_input, as GetS3StagePrefix derives the stage prefix.
func GetS3EdiPrefix() string {
	if p := os.Getenv("JETS_s3_EDI_PREFIX"); p != "" {
		return strings.TrimSuffix(p, "/")
	}
	return strings.Replace(os.Getenv("JETS_s3_INPUT_PREFIX"), "/input", "/edi_input", 1)
}

// GetS3EdiErrorPrefix is where a rejected file goes with its report: JETS_s3_EDI_ERROR_PREFIX,
// or the input prefix with /input replaced by /edi_error.
func GetS3EdiErrorPrefix() string {
	if p := os.Getenv("JETS_s3_EDI_ERROR_PREFIX"); p != "" {
		return strings.TrimSuffix(p, "/")
	}
	return strings.Replace(os.Getenv("JETS_s3_INPUT_PREFIX"), "/input", "/edi_error", 1)
}

// checkEdiPrefixes refuses prefixes of which one is a string prefix of another. The
// notification filters are the prefixes as strings, so an EDI prefix the input prefix is a
// prefix of would also notify the register-key Lambda of every raw file (and S3 refuses two
// overlapping filters for one event type), and an input or error prefix under the EDI prefix
// would notify this Lambda of its own output.
func checkEdiPrefixes(named map[string]string) error {
	var msgs []string
	for a, pa := range named {
		if pa == "" {
			msgs = append(msgs, a+" is empty")
			continue
		}
		for b, pb := range named {
			if a != b && pb != "" && strings.HasPrefix(pb, pa) {
				msgs = append(msgs, fmt.Sprintf("%s %q is a prefix of %s %q", a, pa, b, pb))
			}
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	sort.Strings(msgs)
	return fmt.Errorf("the segmented EDI pre-processor's prefixes overlap: %s", strings.Join(msgs, "; "))
}

// BuildEdiPreprocessLambda builds the segmented EDI pre-processor Lambda, notified of each
// object created under its own prefix, or nothing when JETS_EDI_LAYOUTS_DIR is unset. It reads
// the bucket, the VPC and the security groups, so it is called after those exist.
func (jsComp *JetStoreStackComponents) BuildEdiPreprocessLambda(scope constructs.Construct, stack awscdk.Stack, props *JetstoreOneStackProps) {
	layoutsDir, ok, err := EdiLayoutsDirFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	if !ok {
		return
	}
	repoArn, imageTag := os.Getenv("CPIPES_LAMBDA_ECR_REPO_ARN"), os.Getenv("CPIPES_IMAGE_TAG")
	if repoArn == "" || imageTag == "" {
		log.Fatalf("%s is set, and the pre-processor runs in the cpipes Lambda image: CPIPES_LAMBDA_ECR_REPO_ARN and CPIPES_IMAGE_TAG must name it", ediLayoutsDirVariable)
	}
	ediPrefix, errorPrefix := GetS3EdiPrefix(), GetS3EdiErrorPrefix()
	if err := checkEdiPrefixes(map[string]string{
		"JETS_s3_EDI_PREFIX":       ediPrefix,
		"JETS_s3_EDI_ERROR_PREFIX": errorPrefix,
		"JETS_s3_INPUT_PREFIX":     os.Getenv("JETS_s3_INPUT_PREFIX"),
		"JETS_s3_SCHEMA_TRIGGERS":  GetS3SchemaTriggersPrefix(),
	}); err != nil {
		log.Fatal(err)
	}

	logGroup := awslogs.NewLogGroup(stack, jsii.String("EdiPreprocessLambdaLogGroup"), &awslogs.LogGroupProps{
		Retention: awslogs.RetentionDays_THREE_MONTHS,
	})
	fn := awslambda.NewDockerImageFunction(stack, jsii.String("EdiPreprocessLambda"), &awslambda.DockerImageFunctionProps{
		Code: awslambda.DockerImageCode_FromEcr(awsecr.Repository_FromRepositoryArn(stack, jsii.String("edi-preprocess-image-lambda"),
			jsii.String(repoArn)), &awslambda.EcrImageCodeProps{
			// The image's entrypoint is the native node's; the pre-processor is its own binary,
			// which runs the Lambda runtime interface itself (aws-lambda-go).
			Entrypoint:  jsii.Strings(ediPreprocessEntrypoint),
			TagOrDigest: jsii.String(imageTag),
		}),
		Description: jsii.String("JetStore Lambda pre-processing segmented EDI files into flattened files"),
		// The parser's memory does not grow with the file (17 MB resident on 63 MB and on
		// 630 MB, measured 2026-12-04, see edi_preprocess's defaultMaxFileMB); it is
		// single-threaded, and 2048 MB buys more than one vCPU of Lambda's proportional CPU.
		MemorySize: jsii.Number(2048),
		// The file, its records (1.8 times the file on the fictional standard) and the
		// reports are staged in /tmp.
		EphemeralStorageSize: awscdk.Size_Mebibytes(jsii.Number(10240)),
		Timeout:              awscdk.Duration_Minutes(jsii.Number(15)),
		Environment: &map[string]*string{
			"JETS_BUCKET":              jsComp.SourceBucket.BucketName(),
			"JETS_REGION":              jsii.String(os.Getenv("AWS_REGION")),
			"JETS_S3_KMS_KEY_ARN":      jsii.String(os.Getenv("JETS_S3_KMS_KEY_ARN")),
			"JETS_EDI_LAYOUTS_DIR":     jsii.String(layoutsDir),
			"JETS_EDI_MAX_FILE_MB":     jsii.String(os.Getenv("JETS_EDI_MAX_FILE_MB")),
			"JETS_s3_EDI_PREFIX":       jsii.String(ediPrefix),
			"JETS_s3_EDI_ERROR_PREFIX": jsii.String(errorPrefix),
			"JETS_s3_INPUT_PREFIX":     jsii.String(os.Getenv("JETS_s3_INPUT_PREFIX")),
			"JETS_SENTINEL_FILE_NAME":  jsii.String(os.Getenv("JETS_SENTINEL_FILE_NAME")),
			"ENVIRONMENT":              jsii.String(os.Getenv("ENVIRONMENT")),
		},
		// The bucket only, through the VPC endpoints: no database, no internet.
		Vpc:            jsComp.Vpc,
		VpcSubnets:     jsComp.IsolatedSubnetSelection,
		SecurityGroups: &[]awsec2.ISecurityGroup{jsComp.VpcEndpointsSg},
		LogGroup:       logGroup,
	})
	if phiTagName != nil {
		awscdk.Tags_Of(fn).Add(phiTagName, jsii.String("true"), nil)
	}
	if piiTagName != nil {
		awscdk.Tags_Of(fn).Add(piiTagName, jsii.String("true"), nil)
	}
	if descriptionTagName != nil {
		awscdk.Tags_Of(fn).Add(descriptionTagName, jsii.String("JetStore lambda pre-processing segmented EDI files"), nil)
	}
	// Read and write, which includes s3:List*: a missing output key must read as NotFound,
	// not AccessDenied, for the Lambda's skip of what an earlier attempt wrote.
	jsComp.SourceBucket.GrantReadWrite(fn, nil)
	jsComp.GrantEncryptDecryptExternalKmsKey(fn)
	jsComp.SourceBucket.AddEventNotification(awss3.EventType_OBJECT_CREATED, awss3n.NewLambdaDestination(fn), &awss3.NotificationKeyFilter{
		Prefix: jsii.String(ediPrefix + "/"),
	})
}
