package awsi

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

var fileSizeCutoff int64 = 100 * 1024 * 1024 // file less than 100 MB using single shot copy
var fileSizeMidPoint int64 = 10 * 1024 * 1024 * 1024

var smallChunk int64 = 25 * 1024 * 1024 // multi part: part size of 25 MB for file size < 10 GB
var bigChunk int64 = 100 * 1024 * 1024  // multi part: part size of 100 MB for files > 10 GB

// helper function to build the string for the range of bits to copy
func buildCopySourceRange(start, partSize, objectSize int64) (bool, string) {
	end := start + partSize - 1
	isLastPart := false
	if end >= objectSize || objectSize-end < partSize {
		end = objectSize - 1
		isLastPart = true
	}
	return isLastPart, fmt.Sprintf("bytes=%d-%d", start, end)
}

// newCreateMultipartUploadInput builds the request that starts a multipart copy.
// The encryption of the destination object is fixed when the upload is created,
// the parts and the completion inherit it. Without the kms key here, s3 uses the
// destination bucket's default encryption key, which may not be JETS_S3_KMS_KEY_ARN.
func newCreateMultipartUploadInput(destBucket, destKey string) *s3.CreateMultipartUploadInput {
	createInput := &s3.CreateMultipartUploadInput{
		Bucket: &destBucket,
		Key:    &destKey,
	}
	if len(kmsKeyArn) > 0 {
		createInput.ServerSideEncryption = types.ServerSideEncryptionAwsKms
		createInput.SSEKMSKeyId = &kmsKeyArn
	}
	return createInput
}

