package compute_pipes

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager/types"
)

// S3DeviceWorker is the component that actually put a local file to s3
// The worker gets it's tasks from a channel managed by S3DeviceManager

type S3DeviceWorker struct {
	s3Uploader *transfermanager.Client
	done       chan struct{}
	errCh      chan error
}

// NewS3DeviceUploader is the transfer manager the workers share. It keeps the
// settings of feature/s3/manager's Uploader, which it replaces (that package is
// deprecated): 5 MiB parts, 5 at a time, and one PutObject for a file smaller
// than one part. Each worker holds up to Concurrency parts in memory, so the
// transfer manager's own defaults (8 MiB parts, and multipart from 16 MiB)
// would raise a node's memory. Measured 2026-12-15 against a stub S3: the two
// send the same requests, with the same part sizes, for files of 5 MiB less a
// byte, 5 MiB, 5 MiB and a byte, and 12 MiB.
func NewS3DeviceUploader(client transfermanager.S3APIClient) *transfermanager.Client {
	return transfermanager.New(client, func(o *transfermanager.Options) {
		o.PartSizeBytes = 5 * 1024 * 1024
		o.MultipartUploadThreshold = 5 * 1024 * 1024
		o.Concurrency = 5
	})
}

func NewS3DeviceWorker(s3Uploader *transfermanager.Client, done chan struct{}, errCh chan error) *S3DeviceWorker {
	return &S3DeviceWorker{
		s3Uploader: s3Uploader,
		done:       done,
		errCh:      errCh,
	}
}

func (ctx *S3DeviceWorker) DoWork(mgr *S3DeviceManager, resultCh chan ComputePipesResult) {
	var count int64
	// log.Printf("S3Device Worker Entering DoWork")
	for task := range mgr.WorkersTaskCh {
		err := ctx.processTask(&task, mgr, resultCh)
		if err != nil {
			return
		}
		count += 1
	}
	// The collector reads every result until the pool is done, so this send
	// does not block for ever; once the step has failed it is not needed.
	// Until 2026-12-20 it did not look at done, and blocked for ever when the
	// collector had stopped at another worker's error.
	select {
	case resultCh <- ComputePipesResult{PartsCount: count}:
	case <-ctx.done:
		log.Println("S3DeviceWorker interrupted")
	}
}

// processTask puts one local file to s3, then removes it.
//
// The send is retried with awsi.RetrySend, from the start of the file each
// time. Until 2026-11-27 it was retried six times at 500 ms on any error, with
// a body that the failed attempt had already read from: a retry after a
// partial read sent the rest of the file as the whole object.
func (ctx *S3DeviceWorker) processTask(task *S3Object, _ *S3DeviceManager, resultCh chan ComputePipesResult) error {
	var cpErr error

	// log.Printf("*** S3DeviceWorker: Put s3 key %s, from local file %s\n",task.FileKey, task.LocalFilePath)
	// open the local temp file for the writer
	fileHd, err := os.Open(task.LocalFilePath)
	if err != nil {
		cpErr = fmt.Errorf("while opening local file for read %v", err)
		goto gotError
	}
	defer func() {
		fileHd.Close()
		os.Remove(task.LocalFilePath)
	}()

	if awsi.IsJetStoreBucket(task.ExternalBucket) {
		task.ExternalBucket = bucketName
	}
	err = awsi.RetrySend(context.TODO(), fmt.Sprintf("s3://%s/%s", task.ExternalBucket, task.FileKey), func() error {
		if _, err := fileHd.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("while rewinding local file %s: %w", task.LocalFilePath, err)
		}
		putObjInput := &transfermanager.UploadObjectInput{
			Bucket: &task.ExternalBucket,
			Key:    &task.FileKey,
			Body:   bufio.NewReader(fileHd),
		}
		if len(kmsKeyArn) > 0 {
			putObjInput.ServerSideEncryption = types.ServerSideEncryptionAwsKms
			putObjInput.SSEKMSKeyID = &kmsKeyArn
		}
		_, err := ctx.s3Uploader.UploadObject(context.TODO(), putObjInput)
		return err
	})
	if err != nil {
		cpErr = fmt.Errorf("while copying file to s3: %v", err)
		goto gotError
	}
	return nil
gotError:
	log.Println(cpErr)
	// Not a select on done: the collector reads every result until the pool is
	// done, and done may be closed already, by another worker or another step,
	// so a select would drop the error from the collector's result half the
	// time.
	resultCh <- ComputePipesResult{Err: cpErr}
	ctx.errCh <- cpErr
	// Avoid closing a closed channel
	select {
	case <-ctx.done:
	default:
		close(ctx.done)
	}
	return cpErr
}
