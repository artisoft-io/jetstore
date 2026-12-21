package compute_pipes

import "sync"

// doneCloseMu serialises every close of a done channel in this package.
//
// A node has one done channel (ComputePipesContext.Done), handed down as the
// done or doneCh field of every builder, pipe, worker and writer, and any of
// them that fails closes it to stop the others. Until 2026-12-20 each did so
// with a select that looks at the channel and closes it when it is open, and a
// few closed it with no look at all. The look and the close are two steps, so
// two goroutines failing at once could both find the channel open and the
// second close panicked with "close of closed channel", which a recover then
// reported in place of the failure that caused it, or which ended the process.
//
// The channels are plain chan struct{}, shared by many structs, so a sync.Once
// per struct would not guard them; one lock for the package does. It is held
// for a look and a close only, and taken on a failure and once at the end of a
// node (ComputePipesContext.DoneAll).
var doneCloseMu sync.Mutex

// closeDone closes done unless it is closed already, and says whether this call
// closed it. Every close of a done channel in this package goes through it.
func closeDone(done chan struct{}) bool {
	doneCloseMu.Lock()
	defer doneCloseMu.Unlock()
	select {
	case <-done:
		return false
	default:
		close(done)
		return true
	}
}
