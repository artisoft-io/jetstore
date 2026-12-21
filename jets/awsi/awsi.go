package awsi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/ratelimit"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3Types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/sfn"
)

// This module provides aws integration for JetStore

// *TODO no need to pass bucket and region to this module
var jetstoreOwnBucket, jetstoreOwnRegion, kmsKeyArn string
var jetsS3InputPrefix, jetsS3StagePrefix, jetsS3OutputPrefix, jetsS3SchemaEventsPrefix string

func init() {
	jetsS3InputPrefix = os.Getenv("JETS_s3_INPUT_PREFIX")
	jetsS3StagePrefix = os.Getenv("JETS_s3_STAGE_PREFIX")
	jetsS3OutputPrefix = os.Getenv("JETS_s3_OUTPUT_PREFIX")
	jetsS3SchemaEventsPrefix = os.Getenv("JETS_s3_SCHEMA_TRIGGERS")
	kmsKeyArn = os.Getenv("JETS_S3_KMS_KEY_ARN")
	jetstoreOwnBucket = os.Getenv("JETS_BUCKET")
	jetstoreOwnRegion = os.Getenv("JETS_REGION")
}

func JetStoreInputPrefix() string {
	return jetsS3InputPrefix
}

func JetStoreStagePrefix() string {
	return jetsS3StagePrefix
}

// RunManifestPrefixVariable names the S3 area a completed run's manifest is
// written under, a sibling of the stage prefix rather than a folder of it.
const RunManifestPrefixVariable = "JETS_s3_RUN_MANIFEST_PREFIX"

// JetStoreRunManifestPrefix is where a run manifest is written:
// <prefix>/process_name=<p>/session_id=<s>/run_manifest.json. It is read at
// each call, from JETS_s3_RUN_MANIFEST_PREFIX or, unset, derived as
// RunManifestPrefix says, so a process the stack does not give the variable
// writes to the same place as one it does.
func JetStoreRunManifestPrefix() string {
	return RunManifestPrefix(os.Getenv(RunManifestPrefixVariable), jetsS3InputPrefix, jetsS3StagePrefix)
}

// RunManifestPrefix resolves the run manifest's prefix: explicit, without a
// trailing "/", when it is set; otherwise the input prefix with "/input"
// replaced by "/run_manifests", as the stack derives the stage prefix from it
// ("/stage"). It is not under the stage prefix on purpose: the stage holds a
// run's working data, which a deployment may expire with a lifecycle rule, and
// the manifest is a published document read outside JetStore.
//
// An input prefix with no "/input" in it derives nothing, and the derivation
// would then be the input prefix itself, where a manifest would be taken for an
// input file; the stage prefix is used instead, which is where the manifest was
// written before it had a prefix of its own. A stack refuses that case at
// synth, so only a process run outside one meets it.
func RunManifestPrefix(explicit, inputPrefix, stagePrefix string) string {
	if p := strings.TrimSuffix(explicit, "/"); p != "" {
		return p
	}
	if derived := strings.Replace(inputPrefix, "/input", "/run_manifests", 1); derived != inputPrefix {
		return derived
	}
	return stagePrefix
}

func JetStoreSchemaEventsPrefix() string {
	return jetsS3SchemaEventsPrefix
}

func JetStoreOutputPrefix() string {
	return jetsS3OutputPrefix
}

func JetStoreBucket() string {
	return jetstoreOwnBucket
}

func JetStoreRegion() string {
	return jetstoreOwnRegion
}

func GetPrivateIp() (string, error) {
	resp, err := http.Get(os.Getenv("ECS_CONTAINER_METADATA_URI_V4"))
	if err != nil {
		log.Printf("while http get $ECS_CONTAINER_METADATA_URI_V4: %v", err)
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Printf("while reading resp of http get $ECS_CONTAINER_METADATA_URI_V4: %v", err)
		return "", err
	}
	// log.Println("Got ECS_CONTAINER_METADATA_URI_V4:\n", string(body))
	var data map[string]any
	err = json.Unmarshal(body, &data)
	if err != nil {
		return "", fmt.Errorf("** Invalid JSON from ECS_CONTAINER_METADATA_URI_V4: %v", err)
	}
	result := data["Networks"].([]any)[0].(map[string]any)["IPv4Addresses"].([]any)[0].(string)
	log.Println("Got IPv4Addresses")
	return result, nil
}

