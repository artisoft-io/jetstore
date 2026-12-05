---
title: "The segmented EDI layout format"
description: "The layout file the segmented EDI parser reads, its eight sections, what the parser does with a file, the control report it writes, and the edi_layout command."
kind: reference
sidebar:
  order: 6
---

A **segmented EDI file** is a file of segments, each ended by a terminator, whose elements, components
and repetitions are separated by characters the file's own interchange header declares. JetStore's
parser for them, `jets/edi/segmented`, knows no transaction: everything it knows about a standard is
in a **layout file**, one per transaction and version. Added 2026-12-04.

- The layout is JSON, named `<anything>.edilayout.json` (`segmented.LayoutSuffix`). The suffix says
  what the file is, and no other JetStore file type's suffix overlaps it.
- Its JSON Schema is `jets/edi/segmented/schema/edilayout.schema.json`. `segmented.ValidateLayout`
  runs the schema and then the checks a schema cannot make (see [Validation](#validation)).
- A layout is a file of the **deployment**, installed where the pre-processor reads it, and never of a
  workspace. The Workspace IDE's save refuses one (see [The save-time row](#the-save-time-row)).
- The example throughout is `jets/edi/segmented/testdata/widget_notice.edilayout.json`, a *Widget
  Shipment Notice* of a fictional standard invented for the tests, with a sample file beside it,
  `widget_notice.txt`.

## The sections

| Section | Holds |
|---|---|
| `formatVersion` | `1` |
| `identity` | The transaction and version the layout describes, and the envelope header element carrying each |
| `syntax` | Where the interchange header carries the element, component and repetition separators and the segment terminator |
| `envelope` | The interchange, group and transaction control segments, and the elements carrying their control numbers and counts |
| `segments` | Each segment's elements, in position order: type, length, whether required, repetition, components |
| `loops` | The loop tree: each loop's opening segment, qualifier, parent, repeat bounds and member segments; a hierarchical level's identifiers |
| `qualified` | For a segment repeated in one loop, the element whose value tells its occurrences apart |
| `records` | The flat record types emitted: the loop, the object type, and each column's source |
| `controls` | The totals to reconcile, and what an element fault does |

Element positions are 1-based throughout: element 1 is the first after the segment identifier.

### `identity`

```json
"identity": {
  "transaction": "WSN", "version": "0100",
  "transactionAt": { "segment": "TXH", "element": 1 },
  "versionAt": { "segment": "GHD", "element": 6 }
}
```

Both `…At` segments must be envelope headers. A transaction whose values differ from the layout's
rejects the file. A `Library` of layouts selects the layout by these two values, so no two layouts of
one library may share them (the *version key*).

### `syntax`

```json
"syntax": {
  "elementSeparator": { "offset": 3 },
  "repetitionSeparator": { "element": 5 },
  "componentSeparator": { "element": 6 },
  "segmentTerminator": { "offset": 43 }
}
```

Each separator is located by exactly one of: `offset`, the 0-based character position from the start of
the interchange header; `element`, the value of that element of the interchange header (component and
repetition separators only); or `value`, a fixed character, one ASCII character other than a letter or
digit. The element separator and the terminator take `offset` or `value`, since they are needed to split
the header. The component separator is required when any element has `components`, and the repetition
separator when any element `repeats`; otherwise they are optional. A file whose separators collide, or
are letters or digits, is rejected. A
UTF-8 byte order mark and whitespace before the header are skipped, and line breaks between segments
are ignored.

### `envelope`

```json
"envelope": {
  "interchange": { "header": "IHD", "trailer": "ITR", "controlNumber": { "header": 4, "trailer": 2 }, "count": 1 },
  "group":       { "header": "GHD", "trailer": "GTR", "controlNumber": { "header": 5, "trailer": 2 }, "count": 1 },
  "transaction": { "header": "TXH", "trailer": "TXT", "controlNumber": { "header": 2, "trailer": 2 }, "count": 1 }
}
```

`group` is optional, for a standard with none. `controlNumber` names the header and trailer elements that
must carry the same value; `count` the trailer element carrying a count, whose meaning is fixed: an
interchange counts its groups (its transactions when there is no group level), a group its
transactions, a transaction its segments, header and trailer included. Every envelope segment must be
declared in `segments` and be distinct.

### `segments`

```json
"MSR": { "elements": [
  { "name": "measure", "required": true, "components": [
    { "name": "kind", "type": "id", "required": true }, { "name": "unit", "type": "id" } ] },
  { "name": "value", "type": "decimal" } ] }
```

Each element and component may give `name`, `type` (`string`, the default, `id`, `integer`, `decimal`,
`date` as `YYYYMMDD` or `YYMMDD`, `time` as `HHMM`, `HHMMSS`, `HHMMSSd` or `HHMMSSdd`), `min` and `max`
length (digits only for a number), and `required`. A number may carry a leading `-` and never a leading
`+`, in an element, a normalised column and a total alike, and year `0000` is not a date. An element declares `repeats` when it may carry several values separated by
the repetition separator, and `components` when it is a composite. **Neither separator is applied to an
element that does not declare it.**

### `loops`

```json
"loops": [
  { "id": "notice", "segment": "TXH", "segments": ["BEG", "TOT", "NTE"] },
  { "id": "ship_from", "parent": "notice", "segment": "PTY",
    "qualifier": { "element": 1, "values": ["SF"] }, "max": 1, "segments": ["ADR", "CTC"] },
  { "id": "shipment", "parent": "notice", "segment": "SHP", "min": 1, "segments": ["RFN", "DTX", "NTE"] },
  { "id": "package", "parent": "shipment", "segment": "PKG", "segments": ["MSR"] },
  { "id": "item", "parent": "package", "segment": "ITM", "segments": ["CHG", "PID"] }
]
```

Exactly one loop, the **root**, has no `parent`; it is the transaction and opens with the transaction
header. Every other loop opens with its `segment` under an instance of its `parent`, and, with a
`qualifier`, only when that element's (and `component`'s) value is one of its `values`. `segments` are
its other segments; a loop's opening segment is never also its member. `min` and `max` bound the
instances under one parent instance (`max` 0 is unbounded).

A hierarchical level carries its identifiers in its opening segment: `"hierarchy": { "id": 1, "parent": 2 }`.
The parser checks that a level's parent identifier is the identifier of the hierarchical level it nests
under, empty at the top, and that no identifier is used twice in a transaction.

**How the parser places a segment.** From the innermost open loop outwards, at each open loop: a child
loop it opens (qualifier matching) is opened, closing any deeper loops; otherwise, if it is a member, it
is read there. A segment that opens a loop of the layout with a qualifier value the layout does not know
opens an *unrecognised loop*, named `<parent>/?<segment>`, whose segments are all reported unmapped. Any
other segment is read in the innermost loop and reported unmapped there.

### `qualified`

```json
"qualified": [
  { "loop": "shipment", "segment": "RFN", "element": 1, "values": ["PO", "BL", "IV"] },
  { "loop": "package", "segment": "MSR", "element": 1, "component": 1, "values": ["WT", "VL"] }
]
```

Within `loop`, the occurrences of `segment` are told apart by the value of `element` (and `component`).
`values` are the values the layout knows. A column reading the segment in that loop names one.

### `records`

```json
{ "name": "item", "loop": "item", "objectType": "WidgetItem", "columns": [
  { "name": "shipment_position", "generated": "position", "loop": "shipment" },
  { "name": "item_position", "generated": "position" },
  { "name": "sku", "segment": "ITM", "element": 2 },
  { "name": "package_weight", "loop": "package", "segment": "MSR", "qualifier": "WT", "element": 2 },
  { "name": "colour", "segment": "PID", "element": 1, "component": 1 } ] }
```

A record's `name` is its file's name, so `control_report` is reserved for the control report. A record
type is emitted once per completed instance of its `loop`, as a file registered with its
`objectType`. With `"each": { "segment": "CHG" }` it is emitted once per occurrence of that segment in
the instance (of one `qualifier` value, when given); with `"each": { "segment": "CHG", "groups": { "first": 2, "size": 3, "count": 3 } }`
once per **non-empty element group** of each occurrence: elements 2–4, 5–7 and 8–10 here. A column of
such a record reading the segment with no `occurrence` reads the current occurrence, so the segment's
other elements are carried on each record.

Each column has one source:

| Source | Fields | Value |
|---|---|---|
| A path | `segment`, `element`, and optionally `loop`, `qualifier`, `occurrence`, `component`, `repetition` | The element of the `occurrence` (default 1) of `segment`, of the `qualifier` value when the segment is qualified in the loop, in the instance of `loop` |
| An envelope header | `envelope` (`interchange`, `group`, `transaction`), `element`, optionally `component`, `repetition` | The element of that level's current header |
| A group element | `groupElement` | The nth element of the current element group |
| Generated | `generated`, optionally `loop` | `transaction` or `group`: the 1-based ordinal in the file. `instance`: the ordinal of the loop instance among that loop's instances in the transaction. `position`: its position among its parent instance's instances of that loop. `occurrence`, `elementGroup`: of an `each` record |

A path's `loop` defaults to the record's. It may be the record's loop, an ancestor (whose segments read
before the record's instance completes), or a descendant reached only through loops of `max` 1. **One
`position` column per enclosing loop** gives every record its parents' positions, so a child record is
joined to its parent without relying on file order.

A column may be **normalised** for its reader's contract:

```json
{ "name": "ship_date", "segment": "DTX", "qualifier": "SH", "element": 2, "normalise": { "date": "YYYYMMDD" } }
{ "name": "credit", "groupElement": 2, "normalise": { "decimal": true, "negate": true } }
```

| Field | Effect |
|---|---|
| `date` | The input pattern, with `YYYY` or `CCYY`, `YY`, `MM`, `DD` and literal characters; the output is `YYYY-MM-DD`. A two-digit year is 20YY below 50 and 19YY from 50 |
| `decimal` | A number in canonical form: no leading zeros, `0.5` for `.5`, no trailing point; the places given are kept |
| `impliedDecimals` | Reads an integer as having that many implied places (`1250` with 2 is `12.50`); implies `decimal` |
| `negate` | Flips the sign of a number; zero stays unsigned |

A value that cannot be normalised is written empty and counted among the element faults under its record
and column.

### `controls`

```json
"controls": {
  "elementFaults": "report",
  "totals": [
    { "name": "item_count", "count": { "loop": "item" }, "total": { "segment": "TOT", "element": 1 } },
    { "name": "total_value", "sum": [ { "loop": "item", "segment": "ITM", "element": 4 } ],
      "total": { "segment": "TOT", "element": 2 } },
    { "name": "package_count", "scope": "shipment", "count": { "loop": "package" },
      "total": { "segment": "SHP", "element": 3 } }
  ]
}
```

A total compares, in every instance of its `scope` (default the root), the value the sender gave,
`total`, read in that instance, with one the parser computes in it: the `sum` of its terms over the
instance and its descendants (exact decimal arithmetic; a term's `sign` may be `-1`), or a `count` of
instances of a loop below the scope, or of occurrences of a segment. A missing total fails the control
unless `optional`. In the root, the transaction trailer may carry the total. A `total` read from the
scope's own opening segment (or the trailer) takes no `qualifier` or `occurrence`, since there is one,
and a `repetition` only of an element that repeats: a path that could never be read is refused rather
than left to make an optional control absent for ever.

`elementFaults` is `report` (the default), which counts an element that breaks its definition in the
report, or `reject`, which rejects the file for one.

## What the parser does with a file

`segmented.NewParser(layout)` validates and compiles a layout; `Parser.Parse(reader, sink)` reads one
file. A `segmented.Library` (`LoadLibrary`) holds several layouts and selects one by the file's
transaction and version.

- **Every segment no record reads is counted** as *unmapped*, by loop, segment and qualifier value, with
  whether the layout declares it at all. None is dropped silently. Envelope segments are not counted.
- **Every segment a record reads that reached no written record is counted** as *unemitted*, the same
  way: an `each` occurrence whose element groups are all empty, or a segment read only by a record type
  that wrote no record for its instance (a segment read only by an `each` record, in an instance with
  none of its occurrences). A file can then be reconciled segment by segment: read and written,
  unmapped, or unemitted.
- **The file's identity is checked on whichever envelope header carries it**, the interchange header
  included.
- **A file is rejected whole** when its envelope fails (a segment out of place, a control number or
  count that does not match, no interchange trailer, content after it, separators that cannot be read),
  its structure fails (a transaction or version not the layout's, a loop beyond its `max` or below its
  `min`, a hierarchical parent that does not match), or a total fails. The records go to a `Sink`, which
  publishes nothing before `Commit`; a rejected file's sink is discarded, so it yields no partial output.
  The directory sink, `segmented.DirSink`, writes each record file under a temporary name and publishes
  them all or none: it never replaces a file already there, and on any failure removes what it had
  published.
- A segment longer than 1 MiB (`MaxSegmentLength`) rejects the file.

## The control report

Every file gets a control report, accepted or rejected, in two forms written beside the records:

- **`control_report.json`**, the `segmented.Report` as one JSON object: whether the file was accepted and
  why not, the separators, the counts of interchanges, groups, transactions and segments, the records
  written by type, the unmapped and the unemitted segments, the element faults, and every control (the envelope's and the
  layout's totals) with the value the sender gave, the value computed and the status, `matched`,
  `failed` or `absent`.
- **`control_report.csv`**, the same content as one comma-separated table with a header row, one row
  per fact, for a pipeline to register and load like any delimited file. Its columns are
  `segmented.ControlReportColumns`; the first, `section`, says which others a row fills (`file`,
  `envelope`, `fault`, `record`, `unmapped`, `unemitted`, `element_fault`, `control_total`, `control`). The suggested
  object type for it is **`EdiControlReport`** (`segmented.ControlReportObjectType`).

## The edi_layout command

`edi_layout` works on layouts offline, with no apiserver, database or cloud account. Build it from the
repository root:

```bash
go build -o edi_layout ./jets/cmds/edi_layout
```

```bash
edi_layout validate <layout file or directory>...
edi_layout parse <layout file or directory> <input file> <out dir>
```

- **`validate`** runs every check of `segmented.ValidateLayout` on each layout, and, given several or a
  directory, checks that no two share a version key. It prints each finding with its severity, code and
  JSON Pointer, and exits 1 when any is an error.
- **`parse`** writes one `<record>.csv` per record type into the output directory, comma-separated with a
  header row, and the two control reports, exactly as the pre-processor does. The output directory must
  be new or empty: a directory holding anything is refused, with exit status 2 and nothing written, so a
  rejected file's report is never read beside an earlier run's records. A rejected file writes the
  control reports only and exits 1. Given a directory of layouts, it selects one by the file's
  transaction and version.

Exit status: 0 valid or accepted, 1 invalid or rejected, 2 a usage or I/O error. For example, with the
fictional standard:

```bash
edi_layout parse jets/edi/segmented/testdata/widget_notice.edilayout.json \
  jets/edi/segmented/testdata/widget_notice.txt /tmp/widget_out
```

## The pre-processor Lambda

`cdk/jetstore_one/lambdas/edi_preprocess` runs the parser on files landing in S3, before the normal
registration. It is optional, built only when the stack sets `JETS_EDI_LAYOUTS_DIR`
([Stack components](/docs/install/reference/stack-components/#segmented-edi-pre-processor-lambda-optional)).

**The layouts are installed at the image build, outside the workspace tree.** The build copies a
directory of layouts to the root of the workspace's build context and names it with the build
argument `EDI_LAYOUTS_DIR` (a hidden name such as `.edi_layouts`). `Dockerfile.compile_ws` checks them
as a set with `edi_preprocess check-layouts`, moves them to `/edi_layouts`, and
`Dockerfile.cpipes_native_lambda_ws` copies that directory into the per-workspace cpipes Lambda image,
which carries the `edi_preprocess` binary. Neither the compile, the workspace archive, the IDE nor the
agentic layer sees them, and they are not deleted from the image: the Lambda reads them at its start.
A workspace that uses none gets an empty `/edi_layouts`.

**What it does with a file.** It is notified of each object created under `JETS_s3_EDI_PREFIX`, whose
key carries the usual `client=`, `org=` and `object_type=` components. For a raw file
`<edi prefix>/<dir>/object_type=<raw>/<more>/<name>`:

| Outcome | What is written |
|---|---|
| Accepted | `<input prefix>/<dir>/object_type=<record's objectType>/<more>/<name>/<record>.csv`, one per record type that has records, then `.../object_type=EdiControlReport/<more>/<name>/control_report.csv` |
| Rejected | the raw file at `<error prefix>/<dir>/object_type=<raw>/<more>/<name>`, with `<name>.control_report.json` and `<name>.control_report.csv` beside it, then the control report under the input prefix as for an accepted file |

- **The control report under the input prefix is written last** and is registered like any file, with
  the object type `EdiControlReport`, so a reader of control reports sees rejected files too. A record
  type with no record writes no file, so no pipeline starts on an empty one; the control report counts
  it as 0.
- **Each raw file's outputs are under a directory of its own name**, so two files never share a file
  key. With `JETS_SENTINEL_FILE_NAME` set, an empty sentinel follows the data in each directory.
- **A retried or repeated event writes nothing twice.** A file whose control report is under the input
  prefix is not processed again, and each output already present is left as it is, so a retry after a
  partial run writes only what is missing and registers nothing twice.
- **A file is refused unread** when it is larger than `JETS_EDI_MAX_FILE_MB` (default 2048), or when
  its key has no `object_type=` component; the report says why.
- Nothing is written under the raw files' prefix, and the prefixes may not contain one another, so the
  Lambda is never notified of its own output and the register-key Lambda never sees a raw file.

**Limits, measured 2026-12-04** with `edi_layout parse`, which does what the Lambda does between the
download and the upload, on files of the fictional standard (one workstation core):

| File | Time | Peak memory | Record files |
|---|---|---|---|
| 63 MB, one transaction | 7.2 s | 17 MB | 115 MB |
| 63 MB, 100 transactions | 7.1 s | 17 MB | 112 MB |
| 630 MB, one transaction | 72.7 s | 17 MB | 1.2 GB |

So about 8.7 MB/s with the records written, and **memory does not grow with the file**: an instance's
segments are released when its records are emitted, unless a record of an ancestor reads them. The
default limit of 2 GB is about four minutes of parsing at that rate, a quarter of the Lambda's 15
minutes, and the file, its records and the reports fit the 10 GB of ephemeral storage. A layout with
more columns per record writes more than 1.8 times its input, and a record of the root that reads a
repeated descendant's segments keeps them for the whole transaction; measure a real layout before
raising the limit.

## Validation
## Validation

`segmented.ValidateLayout` checks, each finding with a JSON Pointer into the layout:

- the **schema**;
- that the **references resolve**: every loop, segment and record a section names exists, the loop tree
  has one root opened by the transaction header and no cycle, and the identity is read from envelope
  headers;
- that **loops are distinguishable**: two loops with the same opening segment whose parents can be open
  at once (siblings, a parent and its child, a grandchild and its grandparent, an uncle and its nephew:
  any two whose parents lie on one path from the root) have qualifiers on one element with disjoint
  values. A member that a loop always takes instead, because the loop opens with it unqualified under
  the member's own loop or under one of its descendants, is an error (`unreachable_member`,
  `captured_member`); a member that shadows the opening of a loop under an ancestor is a warning
  (`shadowed_opener`);
- that a **record's name is not reserved** and the **separators the layout needs are located**;
- that **every column path resolves**, and every control's: the segment is read in the loop, the loop is
  the record's, an ancestor or a single descendant, a group element is within its groups;
- that **element positions are within their segment**, and components within their element;
- that the **qualifier mappings are unique**: one `qualified` entry per loop and segment, each value
  once, and a column names a known value exactly when its segment is qualified.

That **version keys are unique** is a check of a set of layouts, `segmented.ValidateLayoutSet`, which
`LoadLibrary` and `edi_layout validate` run.

## The save-time row

The Workspace IDE's save dispatches through `workspaceFileValidators`
(`jets/datatable/workspace_file_validators.go`, see
[Add a workspace file type](/docs/developer/how-to/add-a-workspace-file-type/)). The row for
`.edilayout.json` is `segmented.ValidateInWorkspace`, and it **refuses every layout**, valid or not: a
layout is read from the deployment's layouts directory, so one saved into a workspace would be read by
nothing. The refusal also reports what `ValidateLayout` finds. The IDE lists no section for the suffix.

## Limits

- One interchange per file: content after the interchange trailer rejects the file.
- No release (escape) character: a separator character cannot appear inside a value.
- A context column reads an ancestor's segments as they stand when the record's instance completes, so
  an ancestor segment that comes after its child loops is not yet read.
- Segment order within a loop is not checked, and a segment that is a member of a loop and of its
  ancestor is read in the innermost.
