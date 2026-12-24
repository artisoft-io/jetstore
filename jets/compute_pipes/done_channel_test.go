package compute_pipes

import (
	"fmt"
	"sync"
	"testing"
)

// runRecovering runs f and returns what it panicked with, or nil.
func runRecovering(f func()) (r any) {
	defer func() { r = recover() }()
	f()
	return nil
}

// Many goroutines failing at once close the done channel once: one call closes
// it, the others find it closed, and none panics.
func TestCloseDoneClosesOnce(t *testing.T) {
	const rounds, closers = 500, 32
	for round := range rounds {
		done := make(chan struct{})
		start := make(chan struct{})
		var wg sync.WaitGroup
		var mu sync.Mutex
		closed, panics := 0, 0
		for range closers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				var did bool
				r := runRecovering(func() { did = closeDone(done) })
				mu.Lock()
				defer mu.Unlock()
				if r != nil {
					panics++
				}
				if did {
					closed++
				}
			}()
		}
		close(start)
		wg.Wait()
		if panics > 0 || closed != 1 {
			t.Fatalf("round %d: %d closers, %d closed the channel and %d panicked; want one close and no panic",
				round, closers, closed, panics)
		}
		select {
		case <-done:
		default:
			t.Fatalf("round %d: done is still open", round)
		}
	}
	// A closed channel stays closed and is not closed again.
	done := make(chan struct{})
	close(done)
	if r := runRecovering(func() {
		if closeDone(done) {
			t.Error("closeDone reported closing a channel that was closed already")
		}
	}); r != nil {
		t.Errorf("closeDone on a closed channel panicked: %v", r)
	}
}

// failingPartitionWriter is a partition writer whose WritePartition fails at
// once, before writing anything: it stages to a local file and has no S3
// device manager.
func failingPartitionWriter(done chan struct{}, errCh chan error) *S3DeviceWriter {
	tempDir, s3Path, fileName := "/nonexistent", "base", "part"
	return &S3DeviceWriter{
		localTempDir: &tempDir,
		s3BasePath:   &s3Path,
		fileName:     &fileName,
		spec:         &TransformationSpec{PartitionWriterConfig: &PartitionWriterSpec{}},
		doneCh:       done,
		errCh:        errCh,
	}
}

// Two failures of a node close its one done channel without a panic, whatever
// fails first. Until 2026-12-20 a partition writer's failure closed done with no
// look at it, so a second failure, of another partition or of any other step,
// panicked with "close of closed channel".
func TestTwoFailuresCloseDoneWithoutPanic(t *testing.T) {
	t.Run("two partition writers, one after the other", func(t *testing.T) {
		done := make(chan struct{})
		errCh := make(chan error, 4)
		for i := range 2 {
			if r := runRecovering(func() { failingPartitionWriter(done, errCh).WritePartition(nil) }); r != nil {
				t.Fatalf("failure %d panicked: %v", i+1, r)
			}
		}
		if len(errCh) != 2 {
			t.Errorf("%d errors reported, want one per failure", len(errCh))
		}
		select {
		case <-done:
		default:
			t.Error("done is still open after two failures")
		}
	})

	t.Run("the node fails, then a partition writer", func(t *testing.T) {
		done := make(chan struct{})
		errCh := make(chan error, 4)
		cpCtx := &ComputePipesContext{
			CpConfig: &ComputePipesConfig{ClusterConfig: &ClusterSpec{}},
			Done:     done,
			ErrCh:    errCh,
		}
		if r := runRecovering(func() { cpCtx.DoneAll(fmt.Errorf("first failure")) }); r != nil {
			t.Fatalf("DoneAll panicked: %v", r)
		}
		if r := runRecovering(func() { failingPartitionWriter(done, errCh).WritePartition(nil) }); r != nil {
			t.Fatalf("the partition writer failing after the node panicked: %v", r)
		}
	})

	t.Run("many at once", func(t *testing.T) {
		const rounds, writers = 200, 8
		for round := range rounds {
			done := make(chan struct{})
			errCh := make(chan error, writers+1)
			cpCtx := &ComputePipesContext{
				CpConfig: &ComputePipesConfig{ClusterConfig: &ClusterSpec{}},
				Done:     done,
				ErrCh:    errCh,
			}
			start := make(chan struct{})
			panics := make(chan any, writers+1)
			var wg sync.WaitGroup
			for i := range writers + 1 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					if i == writers {
						panics <- runRecovering(func() { cpCtx.DoneAll(fmt.Errorf("node failure")) })
						return
					}
					panics <- runRecovering(func() { failingPartitionWriter(done, errCh).WritePartition(nil) })
				}()
			}
			close(start)
			wg.Wait()
			close(panics)
			for r := range panics {
				if r != nil {
					t.Fatalf("round %d: a failure panicked: %v", round, r)
				}
			}
		}
	})
}
