---
title: "Two failures closing a node's done channel"
description: "Why a second failure in a node could panic with close of closed channel until 2026-12-20, and the one helper that closes a done channel since."
kind: explanation
sidebar:
  order: 23
---

**A node has one done channel**, `ComputePipesContext.Done`, created in `actions_coordinate_cp.go` and
handed down as the `done` or `doneCh` field of the builder context, the pipe executors, the
transformation pipes, the jetrules, clustering, infer and S3 pools, the partition writers and the
table writers. Whatever fails first closes it, and everything else selects on it to stop. So any of
those goroutines may close it, and two of them failing at about the same time is ordinary: two
jetrules workers on bad bundles, a partition writer and the S3 worker uploading its file, a table
writer and the step feeding it.

**Until 2026-12-20 two failures could panic.** Most closers looked first:

```go
select {
case <-ctx.done:
default:
	close(ctx.done)
}
```

The look and the close are two steps, so two goroutines could both find the channel open, and the
second `close` panicked with *close of closed channel*. A few closers did not look at all: the
partition writer's failures in `S3DeviceWriter` (`WritePartition` and the three writers it runs, in
`jets/compute_pipes/s3_device_writter.go`), the lookup tables' preparation and the recover in
`StartComputePipes` (`compute_pipes.go`), and the recover in `StartMergeFiles`
(`pipe_executor_merge_files.go`). Each of those panicked whenever anything had failed before it, with
no race needed. Where a recover caught the panic, the node reported *close of closed channel* in place
of the failure that caused it; where none did, the process ended.

**Since 2026-12-20 every close of a done channel goes through `closeDone`**
(`jets/compute_pipes/done_channel.go`). It takes one lock for the package, looks, and closes only an
open channel, and says whether it closed it. The channels are plain `chan struct{}` shared by many
structs, so a `sync.Once` per struct would not have guarded them. The lock is held for a look and a
close, never across a send, and is taken on a failure and once at the end of every node, when
`DoneAll`, deferred in `actions_coordinate_cp.go`, closes the channel of a node that did not fail. The main merge's done channel (`MergeTransformationPipe.MainMergeDone`) goes through it too.

**What does not change:** a failed run fails as before, with the same error, and a run that does not
fail closes its done channel once, at the end, as before.

**When you add a closer**, call `closeDone`, never `close`, on a done channel. A channel with one
closer only, such as the writer's own `writerDone` in `WritePartition`, keeps its plain `close`.

The tests are in `done_channel_test.go`: many closers at once close the channel once and none panics
(`TestCloseDoneClosesOnce`), and two failures of real closers, a partition writer twice, the node then
a partition writer, and many at once, do not panic (`TestTwoFailuresCloseDoneWithoutPanic`). The first
fails within a few rounds when the lock is removed, which is the old look-then-close.
