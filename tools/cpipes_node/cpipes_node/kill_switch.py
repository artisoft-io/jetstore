"""The kill switch: `cluster_config.kill_switch_min`, as the Go node applies it.

`newKillSwitch` (`jets/compute_pipes/actions_kill_switch.go`) is the rule, and
this module is its mirror:

- **In whole minutes, how long a node running on a Lambda may read its input.**
  Past it, the reader stops, the node finishes what it had read, records its
  shard `interrupted` with `ErrKillSwitch`'s text and raises `KillSwitch`, so
  the invocation fails and the run is failed (`ProcessFilesAndReportStatus`,
  then `StatusUpdate.CoordinateWork`). The point is to stop before the
  Lambda's own fifteen minutes stop the node with nothing recorded.
- **Measured from the start of the node's invocation, not of its process.** A
  Lambda container is reused between invocations, and a time taken at import
  would be the time of the container's first invocation. `node.coordinate`
  takes it as it starts, once per invocation.
- **A Lambda's limit only.** Go recognises a Lambda invocation by the Lambda
  context on the handler's `ctx`; here it is the `context` the Lambda runtime
  passes to `awslambda.Node.handler`, which the local driver never has.
- **Checked once per row while the node reads its input, and nowhere else.**
  This node's one reader is the `generator` source (`graph._drive`). A merge
  reads no row, and the Go merge (`StartMergeFiles`) has no check either, so
  neither does this one's. A node that has finished reading is not stopped
  while it writes, so the setting needs a margin below the Lambda's timeout.

The time is `time.monotonic` rather than the wall clock, because what is
measured is an interval within one process; the clock is a parameter, and
`now` a module attribute, so a test can move it.
"""

from __future__ import annotations

import time
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

#: `ErrKillSwitch`'s text (`jets/compute_pipes/actions_load_files.go`), which is
#: the shard's `error_message` and what the run's failure details then carry.
#: Asserted against the Go source.
ERR_KILL_SWITCH = (
    "ErrKillSwitch: the node stopped reading its input at the kill_switch_min time limit"
)

Clock = Callable[[], float]


def now() -> float:
    """The clock a node's deadline is read on, looked up at each invocation so a
    test can replace it."""
    return time.monotonic()


@dataclass(frozen=True)
class Deadline:
    """`killSwitch`: the time at which the node stops reading, or none."""

    #: In `clock`'s units; None is no kill switch.
    at: float | None = None
    clock: Clock = now

    def reached(self) -> bool:
        """The reader's check, made once per row."""
        return self.at is not None and self.clock() >= self.at


#: No kill switch: off Lambda, or no `kill_switch_min`.
OFF = Deadline()


def kill_switch_min(config: Any) -> int:
    """`cluster_config.kill_switch_min`, 0 when the document has none."""
    cluster = getattr(config, "cluster_config", None)
    return int(getattr(cluster, "kill_switch_min", None) or 0) if cluster else 0


def new_deadline(
    *, on_lambda: bool, node_start: float, minutes: int, clock: Clock = now
) -> Deadline:
    """`newKillSwitch`: the deadline of a node whose invocation started at
    `node_start`, by `clock`."""
    if minutes <= 0 or not on_lambda:
        return OFF
    return Deadline(at=node_start + minutes * 60, clock=clock)


__all__ = [
    "ERR_KILL_SWITCH",
    "OFF",
    "Clock",
    "Deadline",
    "kill_switch_min",
    "new_deadline",
    "now",
]
