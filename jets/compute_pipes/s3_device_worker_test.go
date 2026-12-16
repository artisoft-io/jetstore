package compute_pipes

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// A partition's local file is sent from its start on every attempt. Until
// 2026-11-27 a retry sent the body as the failed attempt had left it.
func TestS3DeviceWorkerRetriesFromTheStartOfTheFile(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	failures := 1
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		bodies = append(bodies, string(body))
		if failures > 0 {
			failures--
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>SlowDown</Code><Message>Please reduce your request rate.</Message></Error>`)
			return
		}
		w.Header().Set("ETag", `"etag"`)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	client := s3.New(s3.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(server.URL),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider("AKID", "SECRET", ""),
		Retryer:      aws.NopRetryer{}, // every failure reaches awsi.RetrySend
	})

	local := filepath.Join(t.TempDir(), "part-0.csv")
	if err := os.WriteFile(local, []byte("a,b\n1,2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	errCh := make(chan error, 4)
	resultCh := make(chan ComputePipesResult, 4)
	worker := NewS3DeviceWorker(NewS3DeviceUploader(client), done, errCh)
	task := &S3Object{ExternalBucket: "test-bucket", FileKey: "out/part-0.csv", LocalFilePath: local}
	if err := worker.processTask(task, nil, resultCh); err != nil {
		t.Fatalf("processTask: %v", err)
	}
	if len(bodies) != 2 || bodies[0] != "a,b\n1,2\n" || bodies[1] != "a,b\n1,2\n" {
		t.Errorf("bodies sent %q, want the whole file twice", bodies)
	}
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Errorf("the local file was not removed: %v", err)
	}
}

// The transfer manager that replaced feature/s3/manager's Uploader keeps its
// settings: a file smaller than one 5 MiB part is one PutObject, a larger one
// is sent in 5 MiB parts, and with JETS_S3_KMS_KEY_ARN set every request that
// creates the object asks for that key.
func TestS3DeviceUploaderKeepsTheUploaderSettings(t *testing.T) {
	const mib = 1024 * 1024
	saved := kmsKeyArn
	kmsKeyArn = "arn:aws:kms:us-east-1:000000000000:key/test"
	defer func() { kmsKeyArn = saved }()

	type request struct {
		method, query, sse, kmsKey string
		size                       int
	}
	var mu sync.Mutex
	var requests []request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, request{r.Method, r.URL.RawQuery, r.Header.Get("X-Amz-Server-Side-Encryption"),
			r.Header.Get("X-Amz-Server-Side-Encryption-Aws-Kms-Key-Id"), len(body)})
		mu.Unlock()
		w.Header().Set("ETag", `"etag"`)
		switch {
		case r.Method == http.MethodPost && r.URL.Query().Has("uploads"):
			fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><InitiateMultipartUploadResult><Bucket>test-bucket</Bucket><Key>k</Key><UploadId>u1</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == http.MethodPost:
			fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><CompleteMultipartUploadResult><Bucket>test-bucket</Bucket><Key>k</Key><ETag>"etag"</ETag></CompleteMultipartUploadResult>`)
		}
	}))
	defer server.Close()
	client := s3.New(s3.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(server.URL),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider("AKID", "SECRET", ""),
		Retryer:      aws.NopRetryer{},
	})
	worker := NewS3DeviceWorker(NewS3DeviceUploader(client), make(chan struct{}), make(chan error, 4))
	send := func(size int) []request {
		local := filepath.Join(t.TempDir(), "part.csv")
		if err := os.WriteFile(local, bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatal(err)
		}
		requests = nil
		task := &S3Object{ExternalBucket: "test-bucket", FileKey: "out/part.csv", LocalFilePath: local}
		if err := worker.processTask(task, nil, make(chan ComputePipesResult, 4)); err != nil {
			t.Fatalf("processTask(%d bytes): %v", size, err)
		}
		return requests
	}
	encrypted := func(r request) bool { return r.sse == "aws:kms" && r.kmsKey == kmsKeyArn }

	if got := send(5*mib - 1); len(got) != 1 || got[0].method != http.MethodPut || got[0].size != 5*mib-1 || !encrypted(got[0]) {
		t.Errorf("a file of 5 MiB less a byte: requests %+v, want one encrypted PutObject of it", got)
	}
	got := send(12 * mib)
	var parts []int
	for _, r := range got {
		if r.method == http.MethodPut {
			parts = append(parts, r.size)
		}
	}
	sort.Ints(parts)
	if want := []int{2 * mib, 5 * mib, 5 * mib}; !reflect.DeepEqual(parts, want) {
		t.Errorf("a 12 MiB file was sent in parts %v, want %v", parts, want)
	}
	if len(got) == 0 || got[0].query != "uploads=" || !encrypted(got[0]) {
		t.Errorf("a 12 MiB file's first request %+v, want an encrypted CreateMultipartUpload", got[0])
	}
}