// function that starts, perform each part upload, and completes the copy.
// The creation of the upload, each part copy, the completion and the abort are
// retried as every S3 send is (RetrySend). When a part fails the upload is
// aborted and not completed: until 2026-11-28 the completion was still sent
// after the abort, with the parts copied so far, and failed on the aborted
// upload, and the creation and the completion were sent once.
func MultiPartCopy(ctx context.Context, svc *s3.Client, maxPoolSize int,
	srcBucket string, srcKey string, destBucket string, destKey string, debug bool) error {
	if maxPoolSize == 0 {
		maxPoolSize = 20
	}
	if len(destKey) == 0 {
		err := fmt.Errorf("MultiPartCopy: destination key is empty")
		return err
	}
	if len(srcKey) == 0 {
		err := fmt.Errorf("MultiPartCopy: source key is empty")
		return err
	}
	if IsJetStoreBucket(srcBucket) {
		srcBucket = JetStoreBucket()
	}
	if IsJetStoreBucket(destBucket) {
		destBucket = JetStoreBucket()
	}

	// Sanitize the externally-controlled object keys to mitigate external control
	// of file name or path (CWE-73) before using them as S3 object paths.
	var err error
	srcKey, err = utils.SanitizeS3Prefix(srcKey)
	if err != nil {
		return fmt.Errorf("MultiPartCopy: invalid source key: %v", err)
	}
	destKey, err = utils.SanitizeS3Prefix(destKey)
	if err != nil {
		return fmt.Errorf("MultiPartCopy: invalid destination key: %v", err)
	}

	// Get the list of obj and their size
	s3Objects, err := ListS3ObjectsV2(svc, srcBucket, &srcKey)
	if err != nil {
		if strings.Contains(err.Error(), "NoSuchKey") || len(s3Objects) == 0 {
			log.Printf(
				"warning: in MultiPartCopy, source file key %s/%s does not exist, skipping file copy",
				srcBucket, srcKey)
			return nil
		}
		return fmt.Errorf("while getting the file size: %v", err)
	}
	var totalFileSize int64
	for i := range s3Objects {
		totalFileSize += s3Objects[i].Size
	}

	if totalFileSize < fileSizeCutoff && len(s3Objects) == 1 {
		// Do the copy in one shot - note s3Objects is coming from s3 so it's safe to use
		copySource := url.QueryEscape(fmt.Sprintf("%s/%s", srcBucket, s3Objects[0].Key))
		log.Printf("Copying using single part for file %s/%s to %s/%s of size %d", srcBucket,
			s3Objects[0].Key, destBucket, destKey, totalFileSize)
		copyInput := &s3.CopyObjectInput{
			CopySource: &copySource,
			Bucket:     &destBucket,
			Key:        &destKey,
		}
		if len(kmsKeyArn) > 0 {
			copyInput.ServerSideEncryption = types.ServerSideEncryptionAwsKms
			copyInput.SSEKMSKeyId = &kmsKeyArn
		}
		return RetrySend(ctx, fmt.Sprintf("copy to s3://%s/%s", destBucket, destKey), func() error {
			_, err := svc.CopyObject(ctx, copyInput)
			return err
		})
	}

	// Copy using a multi-part copy action
	log.Printf("Copying using a multi-part copy for file(s) %s (%d files) of total size %d",
		srcKey, len(s3Objects), totalFileSize)

	// Sort the obj to make sure the first one is from node 0, in case it's a csv and the first node
	// put the headers
	slices.SortFunc(s3Objects, func(lhs, rhs *S3Object) int {
		a := lhs.Key
		b := rhs.Key
		switch {
		case a < b:
			return -1
		case a > b:
			return 1
		default:
			return 0
		}
	})

	// Create the multipart upload: get the upload id as it is needed later
	var uploadId string
	var createOutput *s3.CreateMultipartUploadOutput
	createInput := newCreateMultipartUploadInput(destBucket, destKey)
	err = RetrySend(ctx, fmt.Sprintf("create multipart upload to s3://%s/%s", destBucket, destKey),
		func() (err error) {
			createOutput, err = svc.CreateMultipartUpload(ctx, createInput)
			return err
		})
	if err != nil {
		return err
	}
	if createOutput != nil && createOutput.UploadId != nil {
		uploadId = *createOutput.UploadId
	}
	if uploadId == "" {
		return errors.New("no upload id found in start upload request")
	}

	partSize := smallChunk
	if totalFileSize > fileSizeMidPoint {
		partSize = bigChunk
	}
	numUploads := int(totalFileSize/partSize + 1)
	poolSize := min(maxPoolSize, numUploads)
	// abort is sent once, whichever worker fails first, and with its own
	// context, so that an upload is aborted even when ctx is done: an upload
	// neither completed nor aborted keeps its parts in the bucket.
	var abortOnce sync.Once
	abort := func(errMsg string) {
		abortOnce.Do(func() {
			log.Printf("%s, attempting to abort upload\n", errMsg)
			abortIn := s3.AbortMultipartUploadInput{
				Bucket:   &destBucket,
				Key:      &destKey,
				UploadId: &uploadId,
			}
			// ignoring any errors with aborting the copy
			err := RetrySend(context.Background(), fmt.Sprintf("abort multipart upload to s3://%s/%s", destBucket, destKey),
				func() error {
					_, err := svc.AbortMultipartUpload(context.Background(), &abortIn)
					return err
				})
			if err != nil {
				log.Printf("WARNING: Abort upload failed: %v\n", err)
			} else {
				log.Printf("Upload aborted")
			}
		})
	}

	// Use a channel to distribute the part upload to a pool of workers
	tasksCh := make(chan s3.UploadPartCopyInput, 1)
	taskResultsCh := make(chan types.CompletedPart, 1)
	errCh := make(chan error, 100)
	done := make(chan struct{})
	// The first error cancels the part copies under way, so that the copy
	// returns soon after it rather than after their retries.
	partCtx, cancelParts := context.WithCancel(ctx)
	defer cancelParts()
	var doneOnce sync.Once
	sendError := func(err error) {
		if err == nil {
			return
		}
		errCh <- err
		// Interrupt the process, closing done once
		doneOnce.Do(func() {
			close(done)
			cancelParts()
		})
	}

	// Set the worker pool
	go func() {
		defer close(taskResultsCh)
		log.Printf("Uploading about %d parts using a pool size of %d to %s\n", numUploads, poolSize, destKey)
		var wg sync.WaitGroup
		for i := range poolSize {
			wg.Add(1)
			go func(iworker int) {
				defer wg.Done()
				// Do work - upload the part
				for partInput := range tasksCh {
					// A part copy is retried as every S3 send is (RetrySend): on
					// throttling and transient errors only, with a jittered
					// backoff. Copying a part again replaces it.
					var partResp *s3.UploadPartCopyOutput
					err := RetrySend(partCtx, fmt.Sprintf("copy of part %d to s3://%s/%s", *partInput.PartNumber, destBucket, destKey),
						func() (err error) {
							partResp, err = svc.UploadPartCopy(partCtx, &partInput)
							return err
						})
					if err != nil {
						abort(fmt.Sprintf("Upload worker %d, part %d failed", iworker, *partInput.PartNumber))
						sendError(fmt.Errorf("while uploading worker %d, part %d: %v", iworker, *partInput.PartNumber, err))
						return
					}

					// send out etag and part number from response as it is needed for completion
					if partResp != nil && partResp.CopyPartResult != nil {
						eTag := *partResp.CopyPartResult.ETag
						partNum := *partInput.PartNumber
						taskResultsCh <- types.CompletedPart{
							ETag:       &eTag,
							PartNumber: &partNum,
						}
					} else {
						abort(fmt.Sprintf("Upload worker %d, part %d returned no CopyPartResult", iworker, *partInput.PartNumber))
						sendError(fmt.Errorf(
							"error: worker %d,upload part had no error but did not returned CopyPartResult", iworker))
						return
					}
					// log.Printf(
					// 	"***Successfully upload worker %d, part %d of %s", iworker, *partInput.PartNumber, uploadId)
				}
				// log.Println("***All done for part upload worker", iworker)
			}(i)
		}
		// log.Printf("***Waiting on part upload workers task (pool of size %d) to complete", poolSize)
		wg.Wait()
		// log.Printf("***DONE - Part upload workers task (pool of size %d) completed", poolSize)
	}()

	// Prepare a task for each part to upload/copy
	go func() {
		defer close(tasksCh)
		var i int64
		var partSize int64
		var partNumber int32 = 1
		var useRange bool
		var partInput *s3.UploadPartCopyInput

		for iobj := range s3Objects {
			copySource := url.QueryEscape(fmt.Sprintf("%s/%s", srcBucket, s3Objects[iobj].Key))
			fileSize := s3Objects[iobj].Size
			if debug {
				log.Printf("MultiPartCopy: Copy file %s of size %d\n", s3Objects[iobj].Key, s3Objects[iobj].Size)
			}
			switch {
			case fileSize > fileSizeMidPoint:
				n := fileSize / bigChunk
				partSize = fileSize / n
				useRange = true
			case fileSize > fileSizeCutoff:
				n := fileSize / smallChunk
				partSize = fileSize / n
				useRange = true
			default:
				useRange = false
			}
			if !useRange {
				// Send the obj as a single chunk
				partNum := partNumber
				partInput = &s3.UploadPartCopyInput{
					Bucket:     &destBucket,
					CopySource: &copySource,
					Key:        &destKey,
					PartNumber: &partNum,
					UploadId:   &uploadId,
				}
				if debug {
					log.Printf("*** UploadPartCopyInput partnum: %d, copyrange: all, source %s\n",
						partNum, s3Objects[iobj].Key)
				}
				// send the task to the worker pool
				select {
				case tasksCh <- *partInput:
				case <-done:
					log.Println("sending tasks to pool worker interrupted")
					return
				}
				partNumber++
			} else {
				// Chunk the obj into partSize
				for i = 0; i < s3Objects[iobj].Size; i += partSize {
					isLastPart, copyRange := buildCopySourceRange(i, partSize, s3Objects[iobj].Size)
					partNum := partNumber
					partInput = &s3.UploadPartCopyInput{
						Bucket:          &destBucket,
						CopySource:      &copySource,
						CopySourceRange: &copyRange,
						Key:             &destKey,
						PartNumber:      &partNum,
						UploadId:        &uploadId,
					}
					// if debug {
					// 	log.Printf("*** UploadPartCopyInput partnum: %d, copyrange: %s, source %s, isLastPart: %v\n",
					// 		partNum, copyRange, s3Objects[iobj].Key, isLastPart)
					// }
					// send the task to the worker pool
					select {
					case tasksCh <- *partInput:
					case <-done:
						log.Println("sending tasks to pool worker interrupted")
						return
					}
					partNumber++
					if isLastPart {
						break
					}
				}
			}
		}
	}()

	// Collect the tasks results
	go func() {
		defer close(errCh)
		// log.Println("*** Collecting tasks results")
		parts := make([]types.CompletedPart, 0, int(totalFileSize/partSize+10))
		for result := range taskResultsCh {
			// log.Printf("***Got from taskResultsCh OK (copy part) for part %d", *result.PartNumber)
			parts = append(parts, result)
		}
		// A failed part has aborted the upload and sent its error, before the
		// workers closed taskResultsCh, so done is closed by now: the upload
		// is not completed with the parts copied so far.
		select {
		case <-done:
			return
		default:
		}
		// Sort the result my part number
		slices.SortFunc(parts, func(lhs, rhs types.CompletedPart) int {
			a := *lhs.PartNumber
			b := *rhs.PartNumber
			switch {
			case a < b:
				return -1
			case a > b:
				return 1
			default:
				return 0
			}
		})
		//complete actual upload
		//does not actually copy if the complete command is not received
		complete := s3.CompleteMultipartUploadInput{
			Bucket:   &destBucket,
			Key:      &destKey,
			UploadId: &uploadId,
			MultipartUpload: &types.CompletedMultipartUpload{
				Parts: parts,
			},
		}
		err := RetrySend(ctx, fmt.Sprintf("complete multipart upload to s3://%s/%s", destBucket, destKey),
			func() error {
				_, err := svc.CompleteMultipartUpload(ctx, &complete)
				return err
			})
		if err != nil {
			abort("error while completing the upload")
			sendError(fmt.Errorf("while completing upload: %v", err))
			return
		}
	}()

	// Collect the errors until the collector is done, so that nothing is
	// still sent to s3 for this copy once it returns, and return the first.
	var firstErr error
	for err := range errCh {
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("while multipart copy file: %v", err)
			log.Println(firstErr)
		}
	}
	return firstErr
}
