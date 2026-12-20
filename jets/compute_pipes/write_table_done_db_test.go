// A table writer whose channel is never closed ends its COPY when the step
// fails (WriteTableSource.Next). Until 2026-12-19 it waited for the next row
// alone, so a writer fed by a stage that had hung after the step failed held its
// COPY into process_errors open, the server waiting on the client, until the
// Lambda timed out.
//
// Needs JETS_TEST_DSN (any throwaway database; the test installs the table it
// names and drops it after); skipped otherwise.
package compute_pipes

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestWriteTableEndsItsCopyOnDone(t *testing.T) {
	pool := manifestTestPool(t, "process_errors")
	ctx := context.Background()
	const session = "write-table-done"

	// The channel is never closed, as the channel of a stage that hung.
	source := make(chan []any)
	// Closed at the end, so that a writer still waiting ends and the pool's
	// cleanup, which waits for its connections, does not hang the test with it.
	t.Cleanup(func() { close(source) })
	done := make(chan struct{})
	errCh := make(chan error, 4)
	columns := []string{"session_id", "error_message"}
	wt := NewWriteTableSource(source, pgx.Identifier{"jetsapi", "process_errors"}, columns,
		DefaultErrorChannelSpecName, DefaultErrorTableKey, DefaultErrorChannelSpecName, done, errCh)
	resultCh := make(chan ComputePipesResult, 1)
	go wt.WriteTable(pool, done, resultCh)

	for i := range 3 {
		source <- []any{session, fmt.Sprintf("error %d", i)}
	}
	// The COPY is open, waiting for the next row.
	if err := waitForCopy(ctx, pool, true); err != nil {
		t.Fatal(err)
	}
	close(done)

	var r ComputePipesResult
	select {
	case r = <-resultCh:
	case <-time.After(10 * time.Second):
		t.Fatal("the writer did not end its COPY within 10s of done: it waits for a row that never comes")
	}
	if r.Err != nil || r.CopyRowCount != 3 {
		t.Errorf("result %d rows, error %v; want the 3 rows sent before done and no error", r.CopyRowCount, r.Err)
	}
	if len(errCh) > 0 {
		t.Errorf("the writer reported %v", <-errCh)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.process_errors WHERE session_id = $1`,
		session).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("%d rows in process_errors, want the 3 sent before done", n)
	}
	if err := waitForCopy(ctx, pool, false); err != nil {
		t.Error(err)
	}
	if got := pool.Stat().AcquiredConns(); got != 0 {
		t.Errorf("%d connections still acquired, want the writer's released", got)
	}
}

// waitForCopy waits up to 5s for a COPY into process_errors to be running on
// the server (open) or not (!open).
func waitForCopy(ctx context.Context, pool interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, open bool) error {
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE query LIKE 'copy %process_errors%' AND state = 'active' AND pid <> pg_backend_pid()`).Scan(&n); err != nil {
			return err
		}
		if (n > 0) == open {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("COPY into process_errors running: %v, want %v", n > 0, open)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
