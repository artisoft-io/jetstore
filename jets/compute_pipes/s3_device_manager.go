package compute_pipes

import (
	"context"
	"fmt"
	"log"
	"sync"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// S3DeviceManager manages a pool of S3DeviceWorker to put local files
// to s3

// S3DeviceManager manage a pool of workers to put file to s3.
// ClientWg is a wait group of the partition writers created during
// BuildComputeGraph function. The WorkersTaskCh is closed in process_file.go
type S3DeviceManager struct {
	cpConfig           *ComputePipesConfig
	s3WorkerPoolSize   int
	WorkersTaskCh      chan S3Object
	ClientsWg          *sync.WaitGroup
	JetStoreTempFolder string
}

// S3Object is the worker's task payload to put a file to s3
type S3Object struct {
	ExternalBucket string
	FileKey        string
	LocalFilePath  string
}

// Create the S3DeviceManager
func (cpCtx *ComputePipesContext) NewS3DeviceManager() error {
	// log.Println("Entering NewS3DeviceManager")
	if cpCtx.CpConfig.ClusterConfig.S3WorkerPoolSize < 1 {
		return fmt.Errorf("error: S3DeviceManager cannot have s3_worker_pool_size < 1")
	}
	// Create the s3 uploader that will be used by all the workers
	cfg, err := config.LoadDefaultConfig(context.TODO(), config.WithRegion(regionName))
	if err != nil {
		return fmt.Errorf("while loading aws configuration (in NewS3DeviceManager): %v", err)
	}
	// Create the uploader
	cpCtx.startS3DeviceManager(NewS3DeviceUploader(s3.NewFromConfig(cfg)))
	return nil
}

// startS3DeviceManager starts the pool of S3DeviceWorker over s3Uploader and
// its result collector, and sets cpCtx.S3DeviceMgr.
func (cpCtx *ComputePipesContext) startS3DeviceManager(s3Uploader *transfermanager.Client) {
	// Create the s3 device manager
	var clientsWg sync.WaitGroup
	s3DeviceManager := &S3DeviceManager{
		cpConfig:           cpCtx.CpConfig,
		s3WorkerPoolSize:   cpCtx.CpConfig.ClusterConfig.S3WorkerPoolSize,
		WorkersTaskCh:      make(chan S3Object, 10),
		JetStoreTempFolder: cpCtx.JetStoreTempFolder,
		ClientsWg:          &clientsWg,
	}

	// Create a channel for the workers to report results
	cpCtx.ChResults.S3PutObjectResultCh = make(chan ComputePipesResult, 10000)
	s3WorkersResultCh := make(chan ComputePipesResult)
	// Collect the results from all the workers.
	//
	// The collector reads every result until the pool closes s3WorkersResultCh,
	// keeping the first error. A worker that fails reports to this unbuffered
	// channel before it returns, so the collector must not stop at the first
	// error: until 2026-12-20 it did, and every other worker blocked for ever on
	// its own report, a second failure or its final count. The shard did not
	// hang, as the collector still sent its result, but the blocked workers
	// stayed in a reused Lambda environment. The jetrules pool's collector
	// (NewJrPoolManager) had the same shape and was fixed on 2026-12-19.
	go func() {
		var partCount int64
		var err error
		for workerResult := range s3WorkersResultCh {
			partCount += workerResult.PartsCount
			if workerResult.Err != nil && err == nil {
				err = workerResult.Err
			}
		}
		if err != nil {
			// Interrupt the whole process, there's been an error writing a file part.
			// A failing worker has closed done already.
			// Avoid closing a closed channel
			select {
			case <-cpCtx.Done:
			default:
				close(cpCtx.Done)
			}
		}
		// Send out the collected result. S3PutObjectResultCh is buffered and
		// takes this one result, so the send is tried before done is looked at:
		// done is closed by then when an upload failed, and until 2026-12-20 a
		// select between the two dropped the error half the time (it still
		// reached ErrCh).
		result := ComputePipesResult{
			PartsCount: partCount,
			Err:        err}
		select {
		case cpCtx.ChResults.S3PutObjectResultCh <- result:
		default:
			select {
			case cpCtx.ChResults.S3PutObjectResultCh <- result:
			case <-cpCtx.Done:
				log.Printf("Collecting results from S3DeviceWorker interrupted")
			}
		}
		close(cpCtx.ChResults.S3PutObjectResultCh)
	}()

	// Set up all the workers, use a wait group to track when they are all done
	// to close s3WorkersResultCh
	log.Printf("NewS3DeviceManager: Creating %d s3 workers", s3DeviceManager.s3WorkerPoolSize)
	go func() {
		var wg sync.WaitGroup
		for range s3DeviceManager.s3WorkerPoolSize {
			wg.Add(1)
			go func() {
				defer wg.Done()
				worker := NewS3DeviceWorker(s3Uploader, cpCtx.Done, cpCtx.ErrCh)
				worker.DoWork(s3DeviceManager, s3WorkersResultCh)
			}()
		}
		wg.Wait()
		close(s3WorkersResultCh)
	}()
	// Set the S3DeviceManager to ComputePipesContext so it's avail when cpipes wind down
	cpCtx.S3DeviceMgr = s3DeviceManager
}
