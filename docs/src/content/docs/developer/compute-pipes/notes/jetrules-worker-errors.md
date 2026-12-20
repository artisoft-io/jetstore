---
title: "A jetrules step that fails in two workers at once"
description: "Why a jetrules error could hold a shard until the Lambda timeout, and what a step does with a worker error since 2026-12-19."
kind: explanation
sidebar:
  order: 21
---

**Symptom, until 2026-12-19.** A jetrules step meets an error in its workers, for instance an input
row typed with a class that has no columns (`error: no columns found for rdf:type ... in input
record`, from `assertInputRow`). Each shard logs the error, then nothing more. Its COPY connections
into the output tables, `jetsapi.process_errors` among them, stay open with the server waiting on the
client (`ClientRead`), and the run fails when the Lambda times out, at 900 s, not when the error
happened. A shard that met the error once failed at once.

**Cause: a result collector that stopped reading.** The workers of a jetrules step
(`JrPoolWorker.DoWork`) report to one unbuffered channel, read by a collector goroutine started in
`NewJrPoolManager`. A worker that fails sends its error there before it returns. The collector stopped
at the first error, so a second worker that failed blocked on its send for ever. The pool then never
finished: `JetrulesTransformationPipe.Finally` waits for it, `StartFanOutPipe` closes the step's
output and error channels only after `Finally` returns, and a table writer (`WriteTableSource.Next`)
waited for the next row of a channel that was never closed, with its COPY open.

**Measured** on the C++ engine over `test_ws`, 200 bundles, eight trials each: with every bundle
failing, the step hung in every trial for a pool of 2, 4 and 10 workers; with one failing bundle, in
none; with two, three or ten failing bundles in a pool of 10, in four or five trials of eight. A pool
of one worker never hangs, as no second worker can fail. The chance depends on how many failing
bundles reach the pool after the first: once the step had failed, `Apply` still handed a bundle to an
idle worker about half the time, because it selects between the send and `done` and both are ready.

**Since 2026-12-19:**

- the collector reads every result until the pool closes its channel, keeping the first error, and
  delivers it before looking at `done`, which a select between the two had dropped about half the time;
- a worker drains the bundles still handed to it once `done` is closed, without running them;
- a table writer ends its COPY when `done` is closed, with the rows already sent, as it already did
  when it saw `done` before waiting.

So a step whose workers fail ends within a second, with the error in the shard's status, and the run
fails then. Nothing changes for a step without errors: `done` is closed only when something fails.

The tests are `TestJetrulesPoolWorkerErrorFailsTheStep` (`jets/compute_pipes`, needs the C++
engine) and `TestWriteTableEndsItsCopyOnDone` (needs `JETS_TEST_DSN`).