func GetConfig() (aws.Config, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*10)
	defer cancel()
	return config.LoadDefaultConfig(ctx)
}

type SecretManagerClient struct {
	smClient *secretsmanager.Client
}

// sanitizeSecretId validates and neutralizes an externally-provided AWS Secrets
// Manager secret identifier to mitigate resource injection (CWE-99). The
// identifier may be either a secret name or an ARN. It rejects empty values,
// control characters, and any character outside the set allowed by AWS for
// secret names and ARNs (alphanumeric and the characters /_+=.@-:).
func sanitizeSecretId(secret string) (string, error) {
	if secret == "" {
		return "", fmt.Errorf("invalid secret id: empty value")
	}
	for _, r := range secret {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '/', r == '_', r == '+', r == '=',
			r == '.', r == '@', r == '-', r == ':':
			// allowed
		default:
			return "", fmt.Errorf("invalid secret id: contains disallowed character")
		}
	}
	return secret, nil
}

func NewSecretManagerClient() (*SecretManagerClient, error) {
	cfg, err := GetConfig()
	if err != nil {
		return nil, fmt.Errorf("while loading aws configuration: %v", err)
	}

	// Create Secrets Manager client
	return &SecretManagerClient{
		smClient: secretsmanager.NewFromConfig(cfg),
	}, nil
}

func (c *SecretManagerClient) GetSecretValue(secret, label string) (string, error) {
	secret, err := sanitizeSecretId(secret)
	if err != nil {
		return "", err
	}
	input := &secretsmanager.GetSecretValueInput{
		SecretId:     aws.String(secret),
		VersionStage: aws.String(label), //  AWSCURRENT, AWSPREVIOUS, AWSPENDING
	}

	result, err := c.smClient.GetSecretValue(context.TODO(), input)
	if err != nil {
		// For a list of exceptions thrown, see
		// https://docs.aws.amazon.com/secretsmanager/latest/apireference/API_GetSecretValue.html
		return "", err
	}

	// Decrypts secret using the associated KMS key.
	return *result.SecretString, nil
}

func (c *SecretManagerClient) GetRandomPassword(excludeCharacters string, length int) (string, error) {
	input := &secretsmanager.GetRandomPasswordInput{
		ExcludeCharacters: aws.String(excludeCharacters),
		PasswordLength:    aws.Int64(int64(length)),
	}
	result, err := c.smClient.GetRandomPassword(context.TODO(), input)
	if err != nil {
		return "", err
	}
	return *result.RandomPassword, nil
}

