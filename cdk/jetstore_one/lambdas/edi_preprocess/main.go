// Command edi_preprocess is the optional Lambda that pre-processes segmented
// EDI files: notified of each file landing under its own prefix, it parses the
// file with the layout jets/edi/segmented selects from the installed layouts,
// and writes one flattened CSV file per record type under the normal input
// prefix, with the object type the layout names, and a control report beside
// them. The normal registration then registers those files. A file that is
// rejected goes whole to an error prefix with its report. See process.
//
// It is built into the cpipes Lambda image and deployed only when the stack's
// JETS_EDI_LAYOUTS_DIR names the directory the image build installs the
// layouts in (cdk/jetstore_one/stack/build_edi_preprocess_lambda.go).
//
// Environment:
//
//	JETS_BUCKET, JETS_REGION, JETS_S3_KMS_KEY_ARN  the bucket, as for every Lambda
//	JETS_EDI_LAYOUTS_DIR      the layouts directory, read once at start
//	JETS_s3_EDI_PREFIX        where raw files land
//	JETS_s3_EDI_ERROR_PREFIX  where rejected files go
//	JETS_s3_INPUT_PREFIX      the normal input prefix
//	JETS_SENTINEL_FILE_NAME   optional, as for the register-key Lambda
//	JETS_EDI_MAX_FILE_MB      the size above which a file is refused unread
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/edi/segmented"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// defaultMaxFileMB is JETS_EDI_MAX_FILE_MB's default. Measured 2026-12-04 with
// edi_layout parse on files of the fictional standard of jets/edi/segmented's
// tests, on one workstation core: 63 MB in 7.1 to 7.2 s, 630 MB in 72.7 s
// (8.7 MB/s, records written), peak resident memory 17 MB whatever the size,
// and record files 1.8 times the input. 2 GB is about 4 minutes of parsing at
// that rate, a quarter of the Lambda's 15 minutes, and 2 GB in, 3.6 GB of
// records and the reports fit the 10 GB of ephemeral storage. A layout with
// more columns per record writes more than 1.8 times its input.
const defaultMaxFileMB = 2048

func main() {
	utils.UseJetStoreLogger()
	if len(os.Args) > 1 {
		// edi_preprocess check-layouts <dir>, run by Dockerfile.compile_ws over the
		// layouts it installs, so a layout set the Lambda would refuse at its start
		// fails the image build instead.
		if len(os.Args) != 3 || os.Args[1] != "check-layouts" {
			fmt.Fprintln(os.Stderr, "usage: edi_preprocess check-layouts <layouts directory>")
			os.Exit(2)
		}
		os.Exit(checkLayouts(os.Args[2], os.Stdout))
	}
	cfg, lib, err := setup()
	if err != nil {
		log.Panicf("edi_preprocess: %v", err)
	}
	s3Client, err := awsi.NewS3Client()
	if err != nil {
		log.Panicf("edi_preprocess: %v", err)
	}
	st := &s3Store{client: s3Client, bucket: os.Getenv("JETS_BUCKET")}
	log.Printf("edi_preprocess ready: %d layouts from %s, raw files under %s/", len(lib.Layouts()), os.Getenv("JETS_EDI_LAYOUTS_DIR"), cfg.EdiPrefix)
	lambda.Start(func(ctx context.Context, event events.S3Event) error {
		for _, record := range event.Records {
			key, err := url.QueryUnescape(record.S3.Object.Key)
			if err != nil {
				return fmt.Errorf("while unescaping %s: %w", record.S3.Object.Key, err)
			}
			if err := process(ctx, cfg, st, lib, key, record.S3.Object.Size); err != nil {
				return fmt.Errorf("while pre-processing %s: %w", key, err)
			}
		}
		return nil
	})
}

