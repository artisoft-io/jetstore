package contract

import (
	"fmt"
	"strings"
)

// ReferencePagePath is the Developer's Guide page RenderReferencePage writes,
// relative to the repository root.
const ReferencePagePath = "docs/src/content/docs/developer/reference/hub-contract.md"

// RenderReferencePage renders the contract's reference page from the
// registry. TestReferencePageMatchesTheRegistry fails when the committed page
// differs, so the page cannot go stale; UPDATE_GOLDEN=1 rewrites it.
func RenderReferencePage() string {
	var b strings.Builder
	b.WriteString(`---
title: Hub contract
description: Every field that may cross from a spoke to its hub, with its PHI review.
kind: reference
---

<!-- Generated from the registry of jets/hub/contract (registry.go). Do not edit:
     change the registry, then run UPDATE_GOLDEN=1 go test ./jets/hub/contract/ -->

The hub contract is the only thing that crosses from a spoke to its hub, from a hub to its own
parent, and from a hub to a spoke. It is a list of named fields, each reviewed: encoding refuses a
field the list does not name, decoding refuses an unknown field, an unknown kind and any contract
version other than ` + fmt.Sprintf("%d", ContractVersion) + `, and a test fails on a struct field the list does not name.

Every field is always written: a field with no value is ` + "`null`" + `, never absent. A refused object is
recorded by its refusal class, never by its content.

**Small-count suppression.** A field marked *suppressed* below that holds a count, or an integer
value, from 1 to 10 is sent as ` + "`\"" + SuppressedMarker + "\"`" + `; 0 is sent as 0. It is on unless the spoke's
deployment sets ` + "`" + NoACODataEnv + "=true`" + `. A hub forwards records as it received them and computes
no total from them.

**Narrowing.** A hub that is also a spoke forwards the telemetry kinds named in
` + "`" + ForwardKindsEnv + "`" + ` (all of them when it is unset), with its own ` + "`stack_id`" + ` appended to each
record's path. A hop can drop kinds and never add one. The control kinds (` + "`request`" + `, ` + "`ack`" + `,
` + "`runbook_result`" + `) go one hop only.

**The one field not reviewed here** is ` + "`rows`" + ` of a released runbook result's step: it is sent
only when the person releasing the result chose to send the rows, and what they hold is that
person's decision.

`)
	for _, scope := range Scopes() {
		fmt.Fprintf(&b, "## %s\n\n", scope)
		if intro, ok := scopeIntro[scope]; ok {
			b.WriteString(intro + "\n\n")
		}
		b.WriteString("| Field | Type | Required | Suppressed | Meaning | PHI review |\n")
		b.WriteString("|---|---|---|---|---|---|\n")
		for _, f := range FieldsOf(scope) {
			typ := "`" + string(f.Type) + "`"
			switch f.Type {
			case FieldEnum, FieldOpenEnum:
				typ += ": " + "`" + strings.Join(f.Vocabulary, "`, `") + "`"
			case FieldList:
				typ += " of `" + f.Of + "`"
			}
			review := f.Review
			if f.ReleaserDecision {
				review = "**The releaser's decision.** " + review
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s | %s |\n",
				f.Name, typ, yes(f.Required), yes(f.Suppressed), f.Meaning, review)
		}
		b.WriteString("\n")
	}
	b.WriteString("## Field types\n\n| Type | What it may hold |\n|---|---|\n")
	for _, ft := range FieldTypes() {
		fmt.Fprintf(&b, "| `%s` | %s |\n", ft, fieldTypeDocs[ft])
	}
	b.WriteString("\n")
	b.WriteString("## The hub's tables\n\n")
	b.WriteString("Each kind a spoke writes has a table in the `" + Schema + "` schema, whose columns are " +
		"`key`, `origin`, `path`, `sender`, `batch` (the object key the record was read from) and " +
		"`received_at`, then the kind's fields. The hub keeps one row per origin and identity, the latest received.\n\n")
	b.WriteString("| Table | Identity |\n|---|---|\n")
	for _, k := range TableKinds() {
		id := append([]string{"origin"}, k.Identity()...)
		fmt.Fprintf(&b, "| `%s` | `%s` |\n", TableName(k), strings.Join(id, "`, `"))
	}
	b.WriteString("\nBeside them, `" + SpokeTable + "` is the registry of spokes, `" + IngestRefusalTable +
		"` records each refused object by its key, sender, time and refusal class, and `" + RequestTable +
		"` is the hub's record of the requests it sent. All of them are listed in " +
		"[System tables](/docs/developer/reference/generated/system-tables/).\n\n")
	b.WriteString("## Refusal classes\n\n")
	for _, c := range RefusalClasses() {
		fmt.Fprintf(&b, "- `%s`\n", c)
	}
	return b.String()
}

// fieldTypeDocs says, for the reference page, what each field type may hold.
var fieldTypeDocs = map[FieldType]string{
	FieldName:       "1 to 128 printable characters, none of them `/`, `@` or `=`, which every file key and every email carries",
	FieldToken:      "1 to 128 characters with no space, from `A-Z a-z 0-9 . _ - : + * $`",
	FieldEnum:       "one value of the field's vocabulary; a reader refuses any other, so a value added to it is a new contract version, and the readers (the hubs, and the spokes for a request) are upgraded first",
	FieldOpenEnum:   "one value of the field's vocabulary when the record's origin sends it; a hub reads and forwards any `token`, so a hub on an older release accepts a value a newer release added to the vocabulary",
	FieldCommit:     "a git commit's hex sha, 7 to 64 digits",
	FieldStackID:    "a `stack_id`: a lowercase letter or digit, then up to 39 lowercase letters, digits and dashes",
	FieldStackIDs:   "a list of distinct `stack_id`s",
	FieldSender:     "a `stack_id`, or empty for a request",
	FieldID:         "an id made of a UTC time, `20060102T150405.000Z`, a dash and 12 hex digits",
	FieldRef:        "64 hex digits, the SHA-256 of an id",
	FieldTimestamp:  "an RFC 3339 time, encoded in UTC",
	FieldInteger:    "a JSON integer",
	FieldNumber:     "a JSON number",
	FieldCount:      "a non-negative JSON integer, or `\"" + SuppressedMarker + "\"`",
	FieldValue:      "a string holding a decimal number, a date (`2006-01-02`), or `\"" + SuppressedMarker + "\"`",
	FieldParameters: "an object of parameter names to JSON scalars or lists of scalars",
	FieldRows:       "a list of objects whose values are JSON scalars",
	FieldList:       "a list of objects of the scope named",
	FieldRecord:     "an object of the envelope's kind",
}

var scopeIntro = map[string]string{
	ScopeBatch:      "A batch is one object under `spokes/<account>/<stack_id>/telemetry/`: telemetry envelopes, all from one sender.",
	ScopeEnvelope:   "Every record travels in an envelope. A request, an ack and a runbook result are one envelope per object.",
	ScopeResultStep: "One execution of one step of a released runbook run, in `runbook_result`'s `steps`.",
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return ""
}
