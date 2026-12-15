package datatable

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// A secret rotation replaces the apiserver's pool and closes the one a test
// was submitted with, while the test runs and while others wait in the queue.
// Once the pool is replaced (PoolReplaced), the running test and the queued one
// are recorded on the new pool rather than failing on the closed one.
func TestRulesUnitTestsFollowTheApiserversPool(t *testing.T) {
	f := newRutFixture(t)
	release := filepath.Join(t.TempDir(), "release")
	fakeHarness(t, `while [ ! -e `+release+` ]; do sleep 0.05; done
cat > "$2" <<'JSON'
`+passResult+`
JSON`)
	submitted, err := pgxpool.New(context.Background(), f.pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	p := NewRulesUnitTestPool(RulesUnitTestPoolConfig{Size: 1, MemoryMB: 300, Timeout: 30 * time.Second})
	prev := SetRulesUnitTestExecutor(p)
	t.Cleanup(func() { SetRulesUnitTestExecutor(prev) })

	runs := f.queueRuns(t, 2)
	p.Submit(submitted, runs)
	deadline := time.Now().Add(20 * time.Second)
	for f.row(t, runs[0].Key).status != RulesUnitTestExecuting {
		if time.Now().After(deadline) {
			t.Fatal("the first run never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	PoolReplaced(f.pool)
	submitted.Close()
	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { p.wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("the pool did not finish its runs within a minute")
	}
	for i, r := range runs {
		if got := f.row(t, r.Key); got.status != RulesUnitTestPass {
			t.Errorf("run %d (%s when the pool was replaced) is %s: %s", i,
				map[int]string{0: "running", 1: "queued"}[i], got.status, got.reason)
		}
	}
}