func (c *SecretManagerClient) DescribeSecret(secret string) (*secretsmanager.DescribeSecretOutput, error) {
	secret, err := sanitizeSecretId(secret)
	if err != nil {
		return nil, err
	}
	input := &secretsmanager.DescribeSecretInput{
		SecretId: aws.String(secret),
	}
	result, err := c.smClient.DescribeSecret(context.TODO(), input)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (c *SecretManagerClient) GetCurrentSecretValue(secret string) (string, error) {
	secret, err := sanitizeSecretId(secret)
	if err != nil {
		return "", err
	}
	input := &secretsmanager.GetSecretValueInput{
		SecretId:     aws.String(secret),
		VersionStage: aws.String("AWSCURRENT"), // VersionStage defaults to AWSCURRENT if unspecified
	}

	result, err := c.smClient.GetSecretValue(context.TODO(), input)
	if err != nil {
		// For a list of exceptions thrown, see
		// https://docs.aws.amazon.com/secretsmanager/latest/apireference/API_GetSecretValue.html
		return "", fmt.Errorf("while getting aws secret value for %s: %v", secret, err)
	}

	// Decrypts secret using the associated KMS key.
	return *result.SecretString, nil
}

func (c *SecretManagerClient) PutSecretValue(secret, value, stageLabel, clientRequestToken string) error {
	secret, err := sanitizeSecretId(secret)
	if err != nil {
		return err
	}
	input := &secretsmanager.PutSecretValueInput{
		SecretId:           aws.String(secret),
		ClientRequestToken: aws.String(clientRequestToken),
		SecretString:       aws.String(value),
		VersionStages:      []string{stageLabel},
	}
	_, err = c.smClient.PutSecretValue(context.TODO(), input)
	return err
}

func (c *SecretManagerClient) UpdateSecretVersionStage(secret, stageLabel, moveToVersion,
	removeFromVersion string) error {
	input := &secretsmanager.UpdateSecretVersionStageInput{
		SecretId:            aws.String(secret),
		VersionStage:        aws.String(stageLabel),
		MoveToVersionId:     aws.String(moveToVersion),
		RemoveFromVersionId: aws.String(removeFromVersion),
	}
	_, err := c.smClient.UpdateSecretVersionStage(context.TODO(), input)
	return err
}

func GetCurrentSecretValue(secret string) (string, error) {
	c, err := NewSecretManagerClient()
	if err != nil {
		return "", err
	}
	return c.GetCurrentSecretValue(secret)
}

func GetDsnFromJson(dsnJson string, useLocalhost bool, poolSize int) (string, error) {
	// Check if json is empty, if so return dsn empty
	if dsnJson == "" {
		return "", nil
	}
	// parse the json into the map m
	m := make(map[string]any)
	err := json.Unmarshal([]byte(dsnJson), &m)
	if err != nil {
		return "", fmt.Errorf("while umarshaling dsn json: %v", err)
	}
	// log.Println(m)
	if !useLocalhost {
		_, useLocalhost = os.LookupEnv("USING_SSH_TUNNEL")
	}
	if useLocalhost {
		m["host"] = "localhost"
		log.Println("LOCAL TESTING using ssh tunnel (expecting ssh tunnel open)")
	}
	if poolSize == 0 {
		poolSize = 10
	}
	dsn := fmt.Sprintf("postgresql://%s:%s@%s:%.0f/postgres?pool_max_conns=%d",
		m["username"].(string),
		url.QueryEscape(m["password"].(string)),
		m["host"].(string),
		m["port"].(float64),
		poolSize)
	return dsn, nil
}

func GetDsnFromSecret(secret string, useLocalhost bool, poolSize int) (string, error) {
	secretString, err := GetCurrentSecretValue(secret)
	if err != nil {
		return "", fmt.Errorf("while calling GetSecretValue: %v", err)
	}

	dsn, err := GetDsnFromJson(secretString, useLocalhost, poolSize)
	if err != nil {
		return "", fmt.Errorf("while calling GetDsnFromJson: %v", err)
	}
	return dsn, nil
}

type S3Object struct {
	Key  string
	Size int64
}

// NewS3Client returns the process's S3 client for the deployment's region,
// creating it on first use. An s3.Client is safe for concurrent use, and its
// credentials refresh on their own.
//
// Until 2026-11-27 every call made a new client, and with it a new HTTP
// transport. A transport keeps its idle connections open for 90 seconds after
// its last request (the SDK's IdleConnTimeout), up to ten per host, and a
// transport nobody holds any more is not closed when it is collected, so each
// upload or download left its connections, and their file descriptors, open
// for a minute and a half after it returned. A process sending many objects in
// that time (a partition writer streaming each partition through
// UploadToS3FromReader, say) could run out of file descriptors. One client
// shares one connection pool.
//
// Sharing a client also shares the SDK's retry quota, a token bucket each
// retry draws on and each failure empties faster; a burst of throttling
// across all of a process's sends would empty one shared bucket sooner than
// the separate ones it had, and the SDK would then stop retrying at all. So
// the shared client's retryer has no quota (ratelimit.None): the SDK still
// retries each request with its own backoff and attempt limit, and RetrySend
// bounds the rest.
func NewS3Client() (*s3.Client, error) {
	s3ClientMu.Lock()
	defer s3ClientMu.Unlock()
	if s3ClientShared != nil {
		return s3ClientShared, nil
	}
	cfg, err := config.LoadDefaultConfig(context.TODO(), config.WithRegion(jetstoreOwnRegion),
		config.WithRetryer(func() aws.Retryer {
			return retry.NewStandard(func(o *retry.StandardOptions) { o.RateLimiter = ratelimit.None })
		}))
	if err != nil {
		return nil, fmt.Errorf("while loading aws configuration: %v", err)
	}
	// Create a s3 client
	s3ClientShared = s3.NewFromConfig(cfg)
	return s3ClientShared, nil
}

// s3ClientShared is the client NewS3Client returns, once made; a failure to
// make it is not kept, so the next call tries again.
var (
	s3ClientMu     sync.Mutex
	s3ClientShared *s3.Client
)

// GetObjectSize gets the size of the object in bytes
// Does up to 4 attempts in case of failure
// An empty bucket or the jetstore_bucket sentinel means the deployment's own
// bucket, as for every other reader in this package.
func GetObjectSize(s3Client *s3.Client, s3bucket string, key string) (int64, error) {
	if IsJetStoreBucket(s3bucket) {
		s3bucket = jetstoreOwnBucket
	}
	params := &s3.GetObjectAttributesInput{
		Bucket: aws.String(s3bucket),
		Key:    aws.String(key),
		ObjectAttributes: []s3Types.ObjectAttributes{
			s3Types.ObjectAttributesObjectSize,
		},
	}
	sleepDuration := 500 * time.Millisecond
	retry := 0

do_retry:
	result, err := s3Client.GetObjectAttributes(context.TODO(), params)
	if err != nil {
		if retry < 4 && !strings.Contains(err.Error(), "context canceled") {
			log.Printf(
				"Got error in s3Client.GetObjectAttributes '%v' for part %s (retrying)", err, key)
			retry++
			time.Sleep(sleepDuration)
			sleepDuration *= 2
			goto do_retry
		}
		return 0, fmt.Errorf("while getting partition size (after 4 attempts): %v", err)
	}
	return *result.ObjectSize, nil
}

// ListObjects lists the objects in a bucket with prefix if not nil.
// Read from externalBucket if not empty, otherwise read from jetstore default bucket
func ListS3Objects(externalBucket string, prefix *string) ([]*S3Object, error) {
	s3Client, err := NewS3Client()
	if err != nil {
		return nil, fmt.Errorf("while creating s3 client: %v", err)
	}
	return ListS3ObjectsV2(s3Client, externalBucket, prefix)
}

// ListObjects lists the objects in a bucket with prefix if not nil.
// Read from externalBucket if not empty, otherwise read from jetstore default bucket
func ListS3ObjectsV2(s3Client *s3.Client, externalBucket string, prefix *string) ([]*S3Object, error) {
	if IsJetStoreBucket(externalBucket) {
		externalBucket = jetstoreOwnBucket
	}

	// Validate the externally-provided prefix (CWE-73).
	var cleanedPrefix *string
	if prefix != nil {
		cleaned, err := utils.SanitizeS3Prefix(*prefix)
		if err != nil {
			return nil, err
		}
		cleanedPrefix = &cleaned
	}

	// Download the keys
	keys := make([]*S3Object, 0)
	var token *string
	isTruncated := true
	for isTruncated {
		result, err := s3Client.ListObjectsV2(context.TODO(), &s3.ListObjectsV2Input{
			Bucket:            aws.String(externalBucket),
			Prefix:            cleanedPrefix,
			MaxKeys:           aws.Int32(500),
			ContinuationToken: token,
		})
		if err != nil {
			err = fmt.Errorf("while listing objects from bucket '%v': %v", externalBucket, err)
			log.Println(err)
			return nil, err
		}
		for i := range result.Contents {
			// Skip the directories
			if !strings.HasSuffix(*result.Contents[i].Key, "/") {
				keys = append(keys, &S3Object{
					Key:  *result.Contents[i].Key,
					Size: *result.Contents[i].Size,
				})
			}
		}
		isTruncated = *result.IsTruncated
		token = result.NextContinuationToken
	}
	return keys, nil
}

// CountS3ObjectsResult holds the result of counting S3 objects
// It also returns the key of one of the objects found, and its size, for convenience
type CountS3ObjectsResult struct {
	Count               int64
	FileKey4Headers     string
	FileKey4HeadersSize int64
}

// CountS3ObjectsWithPrefix counts non-"folder" objects in the given bucket matching the prefix,
// and skips any objects with size 0. If externalBucket is empty, it uses the JetStore default bucket.

func CountS3ObjectsWithPrefix(s3Client *s3.Client, externalBucket, prefix string) (*CountS3ObjectsResult, error) {
	if IsJetStoreBucket(externalBucket) {
		externalBucket = jetstoreOwnBucket
	}

	// Validate the externally-provided prefix (CWE-73).
	prefix, err := utils.SanitizeS3Prefix(prefix)
	if err != nil {
		return nil, err
	}

	var count int64
	p := s3.NewListObjectsV2Paginator(s3Client, &s3.ListObjectsV2Input{
		Bucket: aws.String(externalBucket),
		Prefix: aws.String(prefix),
	})

	var fileKey string
	var fileSize int64
	for p.HasMorePages() {
		out, err := p.NextPage(context.TODO())
		if err != nil {
			return nil, fmt.Errorf("while listing objects from bucket '%s': %v", externalBucket, err)
		}
		for _, obj := range out.Contents {
			// Skip common-prefix "folders" and zero-sized objects
			if strings.HasSuffix(aws.ToString(obj.Key), "/") || aws.ToInt64(obj.Size) == 0 {
				continue
			}
			fileSize = aws.ToInt64(obj.Size)
			fileKey = aws.ToString(obj.Key)
			count++
		}
	}
	return &CountS3ObjectsResult{
		Count:               count,
		FileKey4Headers:     fileKey,
		FileKey4HeadersSize: fileSize,
	}, nil
}

// CountS3Objects is a convenience wrapper that creates a client and uses the default bucket.
func CountS3Objects(prefix string) (*CountS3ObjectsResult, error) {
	s3Client, err := NewS3Client()
	if err != nil {
		return nil, fmt.Errorf("while creating s3 client: %v", err)
	}
	return CountS3ObjectsWithPrefix(s3Client, "", prefix)
}

// Download obj from s3 into fileHd (must be writable), return size of download in bytes
func DownloadFromS3(bucket, region, objKey string, fileHd *os.File) (int64, error) {
	s3Client, err := NewS3Client()
	if err != nil {
		return 0, fmt.Errorf("while creating s3 client: %v", err)
	}

	// Download the object
	downloader := transfermanager.New(s3Client)
	doo, err := downloader.DownloadObject(context.TODO(), &transfermanager.DownloadObjectInput{
		Bucket:   &bucket,
		Key:      &objKey,
		WriterAt: fileHd,
	}, func(o *transfermanager.Options) {
		o.PartSizeBytes = 10 * 1024 * 1024 // 10 MB
		o.Concurrency = 10
		o.GetObjectType = types.GetObjectParts
	})
	if err != nil {
		return 0, fmt.Errorf("failed to download file from s3 bucket '%s': %v", bucket, err)
	}
	return *doo.ContentLength, nil
}

func NewDownloader(region string) (*transfermanager.Client, error) {
	s3Client, err := NewS3Client()
	if err != nil {
		return nil, fmt.Errorf("while creating s3 client: %v", err)
	}
	return transfermanager.New(s3Client), nil
}

// Use a shared Downloader to download obj from s3 into fileHd (must be writable), return size of download in bytes
func DownloadFromS3v2(downloader *transfermanager.Client, bucket, objKey string, byteRange *string, fileHd *os.File) (int64, error) {

	var doo *transfermanager.DownloadObjectOutput
	var err error
	if byteRange != nil {
		log.Printf("Downloading s3 object '%s' from bucket '%s' with byte range '%s'", objKey, bucket, *byteRange)
		doo, err = downloader.DownloadObject(context.TODO(), &transfermanager.DownloadObjectInput{
			Bucket:   &bucket,
			Key:      &objKey,
			Range:    byteRange,
			WriterAt: fileHd,
		}, func(o *transfermanager.Options) {
			o.PartSizeBytes = 10 * 1024 * 1024 // 10 MB
			o.Concurrency = 10
			o.GetObjectType = types.GetObjectRanges
		})
	} else {
		log.Printf("Downloading s3 object '%s' from bucket '%s'", objKey, bucket)
		doo, err = downloader.DownloadObject(context.TODO(), &transfermanager.DownloadObjectInput{
			Bucket:   &bucket,
			Key:      &objKey,
			WriterAt: fileHd,
		}, func(o *transfermanager.Options) {
			o.PartSizeBytes = 10 * 1024 * 1024 // 10 MB
			o.Concurrency = 10
			o.GetObjectType = types.GetObjectParts
		})
	}
	if err != nil {
		return 0, fmt.Errorf("failed to download file from s3 bucket '%s': %v", bucket, err)
	}
	return *doo.ContentLength, nil
}

// Use a shared Downloader to download obj from s3 into w
// using concurrent GET requests. The int64 returned is the size of the object downloaded
// in bytes.
//
// The w io.WriterAt can be satisfied by an os.File to do multipart concurrent
// downloads, or in memory []byte wrapper using WriteAtBuffer. In case you download
// files into memory do not forget to pre-allocate memory to avoid additional allocations
// and GC runs.
//
// Example:
//
//	// pre-allocate in memory buffer, where n is the expected object size
//	w := awsi.NewWriteAtBuffer(make([]byte, 0, n))
//	// read the body from w.Bytes(), which grows to what was downloaded:
//	// the buffer passed in is not the body when the object is larger than n
func DownloadFromS3WithRetry(downloader *transfermanager.Client, bucket, objKey string, byteRange *string, w io.WriterAt) (int64, error) {
	return DownloadVersionFromS3WithRetry(downloader, bucket, objKey, "", byteRange, w)
}

// DownloadVersionFromS3WithRetry is DownloadFromS3WithRetry for one version of
// the object. An empty versionId downloads the current version.
func DownloadVersionFromS3WithRetry(downloader *transfermanager.Client, bucket, objKey, versionId string,
	byteRange *string, w io.WriterAt) (int64, error) {
	var (
		n   int64
		err error
	)
	input := &transfermanager.DownloadObjectInput{
		Bucket:   &bucket,
		Key:      &objKey,
		Range:    byteRange,
		WriterAt: w,
	}
	if versionId != "" {
		input.VersionID = &versionId
	}
	getObjectType := types.GetObjectParts
	if byteRange != nil {
		getObjectType = types.GetObjectRanges
	}
	retry := 0
do_retry:
	// Download the object
	var doo *transfermanager.DownloadObjectOutput
	doo, err = downloader.DownloadObject(context.TODO(), input, func(o *transfermanager.Options) {
		o.PartSizeBytes = 10 * 1024 * 1024 // 10 MB
		o.Concurrency = 10
		o.GetObjectType = getObjectType
	})
	if err != nil {
		if retry < 6 {
			retry++
			time.Sleep(time.Duration(500*retry) * time.Millisecond)
			goto do_retry
		}
		return n, fmt.Errorf("failed to download s3 file 's3://%s/%s': %v", bucket, objKey, err)
	}
	return *doo.ContentLength, nil
}

// upload object to S3, reading the obj from fileHd (from current position to EOF)
//
// The send is retried (RetrySend) from that position when fileHd can seek, as
// a file opened for reading can, and made once when it cannot.
func UploadToS3(bucket, region, objKey string, fileHd *os.File) error {
	s3Client, err := NewS3Client()
	if err != nil {
		return fmt.Errorf("while creating s3 client: %v", err)
	}
	body, canRetry := fileBody(fileHd)
	return uploadToS3(s3Client, bucket, objKey, body, canRetry)
}

// upload object to S3, reading the obj from reader (from current position to EOF)
//
// The send is retried (RetrySend) from that position when reader is an
// io.Seeker, as a bytes.Reader or a file is, and made once when it is not, as
// with a pipe: a retry of a body already partly read would send the rest of it
// as the whole object.
func UploadToS3FromReader(externalBucket, objKey string, reader io.Reader) error {
	s3Client, err := NewS3Client()
	if err != nil {
		return fmt.Errorf("while creating s3 client: %v", err)
	}
	body, canRetry := readerBody(reader)
	return uploadToS3(s3Client, externalBucket, objKey, body, canRetry)
}

// fileBody is the body UploadToS3 sends: fileHd from its current position,
// rewound to it before each attempt when fileHd can seek.
func fileBody(fileHd *os.File) (body func() (io.Reader, error), canRetry bool) {
	start, err := fileHd.Seek(0, io.SeekCurrent)
	if err != nil {
		return func() (io.Reader, error) { return bufio.NewReader(fileHd), nil }, false
	}
	return func() (io.Reader, error) {
		if _, err := fileHd.Seek(start, io.SeekStart); err != nil {
			return nil, err
		}
		return bufio.NewReader(fileHd), nil
	}, true
}

// readerBody is the body UploadToS3FromReader sends: reader from its current
// position, rewound to it before each attempt when reader is an io.Seeker.
func readerBody(reader io.Reader) (body func() (io.Reader, error), canRetry bool) {
	if seeker, ok := reader.(io.Seeker); ok {
		if start, err := seeker.Seek(0, io.SeekCurrent); err == nil {
			return func() (io.Reader, error) {
				if _, err := seeker.Seek(start, io.SeekStart); err != nil {
					return nil, err
				}
				return reader, nil
			}, true
		}
	}
	return func() (io.Reader, error) { return reader, nil }, false
}

// uploadToS3 puts the object body returns at objKey. body is called once per
// attempt and returns the body from its start; canRetry says whether it can be
// called more than once.
func uploadToS3(s3Client *s3.Client, externalBucket, objKey string, body func() (io.Reader, error), canRetry bool) error {
	// check if we write to an external bucket
	if IsJetStoreBucket(externalBucket) {
		externalBucket = jetstoreOwnBucket
	}

	// Create an uploader with the client and custom options
	uploader := transfermanager.New(s3Client, func(o *transfermanager.Options) {
		o.PartSizeBytes = 64 * 1024 * 1024
		o.Concurrency = 10
	})
	send := func() error {
		reader, err := body()
		if err != nil {
			return fmt.Errorf("while rewinding the body to send: %w", err)
		}
		putObjInput := &transfermanager.UploadObjectInput{
			Bucket: &externalBucket,
			Key:    &objKey,
			Body:   reader,
		}
		if len(kmsKeyArn) > 0 {
			putObjInput.ServerSideEncryption = types.ServerSideEncryptionAwsKms
			putObjInput.SSEKMSKeyID = &kmsKeyArn
		}
		_, err = uploader.UploadObject(context.TODO(), putObjInput, func(o *transfermanager.Options) {
			o.PartSizeBytes = 64 * 1024 * 1024
			o.Concurrency = 10
		})
		return err
	}
	var err error
	if canRetry {
		err = RetrySend(context.TODO(), fmt.Sprintf("s3://%s/%s", externalBucket, objKey), send)
	} else {
		err = send()
	}
	if err != nil {
		return fmt.Errorf("failed to upload file to s3 bucket '%s': %w", externalBucket, err)
	}
	return nil
}

// upload buf to S3, reading the obj from in-memory buffer
func UploadBufToS3(bucket, objKey string, buf []byte) error {
	return UploadToS3FromReader(bucket, objKey, bytes.NewReader(buf))
}

// download buf from S3, returning the obj
//
// **A missing object is answered at once and recognisably** (2026-10-01). This retried every failure six times, sleeping 0.5 s to 3 s,
// so a key that does not exist took about 10.5 s to report, and it flattened the
// SDK's typed error with %v, so nothing upstream could tell "no such object" from
// "the read failed" except by matching text. A missing key is not transient --
// S3 answers it definitively -- so it is returned on the first attempt, and every
// error is wrapped with %w so IsNoSuchKey sees through it. The Pipeline Status
// screen's Get Run Manifest is the caller that needed it: a manifest exists for
// completed cpipes runs only, so its absence is an ordinary answer.
func DownloadBufFromS3(objKey string) ([]byte, error) {
	s3Client, err := NewS3Client()
	if err != nil {
		return nil, fmt.Errorf("while creating s3 client: %v", err)
	}
	// Download the object
	downloader := transfermanager.New(s3Client)
	return downloadWithRetry(func() ([]byte, error) {
		// pre-allocate in memory buffer, where n is the object size
		buf := make([]byte, 2048)
		// wrap with WriteAtBuffer
		w := NewWriteAtBuffer(buf)
		_, err := downloader.DownloadObject(context.TODO(), &transfermanager.DownloadObjectInput{
			Bucket:   &jetstoreOwnBucket,
			Key:      &objKey,
			WriterAt: w,
		}, func(o *transfermanager.Options) {
			o.PartSizeBytes = 10 * 1024 * 1024 // 10 MB
			o.Concurrency = 10
			o.GetObjectType = types.GetObjectParts
		})
		if err != nil {
			return nil, err
		}
		return bytes.TrimRightFunc(w.Bytes(), func(r rune) bool { return r == '\x00' }), nil
	}, time.Sleep, fmt.Sprintf("s3://%s/%s", jetstoreOwnBucket, objKey))
}

// downloadWithRetry runs one download attempt up to seven times, sleeping
// 500 ms x the retry number between them -- the schedule DownloadBufFromS3 always
// had -- except that a missing object is returned after the first. The attempt
// and the sleep are parameters so the schedule can be tested without S3.
func downloadWithRetry(attempt func() ([]byte, error), sleep func(time.Duration), location string) ([]byte, error) {
	for retry := 0; ; retry++ {
		buf, err := attempt()
		if err == nil {
			return buf, nil
		}
		if IsNoSuchKey(err) || retry >= 6 {
			return nil, fmt.Errorf("failed to download s3 file '%s': %w", location, err)
		}
		sleep(time.Duration(500*(retry+1)) * time.Millisecond)
	}
}

// IsNoSuchKey reports whether err, however wrapped, is S3's answer that the
// object does not exist: NoSuchKey from GetObject, or NotFound from a HeadObject.
//
// It asks for the error code rather than for *s3Types.NoSuchKey, because the
// transfer manager may reach the object through either call and the two report
// absence under different types; every SDK API error carries ErrorCode(). An
// interface target for errors.As needs no import of smithy-go.
//
// Only meaningful where the caller may list the bucket: without s3:ListBucket S3
// reports a missing key as AccessDenied, which this deliberately does not match.
// The JetStore task role has it (SourceBucket.GrantReadWrite in the CDK).
func IsNoSuchKey(err error) bool {
	var apiErr interface{ ErrorCode() string }
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.ErrorCode() {
	case "NoSuchKey", "NotFound":
		return true
	}
	return false
}

func StartExecution(stateMachineARN string, stateMachineInput map[string]any, name string) (string, error) {
	// Load the SDK's configuration from environment and shared config, and
	// create the client with this.
	cfg, err := config.LoadDefaultConfig(context.TODO())
	if err != nil {
		return "", fmt.Errorf("while load SDK configuration: %v", err)
	}

	smInputJson, err := json.Marshal(stateMachineInput)
	if err != nil {
		return "", fmt.Errorf("while marshalling smInput: %v", err)
	}
	smInputStr := string(smInputJson)

	// Generate a name for the execution
	if name == "" {
		name = strconv.FormatInt(time.Now().UnixMilli(), 10)
	}
	log.Println("Start Machine Exec Name is:", name)

	// Set the parameters for starting a process
	params := &sfn.StartExecutionInput{
		StateMachineArn: &stateMachineARN,
		Input:           &smInputStr,
		Name:            &name,
	}

	// Step Function client
	client := sfn.NewFromConfig(cfg)
	_, err = client.StartExecution(context.TODO(), params)
	if err != nil {
		return "", fmt.Errorf("while calling StartExecution: %v", err)
	}
	return name, nil
}
