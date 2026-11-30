package compute_pipes

import (
	"context"
	"fmt"
	"log"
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

// nodeLambdaTimeoutMin is the node Lambdas' timeout, in minutes: the stack gives
// the Go, native and Python node functions 15 minutes (BuildCpipesLambdas,
// cdk/jetstore_one/stack/build_cpipes_lambdas.go), which is also the most a
// Lambda can be given. It is not a setting, so the warnings below compare with
// this copy, which TestTheNodeLambdaTimeoutIsTheStacks holds to the stack's.
const nodeLambdaTimeoutMin = 15

// killSwitchMinWarning is the warning for a kill_switch_min that can never
// fire, "" when it can. The kill switch is measured from the node's
// invocation, so at the Lambda's timeout or past it the Lambda stops the node
// first, and the node does not record its shard interrupted as the kill switch
// has it do. Given at save (ValidateConfigDocument) and at each step's start
// (warnKillSwitchMin), and a warning in both, since it does not stop a run that
// ends in time.
//
// It says it applies to the steps that run on a Lambda because the save cannot
// tell which those are: use_ecs_tasks_when is evaluated at each step's start,
// and a step's when may skip it. So a document whose steps all run on the ECS
// task, where there is no kill switch, is warned of too.
func killSwitchMinWarning(killSwitchMin int) string {
	if killSwitchMin < nodeLambdaTimeoutMin {
		return ""
	}
	return fmt.Sprintf("kill_switch_min is %d: for the steps that run on a Lambda, the Lambda's %d-minute timeout "+
		"stops the node first, so the kill switch never fires; set it below %d, with a margin for what the node "+
		"does after it stops reading. A step that runs on the ECS task has no kill switch",
		killSwitchMin, nodeLambdaTimeoutMin, nodeLambdaTimeoutMin)
}

// warnKillSwitchMin logs killSwitchMinWarning for a step whose nodes run on a
// Lambda. The start reports nothing else to the run, so the log is where the
// warning goes.
func warnKillSwitchMin(sessionId string, stepId int, killSwitchMin int) {
	if w := killSwitchMinWarning(killSwitchMin); w != "" {
		log.Printf("%s step %d: warning: %s", sessionId, stepId, w)
	}
}
