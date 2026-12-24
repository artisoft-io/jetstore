---
title: "An S3 upload that fails in the partition writers' workers"
description: "Why a failed upload left the other S3 workers of a node blocked for ever until 2026-12-20, and what the S3 device manager does with an upload error since."
kind: explanation
sidebar:
  order: 22
---

**The shape is the jetrules pool's**, described in
[A jetrules step that fails in two workers at once](/docs/developer/compute-pipes/notes/jetrules-worker-errors/),
and so was the fix, one day later.

**Until 2026-12-20.** The workers that put a node's local partition files to S3
(`S3DeviceWorker.DoWork` and `processTask`, `jets/compute_pipes/s3_device_worker.go`) report to one
unbuffered channel, read by a result collector started in `startS3DeviceManager`
(`jets/compute_pipes/s3_device_manager.go`). A worker whose upload fails, after `awsi.RetrySend`
has given up, sends its error there, then to the node's error channel, closes `done` and returns. The
collector stopped reading at the first error, so every other worker then blocked for ever on its own
report: a second failed upload, or the count it sends when the task channel closes.

**Unlike the jetrules pool, the shard did not hang**: the collector still sent its result and closed
`S3PutObjectResultCh`, which is all the node waits for, and the error reached the node's error channel
too. What stayed were the blocked workers and the goroutine waiting for them, in a Lambda environment
that is reused for the next shard. And the collector's last step was a select between sending its
result and `done`, which a failing worker had closed by then, so the error was missing from the
result about half the time.

**Since 2026-12-20:**

- the collector reads every result until the pool closes its channel, keeping the first error, closes
  `done` if no worker has, and tries the send of its one result before looking at `done`;
- a worker's final count selects on `done`; its error report does not, since the collector reads it
  and `done` may already be closed by another step.

A node whose uploads all succeed is unchanged: `done` is closed only when something fails. After a
failed upload, the node now waits for the uploads the other workers already hold or have queued
before it reads the S3 result, where it used to leave them running behind it. They are not skipped,
as the jetrules pool's bundles are once `done` is closed.

The test is `TestS3DeviceManagerUploadErrors` (`jets/compute_pipes`, an `httptest` stub of S3, no
AWS account).

**The clustering pool** (`NewClusteringPoolManager`, `clustering_pool_manager.go`) has a collector of
the same shape, which stops at the first error, but its workers (`ClusteringWorker.DoWork`) never
report one, and their only report selects on `done`, so it cannot leave a worker blocked. **The infer
pool** (`inferPoolManager`) has no result collector: a failing worker interrupts the step through
`interrupt`, once, with a send to the error channel that does not block.
