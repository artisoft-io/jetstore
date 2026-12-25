---
title: "Refuse one record"
description: "How a rule keeps one entity out of every output with jets:Rejected, what is reported, and how it differs from jets:exception."
kind: how-to
sidebar:
  order: 7
---

A rule refuses an entity by typing it `jets:Rejected`, since release 4.1.32. The entity is written to
no output of the step, and the session's other entities are written as usual. `jets:rejection_reason`,
a text, is optional and is put in the error message.

```
[RejectNegativeAmount]:
  (?claim rdf:type acme:Claim).
  (?claim acme:amount ?amount).[?amount < 0]
  ->
  (?claim rdf:type jets:Rejected).
  (?claim jets:rejection_reason "negative amount")
;
```

Nothing is configured: the class and the property are in `data_model/jets_model.jr`, which JetStore
installs, and a rule file that imports it can use them once the workspace is compiled with the release.

## What is reported

Each rejected entity is one row of
[`process_errors`](/docs/developer/workspace/system-tables/), with the entity's `jets:key` in
`row_jets_key` and the message `entity rejected by a rule: negative amount`, or without the reason
when no rule gives one. Several reasons are sorted and joined with `; `. Its code is
`jetrules: entity rejected by a rule`.

- **It counts toward `max_error_count`** like any other error of the operator. Past it, entities are
  still refused and counted, but no row is written.
- **`pipeline_execution_details.rejected_records_count` counts them all**, each once per rule session
  however many output channels would have taken it, and so does `errors_count`.
- **An entity that is not extracted anyway is neither reported nor counted**: one of a look-back
  period, one injected, or one of a class no output channel takes.

## What it does not do

- **It does not fail the session.** `on_error` does not apply, and the session's rules go on: test for
  `jets:Rejected` in a rule that should skip a rejected entity.
- **It does not reach other entities.** An entity that a rejected one refers to is written unless it is
  rejected too. An entity that refers to a rejected one keeps the reference in its own column.
- **Inside another entity's `json`, `toon` or `briefing_prose` column, a rejected entity is left out**,
  and reported if it was not already.

## `jets:Rejected` or `jets:exception`

| | `jets:Rejected` | `jets:exception` |
|---|---|---|
| Set on | an entity | the session, `jets:iState` |
| Output | the entity is left out | decided by `on_error`, for the whole session: written by default |
| `row_jets_key` | the entity's key | the input row's key, when the session has one row |
| `rejected_records_count` | counted | not counted |

The code is `jets/compute_pipes/jetrules_rejections.go`, and its test `jetrules_rejections_test.go`
runs the rules of `jets/jetrules/test_ws/jet_rules/test_rejected_main.jr`.
