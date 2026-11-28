package awsi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// The multipart copy must encrypt with JETS_S3_KMS_KEY_ARN, as the single part
// copy does. Without it s3 falls back to the destination bucket's default key.
func TestCreateMultipartUploadInputUsesKmsKey(t *testing.T) {
	saved := kmsKeyArn
	defer func() { kmsKeyArn = saved }()

	kmsKeyArn = "arn:aws:kms:us-east-1:111122223333:key/test-key"
	input := newCreateMultipartUploadInput("dest-bucket", "dest/key.txt")
	if *input.Bucket != "dest-bucket" || *input.Key != "dest/key.txt" {
		t.Errorf("got bucket %q key %q, want dest-bucket dest/key.txt", *input.Bucket, *input.Key)
	}
	if input.ServerSideEncryption != types.ServerSideEncryptionAwsKms {
		t.Errorf("got ServerSideEncryption %q, want %q", input.ServerSideEncryption, types.ServerSideEncryptionAwsKms)
	}
	if input.SSEKMSKeyId == nil || *input.SSEKMSKeyId != kmsKeyArn {
		t.Errorf("got SSEKMSKeyId %v, want %s", input.SSEKMSKeyId, kmsKeyArn)
	}

	// No key configured: leave the encryption to the bucket default
	kmsKeyArn = ""
	input = newCreateMultipartUploadInput("dest-bucket", "dest/key.txt")
	if input.ServerSideEncryption != "" || input.SSEKMSKeyId != nil {
		t.Errorf("got ServerSideEncryption %q SSEKMSKeyId %v, want both unset", input.ServerSideEncryption, input.SSEKMSKeyId)
	}
}

// fakeMultipartS3 serves the requests a multipart copy of two small objects
// makes: the listing, the upload's creation, a part copy per object, and the
// completion or the abort. The creation, the part copies and the completion
// answer with createStatuses, partStatuses and completeStatuses in order (200
// once they run out).
type fakeMultipartS3 struct {
	mu               sync.Mutex
	createStatuses   []int
	partStatuses     []int
	completeStatuses []int
	creates          int
	partCopies       int
	completes        int
	completed        bool
	aborted          bool
}

// next pops the next status from statuses, 200 once they run out.
func next(statuses *[]int) int {
	if len(*statuses) == 0 {
		return http.StatusOK
	}
	status := (*statuses)[0]
	*statuses = (*statuses)[1:]
	return status
}

