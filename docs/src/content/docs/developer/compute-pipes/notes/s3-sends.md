---
title: "Sending to S3: what is retried, and what cannot be"
description: "How compute pipes and the reports send objects to S3 under throttling: a bounded, jittered retry on throttling and transient errors, a body re-read from its start on each attempt, a streamed body sent once, one S3 client per process, and a stage written to but found empty failing the run instead of being skipped."
kind: explanation
sidebar:
  order: 17
---

**Recorded 2026-11-27.**

**The symptom.** Several pipelines started at once, each with many nodes writing partitions, failed on
S3 sends and on file handles instead of waiting. Starting the same runs again about twenty minutes
later worked.

## What a send does now

Every send of an object body or an S3-to-S3 copy goes through `awsi.RetrySend`
(`jets/awsi/s3_send_retry.go`). This covers the partition writers' S3 worker (`S3DeviceWorker`), the
`awsi.UploadToS3`, `UploadToS3FromReader` and `UploadBufToS3` uploads, and the single-part copy and
each part copy of `awsi.MultiPartCopy`, and since release 4.1.26 the creation, the completion and the
abort of its multipart upload too. Until 2026-11-27 the part copy kept a retry of its own, four more
attempts on any error, an access denied included. A failed send is tried again only when the error is
one that may change:

- S3 throttled it (`SlowDown` and the other throttling codes the SDK knows);
- the SDK classes it as transient (a 500, 502, 503 or 504, a request timeout, a connection reset);
- the SDK's own retry quota ran out (`retry quota exceeded`).

An error that will not change is returned at once, such as access denied, a missing bucket, or a
cancelled context. Before each retry the send waits a jittered, doubling backoff of about 1, 2, 4, 8,
16, 30 and 30 seconds. Each wait is drawn from the upper half of its step. The send gives up after
eight attempts, roughly 45 to 90 seconds in all. Each retry is logged with the object, the attempt
and the error:

```
S3 send s3://<bucket>/<key>: attempt 2 of 8 failed, retrying in 1.852s: ... api error SlowDown: ...
```

The SDK still retries each request on its own underneath this, as it always has.

## A failed part aborts the multipart copy, and nothing completes it

**Until release 4.1.26 `awsi.MultiPartCopy` still completed an upload after aborting it.** When a
part copy failed, the worker aborted the upload, and the collector then sent the completion anyway,
with the parts copied so far, which failed on the aborted upload and was logged as a second error.
The copy also returned at the first error, while the other part copies and that completion were still
under way. Now the first error cancels the part copies in flight, the upload is aborted once, it is
not completed, and the copy returns only when nothing more is sent for it. The abort is sent with a
context of its own, so that an upload is aborted even when the run's context is done: an upload that
is neither completed nor aborted keeps its parts in the bucket.

A retried creation can leave an upload behind: when S3 created the upload and the answer was lost, the
retry creates a second one, and the first is neither completed nor aborted. **Since release 4.1.26
the copy aborts it** (`abortOrphanedUploads`, `jets/awsi/s3_copy_file.go`). When the creation was sent
more than once, by `RetrySend` or by the SDK's own retries underneath it (the attempts it reports
with the answer), the copy lists the multipart uploads to its destination key and aborts those
created while its own creation was being sent, whether the copy then goes on or the creation failed
in the end. S3 gives no way to name an upload when it is created, so an upload is recognised by its
key and by when S3 says it was initiated: from the time the creation took before this copy's own
upload to that upload, both in S3's clock, widened by a second. When the creation failed, there is no
upload of its own to measure from, and the window is the time the creation was sent, by the host's
clock. Another copy to the same key whose upload was created inside that window would be aborted too
and would fail; that is a second writer of the same object at the same moment. A listing or an abort
that fails is logged and does not fail the copy. A creation sent once lists nothing.

