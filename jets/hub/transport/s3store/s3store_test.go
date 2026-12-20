package s3store

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/artisoft-io/jetstore/jets/hub/transport/storetest"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// apiError is an S3 error as the SDK reports it: a code.
type apiError struct{ code string }

func (e apiError) Error() string     { return "api error " + e.code }
func (e apiError) ErrorCode() string { return e.code }

// fakeS3 stands in for one bucket, with S3's answers: a conditional put on an
// existing key is PreconditionFailed, a missing key is NoSuchKey, a listing is
// in ascending byte order after StartAfter.
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	puts    []*s3.PutObjectInput
	// failNextPut, when set, stores the object and then fails the put with it, as
	// a send that timed out after S3 wrote the object does.
	failNextPut error
}

func newFake() *fakeS3 { return &fakeS3{objects: map[string][]byte{}} }

func (f *fakeS3) PutObject(ctx context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts = append(f.puts, in)
	body, _ := io.ReadAll(in.Body)
	if _, ok := f.objects[*in.Key]; ok && aws.ToString(in.IfNoneMatch) == "*" {
		return nil, apiError{"PreconditionFailed"}
	}
	f.objects[*in.Key] = body
	if err := f.failNextPut; err != nil {
		f.failNextPut = nil
		return nil, err
	}
	return &s3.PutObjectOutput{}, nil
}

func (f *fakeS3) GetObject(ctx context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.objects[*in.Key]
	if !ok {
		return nil, &s3types.NoSuchKey{}
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(b)), ContentLength: aws.Int64(int64(len(b)))}, nil
}

func (f *fakeS3) ListObjectsV2(ctx context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for k := range f.objects {
		if strings.HasPrefix(k, aws.ToString(in.Prefix)) && k > aws.ToString(in.StartAfter) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := &s3.ListObjectsV2Output{IsTruncated: aws.Bool(false)}
	if max := int(aws.ToInt32(in.MaxKeys)); len(keys) > max {
		keys, out.IsTruncated = keys[:max], aws.Bool(true)
	}
	for _, k := range keys {
		out.Contents = append(out.Contents, s3types.Object{Key: aws.String(k)})
	}
	return out, nil
}

func TestStoreAgainstAStandInForS3(t *testing.T) {
	storetest.Run(t, func(t *testing.T) transport.Store { return NewWithAPI(newFake(), "hub-bucket") })
}

// Every put is conditional and encrypted with S3's own keys, not with the
// deployment's KMS key, which the hub's account could not use.
func TestPutIsConditionalAndSSES3(t *testing.T) {
	t.Setenv("JETS_S3_KMS_KEY_ARN", "arn:aws:kms:us-east-1:111111111111:key/abc")
	f := newFake()
	s := NewWithAPI(f, "hub-bucket")
	key, _ := transport.TelemetryKey(transport.Address{Account: "111111111111", StackID: "spoke-1"}, transport.NewBatchName(time.Now()))
	if err := s.Put(context.Background(), key, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	in := f.puts[0]
	if aws.ToString(in.IfNoneMatch) != "*" || in.ServerSideEncryption != s3types.ServerSideEncryptionAes256 ||
		in.SSEKMSKeyId != nil || aws.ToString(in.Bucket) != "hub-bucket" {
		t.Errorf("the put was %+v; want If-None-Match *, AES256, no KMS key, the hub's bucket", in)
	}
}

// A put whose first attempt wrote the object and failed anyway is retried, and
// the retry's refusal is the first attempt's success, not ErrExists.
func TestARetriedPutThatFindsItsOwnObjectSucceeds(t *testing.T) {
	f := newFake()
	f.failNextPut = apiError{"SlowDown"}
	s := NewWithAPI(f, "hub-bucket")
	key, _ := transport.AckKey(transport.Address{Account: "111111111111", StackID: "spoke-1"}, transport.NewRequestID(time.Now()))
	if err := s.Put(context.Background(), key, []byte(`{"ack":1}`)); err != nil {
		t.Fatalf("Put gave %v, want success", err)
	}
	if len(f.puts) != 2 {
		t.Errorf("%d attempts, want 2", len(f.puts))
	}
	// And a refusal on the first attempt is still ErrExists.
	if err := s.Put(context.Background(), key, []byte(`{"ack":2}`)); !errors.Is(err, transport.ErrExists) {
		t.Errorf("a second put of the key gave %v, want ErrExists", err)
	}
}

// An error S3 will repeat is returned, wrapped, and is neither ErrNotFound nor ErrExists.
func TestAccessDeniedIsReturned(t *testing.T) {
	f := newFake()
	f.failNextPut = apiError{"AccessDenied"}
	s := NewWithAPI(f, "hub-bucket")
	key, _ := transport.TelemetryKey(transport.Address{Account: "111111111111", StackID: "spoke-1"}, transport.NewBatchName(time.Now()))
	err := s.Put(context.Background(), key, []byte("{}"))
	if err == nil || errors.Is(err, transport.ErrExists) || !strings.Contains(err.Error(), "AccessDenied") {
		t.Errorf("Put gave %v, want the AccessDenied", err)
	}
}

func TestNewRefusesAMalformedBucket(t *testing.T) {
	if _, err := New(context.Background(), "s3://hub-bucket", "us-east-1"); err == nil {
		t.Error("New accepted s3://hub-bucket")
	}
}
