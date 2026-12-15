package datatable

import (
	"testing"

	"github.com/artisoft-io/jetstore/jets/runbook"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A secret rotation replaces the apiserver's pool and closes the one the
// executor started with. An executor pointed at the new pool (SetPool) drives
// its runs on it: the step's capability is read, and its run advanced, on the
// new pool; and the JetStore operations read the apiserver's current pool.
func TestRunbookExecutorFollowsTheApiserversPool(t *testing.T) {
	f := newRbkFixture(t)
	rb, sql := oneQuery("after_rotation", `SELECT 1 AS n`, "")
	f.write("after_rotation", rb, sql)
	key := f.start(rbkKE, "after_rotation", nil)

	started, err := pgxpool.New(f.ctx, f.pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	e := NewRunbookExecutor(started, f.js, nil)
	started.Close()
	e.SetPool(f.pool)
	e.DriveRun(f.ctx, key)
	_, steps := f.run(key)
	if steps[0].Status != runbook.StepCompleted {
		msg := ""
		if steps[0].Error != nil {
			msg = *steps[0].Error
		}
		t.Fatalf("after the pool was replaced, the query step is %s: %s", steps[0].Status, msg)
	}

	ops := RunbookDataTableOps{Ctx: NewDataTableContext(started, false, false, nil, nil),
		Pool: func() *pgxpool.Pool { return f.pool }}
	if got := ops.dataTableContext().Dbpool; got != f.pool {
		t.Error("the JetStore operations read the pool their context was made with, not the current one")
	}
	if ops.Ctx.Dbpool != started {
		t.Error("reading the current pool changed the shared context")
	}
}