// writeS3Error answers status with an S3 error body: SlowDown for a 503,
// AccessDenied otherwise.
func writeS3Error(w http.ResponseWriter, status int) {
	w.WriteHeader(status)
	if status == http.StatusServiceUnavailable {
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>SlowDown</Code><Message>Please reduce your request rate.</Message></Error>`)
		return
	}
	fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
}

func (f *fakeMultipartS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _ = io.ReadAll(r.Body)
	q := r.URL.Query()
	w.Header().Set("Content-Type", "application/xml")
	switch {
	case r.Method == http.MethodGet && q.Get("list-type") == "2":
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><Name>src</Name><IsTruncated>false</IsTruncated>`+
			`<Contents><Key>in/part-0</Key><Size>10</Size></Contents><Contents><Key>in/part-1</Key><Size>10</Size></Contents></ListBucketResult>`)
	case r.Method == http.MethodPost && q.Has("uploads"):
		f.creates++
		if status := next(&f.createStatuses); status != http.StatusOK {
			writeS3Error(w, status)
			return
		}
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><InitiateMultipartUploadResult><Bucket>dest</Bucket><Key>out/all</Key><UploadId>up-1</UploadId></InitiateMultipartUploadResult>`)
	case r.Method == http.MethodPut && q.Get("partNumber") != "":
		f.partCopies++
		if status := next(&f.partStatuses); status != http.StatusOK {
			writeS3Error(w, status)
			return
		}
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><CopyPartResult><ETag>"etag-`+q.Get("partNumber")+`"</ETag></CopyPartResult>`)
	case r.Method == http.MethodPost && q.Get("uploadId") != "":
		f.completes++
		if status := next(&f.completeStatuses); status != http.StatusOK {
			writeS3Error(w, status)
			return
		}
		f.completed = true
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><CompleteMultipartUploadResult><Bucket>dest</Bucket><Key>out/all</Key><ETag>"done"</ETag></CompleteMultipartUploadResult>`)
	case r.Method == http.MethodDelete && q.Get("uploadId") != "":
		f.aborted = true
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// A part copy is retried as every S3 send is (RetrySend): a throttled one
// again after a backoff, one that will not change on a second try (access
// denied) not at all, the upload then aborted. Until 2026-11-27 the part copy
// kept its own loop, which retried any error four times.
func TestMultiPartCopyRetriesAPartAsRetrySendDoes(t *testing.T) {
	waits := stubSleep(t)
	fake := &fakeMultipartS3{partStatuses: []int{http.StatusServiceUnavailable}}
	server := httptest.NewServer(fake)
	defer server.Close()
	client := testS3Client(server.URL)

	if err := MultiPartCopy(context.Background(), client, 1, "src", "in", "dest", "out/all", false); err != nil {
		t.Fatalf("copy: %v", err)
	}
	if fake.partCopies != 3 || len(*waits) != 1 || !fake.completed || fake.aborted {
		t.Errorf("part copies %d, waits %v, completed %v, aborted %v; want 3, one wait, completed",
			fake.partCopies, *waits, fake.completed, fake.aborted)
	}

	*waits = nil
	fake2 := &fakeMultipartS3{partStatuses: []int{http.StatusForbidden}}
	server2 := httptest.NewServer(fake2)
	defer server2.Close()
	err := MultiPartCopy(context.Background(), testS3Client(server2.URL), 1, "src", "in", "dest", "out/all", false)
	// The copy returns once nothing more is sent for it (until 2026-11-28 it
	// returned at the first error, with the completion still to come).
	fake2.mu.Lock()
	partCopies, aborted := fake2.partCopies, fake2.aborted
	fake2.mu.Unlock()
	if err == nil || partCopies != 1 || len(*waits) != 0 || !aborted {
		t.Errorf("err %v, part copies %d, waits %v, aborted %v; want an error after one attempt and the abort",
			err, partCopies, *waits, aborted)
	}
}

// A failed part aborts the upload, and the upload is not then completed with
// the parts copied so far. Until 2026-11-28 the completion was still sent
// after the abort.
func TestMultiPartCopyDoesNotCompleteAnAbortedUpload(t *testing.T) {
	stubSleep(t)
	fake := &fakeMultipartS3{partStatuses: []int{http.StatusForbidden}}
	server := httptest.NewServer(fake)
	defer server.Close()
	err := MultiPartCopy(context.Background(), testS3Client(server.URL), 1, "src", "in", "dest", "out/all", false)
	if err == nil {
		t.Fatal("copy: got no error, want the failed part's")
	}
	// The copy returns once nothing more is sent for it.
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if !fake.aborted || fake.completes != 0 {
		t.Errorf("aborted %v, completions %d; want the abort and no completion", fake.aborted, fake.completes)
	}
}

// The creation and the completion of the upload are retried as a part copy
// is (RetrySend). Until 2026-11-28 each was sent once, so a throttled one
// failed the copy.
func TestMultiPartCopyRetriesTheCreationAndTheCompletion(t *testing.T) {
	waits := stubSleep(t)
	fake := &fakeMultipartS3{
		createStatuses:   []int{http.StatusServiceUnavailable},
		completeStatuses: []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable},
	}
	server := httptest.NewServer(fake)
	defer server.Close()
	if err := MultiPartCopy(context.Background(), testS3Client(server.URL), 1, "src", "in", "dest", "out/all", false); err != nil {
		t.Fatalf("copy: %v", err)
	}
	if fake.creates != 2 || fake.completes != 3 || len(*waits) != 3 || !fake.completed || fake.aborted {
		t.Errorf("creations %d, completions %d, waits %v, completed %v, aborted %v; want 2, 3, three waits, completed",
			fake.creates, fake.completes, *waits, fake.completed, fake.aborted)
	}

	// One that will not change on a second try is sent once and fails the copy.
	*waits = nil
	fake2 := &fakeMultipartS3{createStatuses: []int{http.StatusForbidden}}
	server2 := httptest.NewServer(fake2)
	defer server2.Close()
	err := MultiPartCopy(context.Background(), testS3Client(server2.URL), 1, "src", "in", "dest", "out/all", false)
	if err == nil || fake2.creates != 1 || fake2.partCopies != 0 || len(*waits) != 0 {
		t.Errorf("err %v, creations %d, part copies %d, waits %v; want an error after one creation and no part copy",
			err, fake2.creates, fake2.partCopies, *waits)
	}
}