// checkLayouts loads the layouts in dir as the Lambda does, prints every
// finding, and returns 0 when they load and there is at least one.
func checkLayouts(dir string, out io.Writer) int {
	lib, findings, err := segmented.LoadLibrary(os.DirFS(dir))
	for _, name := range sortedNames(findings) {
		for _, f := range findings[name] {
			fmt.Fprintf(out, "%s: %s %s %s: %s\n", name, f.Severity, f.Code, f.Path, f.Message)
		}
	}
	switch {
	case err != nil:
		fmt.Fprintf(out, "the layouts in %s cannot be loaded: %v\n", dir, err)
		return 1
	case len(lib.Layouts()) == 0:
		fmt.Fprintf(out, "no layout (*%s) in %s\n", segmented.LayoutSuffix, dir)
		return 1
	}
	fmt.Fprintf(out, "%d layouts in %s: %s\n", len(lib.Layouts()), dir, strings.Join(lib.Layouts(), ", "))
	return 0
}

func sortedNames[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// setup reads the environment and loads the layouts. Any error stops the
// Lambda at its start, before it reads a file.
func setup() (*config, *segmented.Library, error) {
	cfg := &config{
		EdiPrefix:   strings.TrimSuffix(os.Getenv("JETS_s3_EDI_PREFIX"), "/"),
		InputPrefix: strings.TrimSuffix(os.Getenv("JETS_s3_INPUT_PREFIX"), "/"),
		ErrorPrefix: strings.TrimSuffix(os.Getenv("JETS_s3_EDI_ERROR_PREFIX"), "/"),
		Sentinel:    os.Getenv("JETS_SENTINEL_FILE_NAME"),
		MaxBytes:    defaultMaxFileMB << 20,
		WorkDir:     os.TempDir(),
	}
	if v := os.Getenv("JETS_EDI_MAX_FILE_MB"); v != "" {
		mb, err := strconv.ParseInt(v, 10, 64)
		if err != nil || mb <= 0 {
			return nil, nil, fmt.Errorf("JETS_EDI_MAX_FILE_MB=%q is not a positive number of megabytes", v)
		}
		cfg.MaxBytes = mb << 20
	}
	if os.Getenv("JETS_BUCKET") == "" {
		return nil, nil, fmt.Errorf("JETS_BUCKET is not set")
	}
	if err := checkPrefixes(map[string]string{
		"JETS_s3_EDI_PREFIX":       cfg.EdiPrefix,
		"JETS_s3_INPUT_PREFIX":     cfg.InputPrefix,
		"JETS_s3_EDI_ERROR_PREFIX": cfg.ErrorPrefix,
	}); err != nil {
		return nil, nil, err
	}
	dir := os.Getenv("JETS_EDI_LAYOUTS_DIR")
	if dir == "" {
		return nil, nil, fmt.Errorf("JETS_EDI_LAYOUTS_DIR is not set")
	}
	lib, findings, err := segmented.LoadLibrary(os.DirFS(dir))
	if err != nil {
		for name, fs := range findings {
			for _, f := range fs {
				log.Printf("%s: %s %s %s: %s", name, f.Severity, f.Code, f.Path, f.Message)
			}
		}
		return nil, nil, fmt.Errorf("while loading the layouts in %s: %w", dir, err)
	}
	if len(lib.Layouts()) == 0 {
		return nil, nil, fmt.Errorf("no layout (*%s) in %s", segmented.LayoutSuffix, dir)
	}
	return cfg, lib, nil
}

// s3Store is the bucket the Lambda reads and writes.
type s3Store struct {
	client *s3.Client
	bucket string
}

func (s *s3Store) Exists(ctx context.Context, key string) (bool, error) {
	_, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	switch {
	case err == nil:
		return true, nil
	case awsi.IsNoSuchKey(err):
		return false, nil
	}
	return false, fmt.Errorf("while checking for %s: %w", key, err)
}

func (s *s3Store) Download(_ context.Context, key, local string) error {
	f, err := os.Create(local)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := awsi.DownloadFromS3(s.bucket, "", key, f); err != nil {
		return err
	}
	return f.Close()
}

func (s *s3Store) Upload(_ context.Context, key, local string) error {
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	return awsi.UploadToS3(s.bucket, "", key, f)
}
