// Package s3store is the hub transport's Store over an S3 bucket: the hub's own,
// or a spoke's parent hub's, in another account and possibly another region.
package s3store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/ratelimit"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// API is the part of the S3 client the Store calls, so a test can stand in for it.
type API interface {
	PutObject(ctx context.Context, in *s3.PutObjectInput, opts ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	GetObject(ctx context.Context, in *s3.GetObjectInput, opts ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	ListObjectsV2(ctx context.Context, in *s3.ListObjectsV2Input, opts ...func(*s3.Options)) (*s3.ListObjectsV2Output, error)
}

// Store is a transport.Store over one bucket.
//
// It does not use awsi's upload and download functions, for two reasons. They
// encrypt with the deployment's own key, JETS_S3_KMS_KEY_ARN, which a hub in
// another account cannot use: the hub's bucket is encrypted with S3's own keys
// (SSE-S3), so a spoke needs no grant on a key of the hub's. And they cannot
// refuse to overwrite. It does use awsi's retry (awsi.RetrySend), on the errors
// awsi.IsRetryableSendError retries, and awsi.IsNoSuchKey.
type Store struct {
	api    API
	bucket string
}

var _ transport.Store = (*Store)(nil)

// New returns a Store over bucket in region, with the credentials of the
// process: the task role, on an ECS task. An empty region is the stack's own
// (awsi.JetStoreRegion). The client's retryer has no retry quota, as
// awsi.NewS3Client's has not, so a burst of throttling does not stop the SDK
// retrying.
func New(ctx context.Context, bucket, region string) (*Store, error) {
	if err := transport.ValidateBucketName(bucket); err != nil {
		return nil, err
	}
	if region == "" {
		region = awsi.JetStoreRegion()
	}
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region),
		config.WithRetryer(func() aws.Retryer {
			return retry.NewStandard(func(o *retry.StandardOptions) { o.RateLimiter = ratelimit.None })
		}))
	if err != nil {
		return nil, fmt.Errorf("while loading aws configuration: %v", err)
	}
	return NewWithAPI(s3.NewFromConfig(cfg), bucket), nil
}

// NewWithAPI returns a Store over bucket through api.
func NewWithAPI(api API, bucket string) *Store {
	return &Store{api: api, bucket: bucket}
}

// Bucket is the Store's bucket.
func (s *Store) Bucket() string { return s.bucket }

// errorCode is an SDK error's code, however wrapped, or "".
func errorCode(err error) string {
	var apiErr interface{ ErrorCode() string }
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}

// Put implements transport.Store. The object is written only if none is at
// the key (If-None-Match: *), which S3 refuses with PreconditionFailed when one
// is; the hub's bucket policy also refuses a spoke's write without it. The
// object is encrypted with SSE-S3.
//
// A send that fails in a way that may still have written the object (a timeout,
// say) is retried, and the retry is then refused because the first attempt's
// object is there. A key is made with a 48-bit random part (transport.NewName),
// so that object is this Put's: a refusal after the first attempt is taken as
// the first attempt's success, and logged.
func (s *Store) Put(ctx context.Context, key string, body []byte) error {
	if err := transport.CheckPut(key, body); err != nil {
		return err
	}
	attempt := 0
	exists := false
	err := awsi.RetrySend(ctx, fmt.Sprintf("s3://%s/%s", s.bucket, key), func() error {
		attempt++
		_, err := s.api.PutObject(ctx, &s3.PutObjectInput{
			Bucket:               aws.String(s.bucket),
			Key:                  aws.String(key),
			Body:                 bytes.NewReader(body),
			ContentLength:        aws.Int64(int64(len(body))),
			ContentType:          aws.String("application/json"),
			IfNoneMatch:          aws.String("*"),
			ServerSideEncryption: s3types.ServerSideEncryptionAes256,
		})
		if errorCode(err) == "PreconditionFailed" {
			exists = true
			return nil
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("while writing s3://%s/%s: %w", s.bucket, key, err)
	}
	if exists {
		if attempt == 1 {
			return transport.ErrExists
		}
		log.Printf("hub transport: s3://%s/%s was there on attempt %d, written by an earlier attempt of the same put", s.bucket, key, attempt)
	}
	return nil
}

// Get implements transport.Store. A missing key is ErrNotFound only where the
// caller may list the key's prefix: without s3:ListBucket, S3 answers
// AccessDenied for a missing key (awsi.IsNoSuchKey), and Get returns that.
func (s *Store) Get(ctx context.Context, key string) ([]byte, error) {
	if _, err := transport.ParseKey(key); err != nil {
		return nil, err
	}
	var body []byte
	err := awsi.RetrySend(ctx, fmt.Sprintf("s3://%s/%s", s.bucket, key), func() error {
		out, err := s.api.GetObject(ctx, &s3.GetObjectInput{
			Bucket: aws.String(s.bucket),
			Key:    aws.String(key),
		})
		if err != nil {
			return err
		}
		defer out.Body.Close()
		if out.ContentLength != nil && *out.ContentLength > transport.MaxObjectBytes {
			return transport.ErrTooLarge
		}
		body, err = transport.ReadBounded(out.Body)
		return err
	})
	switch {
	case err == nil:
		return body, nil
	case errors.Is(err, transport.ErrTooLarge):
		return nil, transport.ErrTooLarge
	case awsi.IsNoSuchKey(err):
		return nil, transport.ErrNotFound
	}
	return nil, fmt.Errorf("while reading s3://%s/%s: %w", s.bucket, key, err)
}

// List implements transport.Store, with one ListObjectsV2 call: S3 lists keys
// in ascending order of their bytes, and StartAfter starts after a key.
func (s *Store) List(ctx context.Context, prefix, after string, limit int) ([]string, bool, error) {
	limit, err := transport.CheckList(prefix, after, limit)
	if err != nil {
		return nil, false, err
	}
	in := &s3.ListObjectsV2Input{
		Bucket:  aws.String(s.bucket),
		Prefix:  aws.String(prefix),
		MaxKeys: aws.Int32(int32(limit)),
	}
	if after != "" {
		in.StartAfter = aws.String(after)
	}
	var out *s3.ListObjectsV2Output
	err = awsi.RetrySend(ctx, fmt.Sprintf("s3://%s/%s", s.bucket, prefix), func() error {
		var err error
		out, err = s.api.ListObjectsV2(ctx, in)
		return err
	})
	if err != nil {
		return nil, false, fmt.Errorf("while listing s3://%s/%s: %w", s.bucket, prefix, err)
	}
	keys := make([]string, 0, len(out.Contents))
	for _, o := range out.Contents {
		if o.Key != nil {
			keys = append(keys, *o.Key)
		}
	}
	return keys, aws.ToBool(out.IsTruncated), nil
}
