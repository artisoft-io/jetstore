package compute_pipes

import (
	"context"
	"time"

	"github.com/aws/aws-lambda-go/lambdacontext"
)

// The kill switch: cluster_config.kill_switch_min, in whole minutes, is how long
// a node running on a Lambda may read its input. Past it, the reader returns
// ErrKillSwitch, so the node stops before the Lambda's own time limit stops it,
// records its shard "interrupted" with that error, and fails its worker
// (ProcessFilesAndReportStatus).
//
// **Measured from the start of the node's invocation, not of its process.** A
// Lambda container is reused between invocations, so a time taken when the
// process started (a package variable, until 2026-11-28) is the time of the
// container's first invocation: every later invocation of a warm container
// would have measured from it. CoordinateComputePipes takes the time as it
// starts, once per invocation.
//
// **A Lambda's limit only.** It applies when the node runs in a Lambda
// invocation, which is when its context carries the Lambda's context. The ECS
// task has no such limit, and a step runs there because it may take longer
// than a Lambda can.
//
// **Checked per row by every reader of a node's input** (csv, fixed width, xlsx,
// parquet, and the generator, in the main input and in merge channels), and
// nowhere else: a node that has finished reading is not stopped while it
// writes, runs rules or merges, so the setting needs a margin below the Lambda
// timeout for what the node does after it stops reading.
type killSwitch struct {
	at time.Time // zero: no kill switch
}

// newKillSwitch is the kill switch of a node whose invocation started at
// nodeStart, with ctx the invocation's context.
func newKillSwitch(ctx context.Context, nodeStart time.Time, killSwitchMin int) killSwitch {
	if killSwitchMin <= 0 {
		return killSwitch{}
	}
	if _, onLambda := lambdacontext.FromContext(ctx); !onLambda {
		return killSwitch{}
	}
	return killSwitch{at: nodeStart.Add(time.Duration(killSwitchMin) * time.Minute)}
}

// reached is the readers' check, made once per row.
func (k killSwitch) reached(now time.Time) bool {
	return !k.at.IsZero() && !now.Before(k.at)
}
