---
title: Reference
description: The reference pages generated from JetStore's own source files.
kind: overview
sidebar:
  label: Overview
---

The pages in this section are **generated** when the site is built, from files that JetStore itself
reads. They are therefore as current as the code they were built with, and they are never edited by
hand: to change one, change its source.

| Page | Generated from |
|---|---|
| [Compute pipes configuration](/docs/developer/reference/generated/pipeline-configuration/) | `tools/cpipes_contract/matrix/types.csv` and `fields.csv`, the contract of the `.pc.json` pipeline configuration |
| [System tables](/docs/developer/reference/generated/system-tables/) | `jets/jets_schema.json`, the tables of the `jetsapi` schema |
| [JetRules operators](/docs/developer/reference/generated/jetrules-operators/) | `jets/compilerv2/compiler/operators.txt`, the operators the compiler accepts and the rule engine registers |
| [Hub contract](/docs/developer/reference/hub-contract/) | the registry of `jets/hub/contract`, every field that may cross from a spoke to its hub |

The compute-pipes operator types, one line each with a link to their section of the configuration
page, are listed in [Operators](/docs/developer/compute-pipes/operators/).

The generators are in `docs/scripts/`. `npm run gen` runs them; `npm run dev` and `npm run build`
run them first.

The hub contract's page is the exception: a Go test renders it from the registry and fails when the
committed page differs (`UPDATE_GOLDEN=1 go test ./jets/hub/contract/` rewrites it), so it is in git
and still never edited by hand.
