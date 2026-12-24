package compute_pipes

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// The S3 device manager's workers report to one unbuffered channel read by its
// result collector (startS3DeviceManager). Until 2026-12-20 the collector
// stopped reading at the first upload error, so every other worker blocked for
// ever on its own report, a second error or its final count, and stayed in a
// reused Lambda environment; and its final select dropped the error from its
// result half the time, done being closed by then.
func TestS3DeviceManagerUploadErrors(t *testing.T) {
	// The stub S3 refuses a key holding "bad" with an error that is not retried.
	// Until the first refusal is answered, it holds each refused request until
	// holdBad of them have arrived, so that holdBad workers fail at once, and
	// each other request, so that the error reaches the collector first.
	newStub := func(t *testing.T, holdBad int) *s3.Client {
		var mu sync.Mutex
		badSeen := 0
		allBad := make(chan struct{})
		refused := make(chan struct{})
		var refusedOnce sync.Once
		if holdBad == 0 {
			close(allBad)
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			if strings.Contains(r.URL.Path, "bad") {
				mu.Lock()
				badSeen++
				if badSeen == holdBad {
					close(allBad)
				}
				mu.Unlock()
				select {
				case <-allBad:
				case <-time.After(5 * time.Second):
				}
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
				refusedOnce.Do(func() { close(refused) })
				return
			}
			if holdBad > 0 {
				select {
				case <-refused:
					// Leave the failing worker time to report its error.
					time.Sleep(20 * time.Millisecond)
				case <-time.After(5 * time.Second):
				}
			}
			w.Header().Set("ETag", `"etag"`)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(server.Close)
		return s3.New(s3.Options{
			Region:       "us-east-1",
			BaseEndpoint: aws.String(server.URL),
			UsePathStyle: true,
			Credentials:  credentials.NewStaticCredentialsProvider("AKID", "SECRET", ""),
			Retryer:      aws.NopRetryer{},
		})
	}

	// run puts the files named keys through a pool of poolSize workers, as a
	// node does: the tasks, then WorkersTaskCh closed, then the one result read.
	type outcome struct {
		results    []ComputePipesResult
		errChErrs  []error
		doneClosed bool
	}
	run := func(t *testing.T, poolSize int, keys []string, holdBad int) outcome {
		t.Helper()
		cpCtx := &ComputePipesContext{
			CpConfig:  &ComputePipesConfig{ClusterConfig: &ClusterSpec{S3WorkerPoolSize: poolSize}},
			ChResults: &ChannelResults{},
			Done:      make(chan struct{}),
			ErrCh:     make(chan error, 1000),
		}
		cpCtx.startS3DeviceManager(NewS3DeviceUploader(newStub(t, holdBad)))
		dir := t.TempDir()
		go func() {
			for i, key := range keys {
				local := filepath.Join(dir, fmt.Sprintf("part-%d.csv", i))
				if err := os.WriteFile(local, []byte("a,b\n1,2\n"), 0o600); err != nil {
					t.Error(err)
				}
				cpCtx.S3DeviceMgr.WorkersTaskCh <- S3Object{ExternalBucket: "test-bucket", FileKey: key, LocalFilePath: local}
			}
			close(cpCtx.S3DeviceMgr.WorkersTaskCh)
		}()
		var o outcome
		timeout := time.After(10 * time.Second)
	collect:
		for {
			select {
			case r, ok := <-cpCtx.ChResults.S3PutObjectResultCh:
				if !ok {
					break collect
				}
				o.results = append(o.results, r)
			case <-timeout:
				t.Fatalf("pool_size %d: S3PutObjectResultCh was not closed within 10s", poolSize)
			}
		}
		assertNoS3WorkerLeft(t, poolSize)
		for len(cpCtx.ErrCh) > 0 {
			o.errChErrs = append(o.errChErrs, <-cpCtx.ErrCh)
		}
		select {
		case <-cpCtx.Done:
			o.doneClosed = true
		default:
		}
		return o
	}
	assertFailed := func(t *testing.T, poolSize int, o outcome) {
		t.Helper()
		if len(o.results) != 1 {
			t.Fatalf("pool_size %d: %d results, want one", poolSize, len(o.results))
		}
		if err := o.results[0].Err; err == nil || !strings.Contains(err.Error(), "AccessDenied") {
			t.Errorf("pool_size %d: result error %v, want the upload error", poolSize, err)
		}
		if len(o.errChErrs) == 0 || !strings.Contains(o.errChErrs[0].Error(), "AccessDenied") {
			t.Errorf("pool_size %d: error channel %v, want the upload error", poolSize, o.errChErrs)
		}
		if !o.doneClosed {
			t.Errorf("pool_size %d: done is not closed", poolSize)
		}
	}

	// Two workers fail at once: the second worker's report used to block for
	// ever. Repeated, as the error was dropped from the result half the time.
	t.Run("two_workers_fail", func(t *testing.T) {
		for range 20 {
			assertFailed(t, 2, run(t, 2, []string{"out/bad-0.csv", "out/bad-1.csv"}, 2))
		}
	})

	// One worker fails and the others go on: their final counts used to block
	// for ever.
	t.Run("one_worker_fails", func(t *testing.T) {
		keys := []string{"out/bad-0.csv"}
		for i := range 6 {
			keys = append(keys, fmt.Sprintf("out/good-%d.csv", i))
		}
		for range 5 {
			assertFailed(t, 3, run(t, 3, keys, 1))
		}
	})

	// The normal path: every file is put and counted, and done stays open.
	t.Run("no_error", func(t *testing.T) {
		keys := make([]string, 0, 7)
		for i := range 7 {
			keys = append(keys, fmt.Sprintf("out/good-%d.csv", i))
		}
		o := run(t, 3, keys, 0)
		if len(o.results) != 1 || o.results[0].Err != nil || o.results[0].PartsCount != 7 {
			t.Errorf("results %+v, want one of 7 parts and no error", o.results)
		}
		if len(o.errChErrs) > 0 || o.doneClosed {
			t.Errorf("errors %v, done closed %v: want none, and done open", o.errChErrs, o.doneClosed)
		}
	})
}

// assertNoS3WorkerLeft waits up to two seconds for every goroutine of the S3
// device manager, its workers and the goroutine that waits for them, to return.
func assertNoS3WorkerLeft(t *testing.T, poolSize int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		left := 0
		for _, g := range strings.Split(stacks, "\n\n") {
			if strings.Contains(g, "(*S3DeviceWorker).") || strings.Contains(g, "startS3DeviceManager.func") {
				left++
			}
		}
		if left == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("pool_size %d: %d goroutines of the S3 device manager still running: the workers leak", poolSize, left)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