JetStore adds no lifecycle rule to a bucket unless the deployment sets `JETS_S3_LIFECYCLE_JSON`
([Bucket lifecycle rules](/docs/install/reference/stack-components/#bucket-lifecycle-rules-optional)),
and then only rules of its own, under the prefixes named; a client bucket's other lifecycle rules are
the client's. An upload left behind in a way the copy cannot see, for example by a process stopped
between the creation and its abort, is ended only by such a rule, if the bucket has one
(`AbortIncompleteMultipartUpload`, which each of the deployment's own rules carries, at 7 days).

## A body is re-read from its start, and a stream is sent once

**Until 2026-11-27 a retry sent whatever the failed attempt had left unread.** The S3 worker retried
six times at 500 ms on any error, and so did `UploadToS3FromReader`. Both did it with the body the
failed attempt had already read from. For a partition file smaller than a part, the first attempt
reads the whole file, so the retry sent an **empty object and succeeded**. This was measured with a
fake S3 that answers the first PUT with 503: the old worker sent the file, then `""`. A larger body
lost its first parts instead. The run completed with a partition missing or truncated in S3, and
nothing in the log said so.

Now the worker seeks its local file back to the start before each attempt, and the upload functions
seek a body that can seek (a file, a `bytes.Reader`, a `strings.Reader`) back to where it started.
**A body that cannot seek is sent once.** That is a pipe: a partition written with
`stream_data_out`, or a merge that streams its output. For these, only the SDK's own per-part
retries apply. Retrying one would mean holding the whole object in memory or on disk, which is what
streaming avoids. A streamed partition that fails now fails the run. Before, `WritePartition` dropped
the upload's error, the partition was missing from a run that succeeded, and the goroutine writing
into the pipe stayed blocked for the life of the process.

## One S3 client per process

**Until 2026-11-27 `awsi.NewS3Client` built a new client, and so a new HTTP transport, on every
call.** Every upload and download in `awsi` calls it. After its last request, a transport keeps up to
ten idle connections per host open for 90 seconds (the SDK's `IdleConnTimeout`). A transport that is
no longer referenced is not closed when it is collected. So each call left its sockets, which are
file descriptors, open for a minute and a half after it returned. A node that streams many
partitions, at ten connections each, could reach the process's descriptor limit. This is reasoned
from the SDK's transport defaults and was not measured on a cluster. It is the likeliest explanation
for the file-handle failures in the symptom above.

`NewS3Client` now returns one client per process, created on first use. An `s3.Client` is safe for
concurrent use and refreshes its own credentials. One shared client would also share the SDK's retry
quota, which a burst of throttling empties faster. So the shared client's retryer has no quota
(`ratelimit.None`): the SDK retries each request with its usual backoff and attempt limit, and
`RetrySend` bounds the rest. The partition writers' S3 worker pool still has its own client, made
once per node (`NewS3DeviceManager`).

## A lost stage fails the run

**Added 2026-11-28.** A reducing step lists the partitions of its input stage, under
`process_name=<p>/session_id=<s>/step_id=<read_step_id>/`, and ignores empty objects. When it finds
none, the step is skipped and the run moves on to its next step (`StartReducingComputePipes`). That
is right when the step before it wrote nothing, for example an input file with no rows or a filter
that kept none. It was also what happened to a partition lost as described above: the run completed
with its remaining steps unrun, and nothing said so. In one deployment, six runs started within 42
seconds of each other ended this way, each with a few hundred rows written to a stage that the next
step then found empty.

**Now, before skipping, the start checks what the writers recorded.** Every partition writer records
the rows it sent to each output channel, and where, in `jetsapi.pipeline_execution_channel_details`.
A stage channel's recorded destination ends in the same folder the reading step lists
(`stageStepFolder`, `jets/compute_pipes/stage_lost_guard.go`, which the writer and the listing also
use). If the session's writers recorded rows to that folder, the step is not skipped. Instead the
start fails the run with an error naming the step, the stage and the row count
(`checkEmptyStageNotLost`). A stage that was written zero rows is still skipped as before, as is a
step that reads a stage by `file_key`.

If the record cannot be read, the start logs a warning and skips the step as before. That covers a
database where `update_db` has not yet created the table, so the check never stops a run for want of
its own record.
