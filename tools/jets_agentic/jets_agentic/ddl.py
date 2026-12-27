"""The audit-store DDL emitter — `jetsapi.agent_audit`, generated.

The audit-store sketch, derived from the domain entities rather than hand-written:
the run-correlation column takes its name and type from `AgentRun`'s key
field, the `tier` CHECK enumerates `AutonomyTier`, and the `event_type`
CHECK enumerates `AuditEventType` — change the model and the DDL follows on
the next `jets-agentic generate`, with `--check` catching a stale commit.

The output lands in the Go package that embeds it
(`jets/agentic/audit/agent_audit.sql`), because `go:embed` cannot cross
package directories and the installer is Go. Statements are separated by
`-- stmt` marker lines: the plpgsql bodies contain semicolons, so the
naive `;`-splitter that executes `jets_init_db.sql` cannot carry this file,
and the audit package's InstallSchema splits on the marker instead.

What the DDL enforces, per the audit-store design:

- **Append-only by construction:** one statement-level trigger raises on
  UPDATE, DELETE and TRUNCATE, plus REVOKE of all three from PUBLIC. Today
  the application connects as a superuser, which bypasses GRANT/REVOKE but
  not triggers — so the trigger does the work and the REVOKE starts meaning
  something the day the application moves off superuser.
- **The flag and the table agree, per class (added later):**
  `_assert_tables_agree` runs inside `emit()` and fails the generate when an
  entity carrying `jr_as_table` has no `CREATE TABLE` here, or when a table
  here belongs to an entity the domain model does not make a table. The file
  now writes **eight** of them, which is where naming them one at a time
  stopped being a method. **The next change was the first the guard caught rather
  than the one that wrote it**: setting `jr_as_table` on `Remediation` and
  `IncidentEvent` failed `generate --check` by name, before either table
  existed here.
- **The additive half of a migration, per table:** every
  `CREATE TABLE` is followed by one `ALTER TABLE … ADD COLUMN IF NOT EXISTS`
  per **nullable** column. `CREATE TABLE IF NOT EXISTS` does nothing to a table
  that already exists, so before this a column added to the model reached a
  fresh database and no migrated one — and `InstallSchema` ran clean either
  way. The boundary is deliberate and is stated on `_added_column_alters`:
  NOT NULL columns, drops, renames and type changes each need a migration with
  an author, and this covers none of them.
- **A vocabulary CHECK that follows its enum onto an existing table:** the
  same `CREATE TABLE IF NOT EXISTS` blindness, one level down. A member appended
  to `IncidentLocus` reaches a fresh database's `incident_locus_ck` and no
  migrated one, and the first insert at the new member fails there.
  `_replaced_vocabulary_check` compares the members the installed constraint
  admits with the enum's and replaces the constraint only when they differ. It
  is applied to every locus CHECK, which are the ones a widening has reached;
  the other vocabulary CHECKs carry the same latent defect and take one call
  each when their vocabulary next moves.
- **The hash chain:** a BEFORE INSERT trigger assigns `seq`
  (monotonic per run), links `prev_hash` to the previous row's `row_hash`,
  and computes `row_hash` as SHA-256 over the row's fields joined by the
  0x1F unit separator — recomputable by any client, which is what makes the
  chain checkable. Concurrent inserts for one run race on `seq`; the
  UNIQUE(run_id, seq) constraint turns the race into a retryable error,
  and events within a run are sequential by design.
"""

from __future__ import annotations

import re

from pydantic import BaseModel

from . import model as M


def _key_field(entity) -> tuple[str, object]:
    for fname, field in entity.model_fields.items():
        extra = field.json_schema_extra if isinstance(field.json_schema_extra, dict) else {}
        if extra.get("key"):
            return fname, field
    raise LookupError(f"{entity.__name__} declares no key field")


# Postgres types for the model's field types. Deliberately small: the agentic
# entities use six, and a general mapper would invite emitting tables for
# entities that have no business being tables.
#
# `float` was missing until 2026-08-24 and the fall-through below is
# `text`, so a float field would have become a text column silently. Nothing
# had caught it because no *tabled* entity carried a float: Hypothesis.confidence
# is the only other one and Hypothesis has no table. Anomaly's deviation
# magnitude is the first, which is what surfaced it. **The fall-through is the
# defect and it is left in place deliberately** — see the comment on _pg_type.
_PG_TYPES = {
    str: "text",
    int: "bigint",
    bool: "boolean",
    float: "double precision",
}


def _pg_type(annotation) -> tuple[str, bool]:
    """Return (postgres type, nullable) for a model field annotation.

    A `list[X]` becomes `X[]` rather than a join table. That is the right call
    for these entities and worth saying why: the lists are small, closed and
    read whole — a proposal's affected pipelines are read with the proposal or
    not at all — and JetRules already models them as `as_array` properties, so
    an array column is the shape the domain model already has.
    """
    import datetime
    import enum
    import types
    import typing

    nullable = False
    args = typing.get_args(annotation)
    if typing.get_origin(annotation) in (typing.Union, types.UnionType) and type(None) in args:
        nullable = True
        annotation = next(a for a in args if a is not type(None))
        args = typing.get_args(annotation)

    if typing.get_origin(annotation) is list:
        inner_annotation = args[0] if args else str
        if isinstance(inner_annotation, type) and issubclass(inner_annotation, BaseModel):
            # A list of value objects is **one** jsonb array, not an array of
            # jsonb. Hypothesis.supporting_evidence is the first of these and
            # arrived when Hypothesis was tabled: before this entity was a table the
            # branch below fell through to `text`, so the column would have been
            # `text[]` — a list of opaque strings where the model declares a list
            # of {statement, source, source_ref}. That is the silent `text`
            # widening firing on a composite rather than on a scalar, and it is
            # the failure mode `jr_as_table` on a second entity was always going
            # to expose.
            return "jsonb", nullable
        inner, _ = _pg_type(inner_annotation)
        return f"{inner}[]", nullable

    if isinstance(annotation, type) and issubclass(annotation, enum.StrEnum):
        return "text", nullable
    if isinstance(annotation, type) and issubclass(annotation, BaseModel):
        # A value object inlines as jsonb. An entity that is itself a table
        # never reaches here — _table_columns omits the column, because the
        # relationship is the child's foreign reference rather than the
        # parent's array.
        return "jsonb", nullable
    if annotation is datetime.datetime:
        return "timestamp with time zone", nullable
    if annotation is datetime.date:
        return "date", nullable
    # The `text` fall-through is a silent widening: an unmapped type becomes a
    # text column and the DDL still compiles. Raising instead would be the
    # stricter choice and is *not* taken here, because this emitter runs over
    # every field of every tabled entity and a hard failure on an unmapped type
    # would make adding a field to the model a two-file change. Recorded as an
    # issue with the trade stated; the guard that actually matters is that a
    # column's type is read in review.
    return _PG_TYPES.get(annotation, "text"), nullable


def _entity_target(annotation) -> type[BaseModel] | None:
    """The entity or value class a property points at, unwrapping Optional and
    list; None for a scalar or a vocabulary."""
    import types
    import typing

    args = typing.get_args(annotation)
    if typing.get_origin(annotation) in (typing.Union, types.UnionType) and type(None) in args:
        annotation = next(a for a in args if a is not type(None))
        args = typing.get_args(annotation)
    if typing.get_origin(annotation) is list:
        annotation = args[0] if args else None
    if isinstance(annotation, type) and issubclass(annotation, BaseModel):
        return annotation
    return None


def _table_columns(entity) -> str:
    """An entity's fields as column definitions, in declaration order.

    These tables are emitted from the same model as everything else, so a field
    added there arrives here on the next `generate` rather than by hand. A field
    the model marks required becomes NOT NULL, which is the point: the model is
    where requiredness is decided and this is a projection of it.

    **One kind of property gets no column: an object property whose target is
    itself a table.** `Incident.hypotheses` is the first — a JetRules object
    property, and correctly so, since a rule traverses the incident to its
    hypotheses in working memory. In Postgres the same relationship is the
    child's `hypothesis_incident_ref`, and emitting both would be two writable
    statements of one fact. A target that is *not* a table (`Evidence`, a
    JetsaValue) has nowhere else to live and inlines as jsonb.
    """
    key, _ = _key_field(entity)
    lines = []
    for fname, field in entity.model_fields.items():
        target = _entity_target(field.annotation)
        if target is not None and getattr(target, "jr_as_table", False):
            continue
        pg, nullable = _pg_type(field.annotation)
        parts = [f"  {fname:<32} {pg}"]
        if fname == key:
            parts.append("PRIMARY KEY")
        elif not nullable:
            parts.append("NOT NULL")
        lines.append(" ".join(parts))
    return ",\n".join(lines)


def _table_name(entity) -> str:
    """The jetsapi table name for an entity: its class name in snake case."""
    return re.sub(r"(?<!^)(?=[A-Z])", "_", entity.__name__).lower()


def _added_column_alters(entity) -> str:
    """`ADD COLUMN IF NOT EXISTS` for every non-key column of one table.

    **`CREATE TABLE IF NOT EXISTS` does nothing to a table that already exists,
    which is fine while a generator only ever creates and stops being fine at the
    second version.** Earlier changes created these tables; adding `incident_run_ref`
    was the first to *change* one, and without this the new `incident_run_ref` would reach a
    fresh database and no migrated one — silently, since `InstallSchema` runs
    clean either way and the missing column surfaces as a 42703 in whatever
    queries it next.

    **The rule was nullable columns only at first, and it is now every added
    column, with the NOT NULL case emitted as two statements.** It was first
    written with the boundary as *a NOT NULL column cannot be added to a populated table without a
    default, so it needs a hand-written migration* — true, and it made the first
    NOT NULL widening silent rather than hard. Two required columns added later
    to `Hypothesis` would have reached a fresh database and no
    migrated one, which is the missing-column failure with the loudness removed.

    So the constraint travels on the same statement: a NOT NULL column emits
    `ADD COLUMN IF NOT EXISTS <col> <type> NOT NULL`. **One statement rather than
    an ADD followed by a SET NOT NULL, and the difference is not cosmetic.**
    `IF NOT EXISTS` makes the whole subcommand a no-op where the column already
    exists, so a fresh install and every table this widening does not touch pay
    nothing — where the two-statement form would emit some sixty redundant
    `SET NOT NULL`s across eight tables, each taking an ACCESS EXCLUSIVE lock for
    a catalogue check.

    **What it does in each of the three states.** On a fresh install the CREATE
    already made the column and the statement is skipped. On a migrated **empty**
    table the column is added with its constraint, which is every deployment of
    `jetsapi.hypothesis` that exists — the table has never held a row. On
    a migrated **populated** table it fails with a not-null violation naming the
    column.

    **That last case is a trade rather than a fix, and the direction is
    deliberate.** It converts a silently missing column — which surfaces later as
    a 42703 in whatever query touches it, in production, far from the cause — into
    a migration that stops and says which column it could not add. What the
    existing rows should say is still a hand-written migration with an author;
    what changed is that nobody discovers the gap by accident.

    **One case is still silent and is named rather than left to be found**: a
    column that already exists as nullable and that the model now marks required
    is skipped by `IF NOT EXISTS`, so the table keeps the weaker constraint. That
    is a nullability *change* rather than an addition, and it is in the same class
    as a drop, a rename or a type change — each destroys or reinterprets data and
    is a migration with an author.

    **So what this buys is the additive half**, now including the
    required-additive half where the table can take it, and it says so instead of
    reading as a migration story.

    Emitted after the table's CREATE, one or two statements per column, each
    idempotent.
    """
    key, _ = _key_field(entity)
    table = _table_name(entity)
    lines = []
    for fname, field in entity.model_fields.items():
        if fname == key:
            continue
        target = _entity_target(field.annotation)
        if target is not None and getattr(target, "jr_as_table", False):
            continue
        pg, nullable = _pg_type(field.annotation)
        constraint = "" if nullable else " NOT NULL"
        lines.append(
            f"-- stmt\nALTER TABLE jetsapi.{table} "
            f"ADD COLUMN IF NOT EXISTS {fname} {pg}{constraint};\n"
        )
    return "".join(lines)


def _replaced_vocabulary_check(table: str, name: str, column: str, members: str) -> str:
    """Replace a single-column vocabulary CHECK on a table that already exists, when
    the members it admits are not the enum's.

    **`CREATE TABLE IF NOT EXISTS` leaves an existing table's constraints as they
    were**, so a member appended to a vocabulary reaches a fresh database and no
    migrated one, and the first row written at the new member is refused there with
    a 23514 naming the constraint. That is the missing-column failure
    `_added_column_alters` closes, arriving at a CHECK rather than at a column.

    **Compared before it is replaced, and the comparison is over members rather
    than over text.** `pg_get_constraintdef` renders the CHECK in Postgres's own
    form (`= ANY (ARRAY['a'::text, ...])`), so the emitted text and the installed
    text never match; the quoted members of each do. Where they agree the block
    does nothing, so an install on an up-to-date database neither takes the table
    lock nor re-scans its rows. Where they differ, the drop and the add are one
    `ALTER TABLE`, inside the install's transaction, and the add re-validates the
    existing rows, so a *narrowing* that existing rows violate fails the install
    by name rather than leaving the wider constraint in place.

    `members` is the same interpolated list the CREATE TABLE uses, so there is no
    second list to drift.
    """
    return (
        "-- stmt\n"
        f"-- {name} follows {column}'s vocabulary onto a table created before the\n"
        "-- vocabulary last changed. See _replaced_vocabulary_check in the emitter.\n"
        "DO $$\n"
        "DECLARE\n"
        "  admitted text[];\n"
        "BEGIN\n"
        "  SELECT array(SELECT m[1]\n"
        "                 FROM regexp_matches(pg_get_constraintdef(c.oid), '''([a-z0-9_]+)''', 'g') AS m)\n"
        "    INTO admitted\n"
        "    FROM pg_constraint c\n"
        f"   WHERE c.conrelid = 'jetsapi.{table}'::regclass AND c.conname = '{name}';\n"
        "  IF admitted IS NULL\n"
        f"     OR NOT (admitted @> ARRAY[{members}]::text[]\n"
        f"             AND admitted <@ ARRAY[{members}]::text[]) THEN\n"
        f"    ALTER TABLE jetsapi.{table}\n"
        f"      DROP CONSTRAINT IF EXISTS {name},\n"
        f"      ADD CONSTRAINT {name} CHECK ({column} IN ({members}));\n"
        "  END IF;\n"
        "END $$;\n"
    )


def _assert_tables_agree(sql: str) -> None:
    """**The flag-and-table guard, and the reason it is here rather than in a check script.**

    The defect is that this emitter names its tabled entities one at a time while the
    rest of the toolchain — the .jr, the sidecar, the schema projection, the
    compile check — iterates `ENTITIES` on `jr_as_table`. So the flag and the
    Postgres table are set in two files with nothing connecting them, and
    setting one is a complete-looking change: every check in the chain reports
    clean, because they all read the .jr side. The confusion was recorded early
    on, after `agent_run` and `change_proposal` were left modelled and
    unwritable; it was avoided for `Anomaly` by hand; tabling two more at
    once is when *by hand* stops being a method.

    The assertion runs inside `emit()`, so it fires on `jets-agentic generate`
    **and** on `generate --check` — a stale or missing table is a nonzero exit
    rather than something a reader has to notice. It is deliberately checked in
    **both directions and per class**: a flagged entity with no CREATE TABLE is
    the failure recorded early on, and an unflagged entity *with* one is a table
    nothing in the domain model asks for, which is the same defect arriving from
    the other side and would otherwise be invisible.

    What it does not check is the columns — that is `_table_columns`, which is
    reflection-driven and cannot drift. The JetRules half is checked separately,
    by `compile_check`, against `domain_tables` in the compiled workspace.
    """
    problems: list[str] = []
    for entity in M.ENTITIES:
        stmt = f"CREATE TABLE IF NOT EXISTS jetsapi.{_table_name(entity)} ("
        present = stmt in sql
        if entity.jr_as_table and not present:
            problems.append(
                f"{entity.__name__} carries jr_as_table = True and this emitter writes no "
                f"`{stmt}`. Setting the flag alone leaves the entity modelled and unwritable, "
                f"so add the table to emit()."
            )
        if not entity.jr_as_table and present:
            problems.append(
                f"{entity.__name__} does not carry jr_as_table and this emitter writes "
                f"`{stmt}`. A Postgres table for an entity the domain model does not make a "
                f"table is the same disagreement from the other side."
            )
    if problems:
        raise AssertionError(
            "jr_as_table and the emitted DDL disagree:\n  " + "\n  ".join(problems)
        )


def emit() -> str:
    run_key, _ = _key_field(M.AgentRun)
    run_columns = _table_columns(M.AgentRun)
    proposal_columns = _table_columns(M.ChangeProposal)
    approval_columns = _table_columns(M.ApprovalEvent)
    anomaly_columns = _table_columns(M.Anomaly)
    incident_columns = _table_columns(M.Incident)
    hypothesis_columns = _table_columns(M.Hypothesis)
    remediation_columns = _table_columns(M.Remediation)
    incident_event_columns = _table_columns(M.IncidentEvent)
    # The additive half of a migration, per table. See
    # _added_column_alters for what it covers and what it deliberately does
    # not.
    run_alters = _added_column_alters(M.AgentRun)
    proposal_alters = _added_column_alters(M.ChangeProposal)
    approval_alters = _added_column_alters(M.ApprovalEvent)
    anomaly_alters = _added_column_alters(M.Anomaly)
    incident_alters = _added_column_alters(M.Incident)
    hypothesis_alters = _added_column_alters(M.Hypothesis)
    remediation_alters = _added_column_alters(M.Remediation)
    incident_event_alters = _added_column_alters(M.IncidentEvent)
    approval_states = ", ".join(f"'{m.value}'" for m in M.ApprovalState)
    event_types = ", ".join(f"'{m.value}'" for m in M.AuditEventType)
    tiers = ", ".join(f"'{m.value}'" for m in M.AutonomyTier)
    signal_types = ", ".join(f"'{m.value}'" for m in M.SignalType)
    anomaly_subjects = ", ".join(f"'{m.value}'" for m in M.AnomalySubject)
    confounders = ", ".join(f"'{m.value}'" for m in M.AnomalyConfounder)
    # Named from the vocabulary rather than spelled out, so the cross-column
    # rule below moves with a rename instead of silently ceasing to fire.
    step_ambiguous = M.AnomalyConfounder.step_label_ambiguous.value
    classifications = ", ".join(f"'{m.value}'" for m in M.IncidentClassification)
    loci = ", ".join(f"'{m.value}'" for m in M.IncidentLocus)
    # The locus vocabulary has been widened once (the two delivery loci), and
    # these two statements are what carries a widening onto a table that existed
    # before it.
    incident_locus_check = _replaced_vocabulary_check(
        "incident", "incident_locus_ck", "incident_locus", loci)
    hypothesis_locus_check = _replaced_vocabulary_check(
        "hypothesis", "hypothesis_locus_ck", "hypothesis_locus", loci)
    run_finding_locus_check = _replaced_vocabulary_check(
        "run_finding", "run_finding_locus_ck", "locus", loci)
    incident_join_locus_check = _replaced_vocabulary_check(
        "incident_join", "incident_join_locus_ck", "locus", loci)
    run_finding_verdicts = ", ".join(f"'{m.value}'" for m in M.RunFindingVerdict)
    per_record_locus = M.IncidentLocus.per_record_failures_reported.value
    quiet = M.RunFindingVerdict.quiet.value
    severities = ", ".join(f"'{m.value}'" for m in M.Severity)
    incident_statuses = ", ".join(f"'{m.value}'" for m in M.IncidentStatus)
    actor_kinds = ", ".join(f"'{m.value}'" for m in M.ActorKind)
    # The proposal's validator rule, expressed as the complement of one member rather
    # than as a hand-written pair: the vocabulary carries all three values
    # because the rule is *about* the third, and the DDL admits the other two.
    # Read off the enum for the same reason `step_ambiguous` below is — a rename
    # then moves the rule rather than silently widening it.
    persistable_reversibilities = ", ".join(
        f"'{m.value}'" for m in M.Reversibility if m is not M.Reversibility.irreversible
    )
    irreversible = M.Reversibility.irreversible.value
    reclassified = M.IncidentStatus.reclassified.value
    human_kind = M.ActorKind.human.value

    sql = f"""-- =====================================================================================
-- jetsapi.agent_audit -- GENERATED by `jets-agentic generate`. DO NOT EDIT.
-- Source: tools/jets_agentic/jets_agentic/model.py, model version {M.MODEL_VERSION}.
-- The agentic audit store's system of record: intent, decision and
-- outcome rows appended per agent run, append-only by trigger, hash-chained per run.
-- Statements are separated by `-- stmt` markers; jets/agentic/audit.InstallSchema
-- executes them. The existing zap audit logger stays as the CloudWatch mirror.
-- =====================================================================================
-- stmt
CREATE SCHEMA IF NOT EXISTS jetsapi;
-- stmt
CREATE TABLE IF NOT EXISTS jetsapi.agent_audit (
  key         bigserial PRIMARY KEY,
  -- correlates to {M.PREFIX}:AgentRun.{M.PREFIX}:{run_key} (the entity's key field)
  {run_key}      text NOT NULL,
  seq         integer NOT NULL,
  event_type  text NOT NULL
              CONSTRAINT agent_audit_event_type_ck
              CHECK (event_type IN ({event_types})),
  -- agent identity or user_email, as {M.PREFIX}:ApprovalEvent.{M.PREFIX}:actor
  actor       text NOT NULL,
  -- AutonomyTier at the time of the event; null when the event carries none
  tier        text
              CONSTRAINT agent_audit_tier_ck
              CHECK (tier IS NULL OR tier IN ({tiers})),
  tool_name   text,
  payload     jsonb NOT NULL,
  prev_hash   bytea,
  row_hash    bytea,
  created_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE ({run_key}, seq)
);
-- stmt
CREATE OR REPLACE FUNCTION jetsapi.agent_audit_chain() RETURNS trigger AS $$
BEGIN
  SELECT coalesce(max(seq), 0) + 1 INTO NEW.seq
    FROM jetsapi.agent_audit WHERE {run_key} = NEW.{run_key};
  SELECT row_hash INTO NEW.prev_hash
    FROM jetsapi.agent_audit WHERE {run_key} = NEW.{run_key} AND seq = NEW.seq - 1;
  NEW.created_at := coalesce(NEW.created_at, now());
  NEW.row_hash := sha256(convert_to(
    NEW.{run_key} || E'\\x1f' ||
    NEW.seq::text || E'\\x1f' ||
    NEW.event_type || E'\\x1f' ||
    NEW.actor || E'\\x1f' ||
    coalesce(NEW.tier, '') || E'\\x1f' ||
    coalesce(NEW.tool_name, '') || E'\\x1f' ||
    NEW.payload::text || E'\\x1f' ||
    to_char(NEW.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') || E'\\x1f' ||
    coalesce(encode(NEW.prev_hash, 'hex'), ''),
    'UTF8'));
  RETURN NEW;
END $$ LANGUAGE plpgsql;
-- stmt
DROP TRIGGER IF EXISTS agent_audit_chain ON jetsapi.agent_audit;
-- stmt
CREATE TRIGGER agent_audit_chain
  BEFORE INSERT ON jetsapi.agent_audit
  FOR EACH ROW EXECUTE FUNCTION jetsapi.agent_audit_chain();
-- stmt
CREATE OR REPLACE FUNCTION jetsapi.agent_audit_immutable() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'jetsapi.agent_audit is append-only: % is not permitted; outcomes are appended as new rows, never as updates', TG_OP;
END $$ LANGUAGE plpgsql;
-- stmt
DROP TRIGGER IF EXISTS agent_audit_immutable ON jetsapi.agent_audit;
-- stmt
CREATE TRIGGER agent_audit_immutable
  BEFORE UPDATE OR DELETE OR TRUNCATE ON jetsapi.agent_audit
  FOR EACH STATEMENT EXECUTE FUNCTION jetsapi.agent_audit_immutable();
-- stmt
REVOKE UPDATE, DELETE, TRUNCATE ON jetsapi.agent_audit FROM PUBLIC;
-- stmt
-- The run the audit store correlates to. It is here rather than in a file of
-- its own because the two are one subsystem installed by one call: agent_audit
-- has no meaning without the run its {run_key} names, and a separate migration
-- could leave one present and the other absent.
--
-- Unlike agent_audit this table is NOT append-only. A run is written once
-- before anything acts (the write-before-act intent) and
-- updated once when it ends, with its outcome and what it spent. That is the
-- division the audit store depends on: the run row is mutable state and the
-- audit rows are the immutable record of how it got there, so a lost update
-- here costs a summary while the trail behind it stays intact.
CREATE TABLE IF NOT EXISTS jetsapi.agent_run (
{run_columns},
  CONSTRAINT agent_run_tier_ck CHECK (tier IN ({tiers}))
);
{run_alters}-- stmt
-- What a run proposes. An authoring run writes one on success and writes nothing
-- to git: staged branch writes arrive with the approval screens, because a
-- copilot that can commit before anyone can review the commit has the
-- supervision layer in the wrong order.
--
-- Note what `draft` means here. The proposal's ChangeProposal schema requires
-- generated_tests, affected_pipelines and the impact analysis, and an authoring
-- run has none of them - it produced one transformation, not a change set with tests
-- and a blast radius. Those columns are NOT NULL because the model marks the
-- fields required, and a draft carries empty arrays rather than nulls: honest
-- about having nothing, and distinguishable from a proposal that was never
-- asked. The approval lifecycle fills them before the proposal may leave
-- draft, which is what the state is for.
CREATE TABLE IF NOT EXISTS jetsapi.change_proposal (
{proposal_columns},
  CONSTRAINT change_proposal_approval_state_ck CHECK (approval_state IN ({approval_states}))
);
{proposal_alters}-- stmt
-- Who decided what, and from which state to which. The supervision seam of the
-- audit store.
--
-- **This table is the typed half of a record whose other half is an audit
-- event, and the two are written in one transaction.** jetsapi.agent_audit
-- carries an `approval` event type and always has, which is what makes
-- the decision tamper-evident: hash-chained, append-only, ordered within its
-- run. What it cannot carry is structure. Its columns are actor and tier; the
-- subject, the two states and the rationale would live in `payload` jsonb,
-- where `from_state` is unconstrained while change_proposal.approval_state
-- three tables up is CHECKed against the same vocabulary. Recording a
-- transition less strictly than the state it produces is the asymmetry this
-- table removes.
--
-- Like agent_run and unlike agent_audit it is not append-only by trigger, and
-- unlike agent_run it is never updated either: a decision is a new row
-- referencing the same subject, which is the entity's own docstring and the
-- reason outcomes are appended rather than mutated.
--
-- run_ref is the originating run, not the approver's session. A proposal is
-- approved after the run that produced it has ended, so this table and the
-- chain both grow past agent_run.ended_at. That is intended: the approval is
-- part of the run's story, and there is no seal to violate - nothing closes a
-- chain.
CREATE TABLE IF NOT EXISTS jetsapi.approval_event (
{approval_columns},
  CONSTRAINT approval_event_from_state_ck CHECK (from_state IN ({approval_states})),
  CONSTRAINT approval_event_to_state_ck CHECK (to_state IN ({approval_states})),
  CONSTRAINT approval_event_tier_ck CHECK (tier_at_event IN ({tiers}))
);
{approval_alters}-- stmt
-- Answering "who approved proposal X" and "what happened to it" without a
-- jsonb scan is the whole reason the typed half exists.
CREATE INDEX IF NOT EXISTS approval_event_subject_idx
  ON jetsapi.approval_event (subject_ref, decided_at);
-- stmt
CREATE INDEX IF NOT EXISTS approval_event_run_idx
  ON jetsapi.approval_event (run_ref);
-- stmt
-- What a deterministic detector observed.
--
-- **This table is here because `$as_table` is not persistence.** The Anomaly entity
-- carries jr_as_table = True, which makes it a table in the JetRules domain model and
-- says nothing about Postgres. Exactly that confusion once left agent_run and
-- change_proposal modelled and unwritable, and was resolved by emitting both from this
-- generator. Anomaly is the third application of that resolution, and the first where
-- the two halves were done in one change.
--
-- Unlike agent_audit this table is not append-only by trigger, and unlike agent_run it
-- is not updated: a detector's observation is a fact about one run at one instant.
-- Re-running a detector over the same worker produces a second row, and that is
-- intended - the anomaly_detector_ref column is what tells two generations of a
-- detector apart.
--
-- The detector rows fix what each column can hold; three of the schema's own required
-- properties are nullable here because four of the six derivable rows are within-run
-- predicates with no range and no magnitude. The CHECK constraints carry the three
-- vocabularies, two of which extend the proposal's Anomaly schema with the rows and
-- grains JetStore's execution record actually has.
--
-- anomaly_confounders is a text[] with a containment CHECK rather than a child table.
-- The list is small, closed and read whole, which is the same argument the array
-- columns above rest on; `<@` is what constrains an array against a vocabulary, since
-- a column CHECK cannot reach inside one element at a time.
CREATE TABLE IF NOT EXISTS jetsapi.anomaly (
{anomaly_columns},
  CONSTRAINT anomaly_signal_type_ck CHECK (anomaly_signal_type IN ({signal_types})),
  CONSTRAINT anomaly_subject_type_ck CHECK (anomaly_subject_type IN ({anomaly_subjects})),
  CONSTRAINT anomaly_confounders_ck
             CHECK (anomaly_confounders <@ ARRAY[{confounders}]::text[])
);
{anomaly_alters}-- stmt
-- "Which anomalies did this run produce", which is how a triage step reaches them, and
-- "what has this detector been saying lately", which is how a false-positive rate is
-- read off. Neither is answerable from the primary key.
CREATE INDEX IF NOT EXISTS anomaly_session_idx
  ON jetsapi.anomaly (anomaly_session_id, detected_at);
-- stmt
CREATE INDEX IF NOT EXISTS anomaly_detector_idx
  ON jetsapi.anomaly (anomaly_detector_ref, detected_at);
-- stmt
-- What triage concluded.
--
-- **Two taxonomies, on purpose.** incident_locus is where in the record the evidence
-- sits -- nine positions in a run's execution record and two in a feed's deliveries,
-- each a predicate over jetsapi with no free-text parsing -- and classification is what produced the failure, the proposal's own ten.
-- The triage design's reading is that the record supports the first and does not
-- support the second below the level of a hypothesis: three of the ten classes have no
-- substrate in JetStore at all and four are evidenced only coarsely. Carrying both is
-- that design's recommendation, because pruning an imported model unilaterally is not
-- this model's call. Read incident_locus as evidence and classification as a claim; a
-- report that aggregates accuracy over both silently rescopes what it measures.
--
-- **The grain is the session and that is a finding, not a default.** Seven tables can
-- carry evidence for an incident and session_id is the only key all seven share,
-- so an incident identified below the session is one whose evidence set cannot
-- be assembled by a join. incident_step_ref and incident_shard_ref are nullable
-- because localisation is a property of an incident and not its identity: four of the
-- nine run loci supply no step at all, and neither delivery locus does. An incident that sets incident_step_ref should
-- carry step_label_ambiguous, cpipes_step_id being a stage location rather than a step
-- identity -- which is why incident_confounders reuses the detector's vocabulary
-- rather than opening a second one that would not compare.
--
-- **incident_step_confounder_ck is the one cross-column rule in this file, and it is an
-- invariant rather than a convention.** An incident that names a step must carry
-- step_label_ambiguous, and the reason does not depend on which step it is:
-- cpipes_step_id is a stage location, so *any* incident naming one inherits the
-- ambiguity. That makes it checkable, and a requirement that is checkable and left to
-- prose is a requirement that goes quiet the first time nobody re-reads the design. The
-- alternative -- leave it to the triage classifier -- was rejected for that reason and
-- not for a technical one.
--
-- **incident_run_ref is a governance column and not a localisation one.**
-- Every other reference here says where in the execution record the incident sits; this
-- one says which AgentRun raised it, and it exists because jetsapi.agent_audit is keyed
-- on an AgentRun by construction. Before it, a transition on an incident reached
-- the hash chain only when its own caller named a run -- which put a person's correction
-- of a classification on the unchained side and an agent's own reclassification on the
-- chained one, inverting the property a governance record is for.
-- RecordIncidentTransition reads this column inside the write and uses it when the
-- caller supplies none. It is nullable because a deterministic triage step is not an
-- AgentRun, so the residue is *incidents nothing agentic raised*, uniform across actors
-- rather than aimed at humans. No foreign key, on approval_event.run_ref's
-- precedent.
--
-- Note what is NOT a column: hypotheses. The domain model declares it as an object
-- property and JetRules traverses it in working memory; in Postgres the same
-- relationship is jetsapi.hypothesis.hypothesis_incident_ref, and two writable
-- statements of one fact is how they drift. The emitter drops the column by rule
-- rather than by hand -- see _table_columns.
--
-- Like anomaly and unlike agent_audit this table is not append-only by trigger, and
-- unlike anomaly it IS updated: status walks the proposal's incident state machine, so an
-- incident row is mutable state and the audit chain is the record of how it moved.
CREATE TABLE IF NOT EXISTS jetsapi.incident (
{incident_columns},
  CONSTRAINT incident_locus_ck CHECK (incident_locus IN ({loci})),
  CONSTRAINT incident_classification_ck
             CHECK (classification IS NULL OR classification IN ({classifications})),
  CONSTRAINT incident_severity_ck CHECK (severity IN ({severities})),
  CONSTRAINT incident_status_ck CHECK (status IN ({incident_statuses})),
  CONSTRAINT incident_confounders_ck
             CHECK (incident_confounders <@ ARRAY[{confounders}]::text[]),
  CONSTRAINT incident_step_confounder_ck
             CHECK (incident_step_ref IS NULL
                    OR '{step_ambiguous}' = ANY (incident_confounders))
);
{incident_alters}{incident_locus_check}-- stmt
-- "What happened in this run", which is how an operator reaches an incident from a
-- session id, and "what is open", which is how a supervision screen lists them.
CREATE INDEX IF NOT EXISTS incident_session_idx
  ON jetsapi.incident (incident_session_id, incident_detected_at);
-- stmt
CREATE INDEX IF NOT EXISTS incident_status_idx
  ON jetsapi.incident (status, incident_detected_at);
-- stmt
-- "Which incidents stand for this run condition", which is how a run finding is placed:
-- a run condition's incidents are found by their key (client, process name, locus and
-- error code) and their position (the anchor run's start time), never by their session,
-- so that an incident whose first run was deleted is still its condition's. Partial,
-- because only an incident at a run locus written with run conditions carries a key.
CREATE INDEX IF NOT EXISTS incident_run_condition_idx
  ON jetsapi.incident (incident_client, incident_process_name, incident_locus, incident_anchor_start_time)
  WHERE incident_client IS NOT NULL;
-- stmt
-- "Which incidents stand for this feed condition", the same lookup for a delivery locus: a
-- feed condition's incidents are found by their key (the feed and the locus) and their
-- position (the anchor delivery's arrival, its session id read as a time), so that an
-- incident whose first delivery was deleted with its session is still its condition's.
-- Partial, because only a feed incident written with keys carries one; one written before
-- is found by its session, as every feed incident was.
CREATE INDEX IF NOT EXISTS incident_feed_condition_idx
  ON jetsapi.incident (incident_feed, incident_locus, incident_anchor_start_time)
  WHERE incident_feed IS NOT NULL;
-- stmt
-- What triage found at each run locus of each run it classified, and for each error code
-- at per_record_failures_reported: the verdict a run condition is read from.
--
-- **A run's findings are otherwise computed and never stored**: the shadow writer writes
-- an incident for a present finding and nothing for an absent, quiet or not-evaluable
-- one, and a run that joins a condition has no incident of its own. A run condition ends
-- at a run whose finding is absent, and only a stored verdict can say which runs those
-- were. So the writer stores every run locus's verdict for every run it classifies. It
-- stores a verdict, not a join: which incident a run belongs to is derived on every read,
-- and jetsapi.incident_join only records when it was joined.
--
-- The key is (session_id, locus, error_code). error_code is '' at the eight run loci that
-- have no code. At per_record_failures_reported the row with error_code '' is the locus
-- as a whole (present, absent or not_evaluable), and there is one more row per code the
-- run's process_errors rows were given, present or quiet. **A code with no row of its own
-- on a run whose '' row is present or absent is absent for that run**; a run whose '' row
-- is not_evaluable is not evaluable for every code; a run with no row is one triage never
-- classified, which a condition skips.
--
-- **Added and upgraded, never retracted.** A row is inserted on a run's first
-- classification and replaced only by a later verdict that says more (not_evaluable, then
-- absent, then quiet, then present), so a classification that can see less, a purged
-- worker record or a dropped table, cannot turn a condition's member into a gap. The rows
-- are deleted with their session, by jets/sessionpurge, as the run's process_errors are:
-- a deleted run is no position of any condition, so nothing reads its verdict.
--
-- stored_rows is the code's stored rows in the run, a lower bound because an operator
-- instance stops storing rows at its max_error_count; null on the '' rows. total_errors is
-- the code's errors in the run, those with no stored row included, null when the run's
-- workers did not all count them; no verdict is read from it.
CREATE TABLE IF NOT EXISTS jetsapi.run_finding (
  session_id                       text NOT NULL,
  locus                            text NOT NULL,
  error_code                       text NOT NULL DEFAULT '',
  verdict                          text NOT NULL,
  stored_rows                      bigint,
  total_errors                     bigint,
  classifier_ref                   text NOT NULL,
  classified_at                    timestamp with time zone NOT NULL,
  PRIMARY KEY (session_id, locus, error_code),
  CONSTRAINT run_finding_locus_ck CHECK (locus IN ({loci})),
  CONSTRAINT run_finding_verdict_ck CHECK (verdict IN ({run_finding_verdicts})),
  CONSTRAINT run_finding_code_ck
             CHECK (error_code = '' OR locus = '{per_record_locus}'),
  CONSTRAINT run_finding_quiet_ck
             CHECK (verdict <> '{quiet}' OR error_code <> '')
);
{run_finding_locus_check}-- stmt
ALTER TABLE jetsapi.run_finding ADD COLUMN IF NOT EXISTS total_errors bigint;
-- stmt
-- One summary of one delivery of a profiled feed, which the five claim-set checks judge
-- from, so they still judge once the claim rows are gone. Written by feed_detect before it
-- judges (jets/agentic/observe/feed_claimset_summary.go, which says what each column holds
-- and how), and later by a pipeline operator that computes the same row from its records.
-- **No column holds a member, a claim key, an amount, or a date of a delivery with fewer
-- distinct members than the run's minimum**: the dates of such a delivery are the first of
-- their month, and a delivery with fewer distinct keys than that minimum keeps no
-- fingerprint and no sketch, because the fingerprint of one claim is that claim's hash.
--
-- The key set is hashed by the one rule in jets/keyset: key_fingerprint is the sum of the
-- distinct keys' hashes modulo 2^64, stored as the bigint of the same 64 bits, and
-- key_sketch a HyperLogLog of 2^14 registers packed 6 bits each, 12,288 bytes.
--
-- delivery_session_id is the delivery's registration session, which its anomalies are
-- keyed on; session_id is the session whose rows were read, a pipeline run's as a rule, and
-- the row is deleted with it by both deletion paths, not with the session's table data.
-- key_columns, service_date_column and member_column are the declaration the row was
-- computed under, so a profile that changes them makes the row stale rather than wrong.
-- lag_exceeds and out_of_span_count are decided on the exact days against the declaration
-- named beside them, at summary time. claim_set_judged_at is when a feed_detect run that
-- writes first judged the delivery from this row, null until one has: a window run also
-- judges the deliveries before its window that no run has judged, as a delivery whose
-- claims were mapped after the run whose window held it. computed_by is the path that
-- computed the row: database, feed_detect's statement over the claim-set table, or
-- pipeline, the claim_set_summary operator over a pipeline's records. The two checks that
-- compare a delivery with its predecessor do not compare rows computed by different paths.
CREATE TABLE IF NOT EXISTS jetsapi.claim_set_summary (
  table_name                       text NOT NULL,
  delivery_session_id              text NOT NULL,
  session_id                       text NOT NULL,
  client                           text NOT NULL,
  summary_version                  integer NOT NULL,
  summarised_at                    timestamp with time zone NOT NULL,
  key_columns                      text[] NOT NULL,
  service_date_column              text NOT NULL,
  member_column                    text NOT NULL,
  row_count                        bigint NOT NULL,
  distinct_key_count               bigint NOT NULL,
  member_count                     bigint NOT NULL,
  dated_row_count                  bigint NOT NULL,
  newest_service_date              date,
  oldest_service_date              date,
  dates_in_months                  boolean NOT NULL,
  span_days                        bigint,
  lag_exceeds                      boolean,
  lag_declared_days                integer,
  out_of_span_count                bigint,
  span_declared_days               integer,
  service_date_histogram           jsonb,
  present_counts                   jsonb NOT NULL,
  key_fingerprint                  bigint,
  key_sketch                       bytea,
  claim_set_judged_at              timestamp with time zone,
  computed_by                      text NOT NULL DEFAULT 'database',
  PRIMARY KEY (table_name, delivery_session_id),
  CONSTRAINT claim_set_summary_sketch_ck
             CHECK (key_sketch IS NULL OR octet_length(key_sketch) = 12288),
  CONSTRAINT claim_set_summary_computed_by_ck
             CHECK (computed_by IN ('database', 'pipeline'))
);
-- stmt
-- claim_set_judged_at on a table created before it: added once, and every row there then
-- marked judged at its summarised_at. Those rows were written by runs that judged only their
-- window, so which of them were judged is not recorded; marking them all keeps the first
-- runs after the upgrade from judging history as late, including any file whose first
-- registration a purge deleted before the deletion recorded it (jetsapi.purged_delivery).
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_attribute
                  WHERE attrelid = 'jetsapi.claim_set_summary'::regclass
                    AND attname = 'claim_set_judged_at' AND NOT attisdropped) THEN
    ALTER TABLE jetsapi.claim_set_summary ADD COLUMN claim_set_judged_at timestamp with time zone;
    UPDATE jetsapi.claim_set_summary SET claim_set_judged_at = summarised_at;
  END IF;
END
$$;
-- stmt
-- computed_by on a table created before it: added once, its default giving every row there
-- database, since feed_detect was the only writer before the pipeline operator.
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_attribute
                  WHERE attrelid = 'jetsapi.claim_set_summary'::regclass
                    AND attname = 'computed_by' AND NOT attisdropped) THEN
    ALTER TABLE jetsapi.claim_set_summary ADD COLUMN computed_by text NOT NULL DEFAULT 'database';
    ALTER TABLE jetsapi.claim_set_summary ADD CONSTRAINT claim_set_summary_computed_by_ck
      CHECK (computed_by IN ('database', 'pipeline'));
  END IF;
END
$$;
-- stmt
CREATE INDEX IF NOT EXISTS claim_set_summary_session_idx
  ON jetsapi.claim_set_summary (session_id);
-- stmt
-- One ranked causal hypothesis for an incident, emitted with the table above.
--
-- **contradicting_evidence is NOT NULL because the model marks it required, and that
-- is the whole point of the column.** The proposal calls it a calibration control:
-- an agent that can omit the evidence against its own hypothesis will. That side has a
-- substrate already built -- AnomalyConfounder's fourteen members are the record's own
-- statement of what a detector could not rule out -- and EvidenceSource gained
-- detector_confounder so a hypothesis can name it. An
-- empty array is the honest value where the agent asserts none exists; null is not.
--
-- Both evidence columns are jsonb rather than text[]. Evidence is a value object with
-- three fields and no table of its own (it is a JetsaValue, $as_table = false, on the
-- jets:State precedent), so it inlines; text[] is what the emitter's unmapped-type
-- fall-through would have produced, and it would have stored three fields as one
-- opaque string per item. That is the silent text widening reaching a composite, and
-- tabling this entity is what exposed it.
--
-- **hypothesis_locus and basis were added deliberately before the first row was
-- written.** The requirement that *a human can read the ranking's basis* was met in
-- what the ranker emits and did not survive the write, because this table had a column
-- for neither.
--
-- hypothesis_locus is constrained by the SAME vocabulary incident_locus is: the CHECK
-- below interpolates the one {loci} the emitter builds from M.IncidentLocus, so there is
-- no second list to drift. It is required because the ranker's headline finding was that
-- 20 of 29 model-generated hypotheses sat at loci triage did not find present -- and
-- without this column a hypothesis raised at an absent locus is indistinguishable in
-- stored data from a sound one, which would persist that failure mode in a form that
-- hides it.
--
-- basis is counts rather than prose: the two evidence lengths and the evidenceability
-- tier the ranker sorts on. A count can be checked against the arrays on
-- the same row and a sentence cannot. It is persisted rather than left to be recomputed
-- because *re-run it* is false twice over: the model arm is not deterministic (16
-- hypotheses on one run and 13 on the next from identical input), and the evidence itself
-- expires on two clocks the row does not share -- RETENTION_DAYS with no default, and six
-- months hard-coded on the run header.
--
-- hypothesis_incident_ref has no foreign key, on approval_event.run_ref's precedent:
-- these tables are installed by one call and purged by session, and a constraint here
-- would order inserts that shadow mode has no reason to order. The index is what the
-- question actually needs.
CREATE TABLE IF NOT EXISTS jetsapi.hypothesis (
{hypothesis_columns},
  CONSTRAINT hypothesis_cause_category_ck
             CHECK (cause_category IS NULL OR cause_category IN ({classifications})),
  CONSTRAINT hypothesis_locus_ck CHECK (hypothesis_locus IN ({loci}))
);
{hypothesis_alters}{hypothesis_locus_check}-- stmt
-- "The ranking for this incident, in order", which is the only way a human reads
-- hypotheses and is not answerable from the primary key.
CREATE INDEX IF NOT EXISTS hypothesis_incident_idx
  ON jetsapi.hypothesis (hypothesis_incident_ref, rank);
-- stmt
-- A proposed corrective action -- **with no executor, and nothing yet writes a row.**
-- Nothing acts; what the table buys is that an autonomy gate has a subject. Autonomy
-- tiers are recorded, trustworthy and gate nothing, and autonomy_tier_required is the one property in the model that names the
-- authority an *action* needs rather than the authority a run had.
--
-- **remediation_reversibility_ck is the proposal's own validator rule and not a local
-- policy.** The proposal states it: "reversibility: irreversible is rejected at schema
-- level. No irreversible remediation may be persisted at any tier." So the Reversibility vocabulary carries three members -- the rule is about the
-- third -- and this table accepts two. The excluded value is read off the enum rather
-- than spelled here, so a rename moves the rule instead of quietly widening it, which
-- is the same mechanism as incident_step_confounder_ck above.
--
-- **The cost of that CHECK is worth naming beside it.** An agent that concludes the
-- only available correction is irreversible cannot record the conclusion; it can only
-- decline to propose. The record then shows nothing where a refusal happened, which is
-- a gap a supervision screen cannot display and a metric cannot count. Enforcing the
-- proposal's own rule is still the right call -- the alternative is a table that
-- accepts a row the proposal forbids -- but it is a trade rather than a free guard.
--
-- Four of the proposal's nine required Remediation properties are absent: action_type,
-- proposed_by, rationale and blast_radius. The first is the executor's dispatch key and
-- a tier rule keyed on it would be inventing the autonomy gate here; the others are read by a
-- screen that does not write yet. approver and approved_at are absent for a different
-- reason -- ApprovalEvent.subject_ref is documented as "the Remediation or ChangeProposal
-- being decided", so they are already a row in jetsapi.approval_event, and inlining them
-- would be two writable statements of one fact.
CREATE TABLE IF NOT EXISTS jetsapi.remediation (
{remediation_columns},
  CONSTRAINT remediation_tier_ck CHECK (autonomy_tier_required IN ({tiers})),
  CONSTRAINT remediation_approval_state_ck
             CHECK (remediation_approval_state IN ({approval_states})),
  -- The proposal's rule: '{irreversible}' is a member of the vocabulary and is not
  -- a persistable value.
  CONSTRAINT remediation_reversibility_ck
             CHECK (reversibility IN ({persistable_reversibilities}))
);
{remediation_alters}-- stmt
-- "What has been proposed for this incident", which is how a supervision screen reaches
-- a remediation and is not answerable from the primary key.
CREATE INDEX IF NOT EXISTS remediation_incident_idx
  ON jetsapi.remediation (incident_ref, remediation_approval_state);
-- stmt
-- One transition of one incident. The preamble of the proposal's state machines says
-- "Every transition records actor, agent version where applicable, and timestamp" and
-- then draws four machines and no entity to record one. jetsapi.approval_event is that
-- entity for ChangeProposal; this is it for Incident.
--
-- **The reason it is owed is a labelled population rather than an audit trail.** Three
-- of IncidentStatus's eleven values are adjudications rather than progress --
-- reclassified, verified, suppressed_as_benign -- so the lifecycle already carried the
-- verdicts the four label-bearing metrics need. What it did not carry is
-- who reached them, and a label the measured system may have written is not a label.
--
-- **event_actor_kind is a column and not a spelling convention**, which is the one place
-- this table departs from approval_event's shape on purpose. That table's actor is "a
-- user_email or an agent identity" and leaves the two apart by the shape of the string;
-- a metric that partitions human corrections from the system's own reclassifications
-- cannot rest its denominator on a regular expression over an email address.
--
-- **classification_before and classification_after travel on the event because the
-- incident row is mutable.** A second correction overwrites the first, so the pairing
-- the metrics score would be gone. RecordIncidentTransition reads classification_before
-- out of the row inside the same statement that moves it, rather than accepting it from
-- the caller: the party being measured does not state what it is measured against.
--
-- incident_event_reclassified_ck is the proposal's own sentence -- "reclassified returns
-- to triaged with a new classification and a recorded reason" -- as a cross-column rule.
-- It is the second such CHECK in this file and it fires on the same argument as the
-- first: a requirement that is checkable and left in prose goes quiet the first time
-- nobody re-reads the appendix.
--
-- event_run_ref is nullable and that is the table's one stated weakness. agent_audit's
-- run_id is an AgentRun's key, and neither a human at a screen nor a deterministic
-- triage step is an AgentRun. RecordIncidentTransition falls back to the incident's
-- incident_run_ref when the caller names no run; a transition on an incident nothing
-- agentic raised is durable and attributable here and is not in the hash chain.
--
-- Like incident and unlike agent_audit this table has no append-only trigger, and like
-- approval_event it is never updated: a further transition is a further row.
CREATE TABLE IF NOT EXISTS jetsapi.incident_event (
{incident_event_columns},
  CONSTRAINT incident_event_from_status_ck CHECK (from_status IN ({incident_statuses})),
  CONSTRAINT incident_event_to_status_ck CHECK (to_status IN ({incident_statuses})),
  CONSTRAINT incident_event_actor_kind_ck CHECK (event_actor_kind IN ({actor_kinds})),
  CONSTRAINT incident_event_classification_before_ck
             CHECK (classification_before IS NULL
                    OR classification_before IN ({classifications})),
  CONSTRAINT incident_event_classification_after_ck
             CHECK (classification_after IS NULL
                    OR classification_after IN ({classifications})),
  CONSTRAINT incident_event_reclassified_ck
             CHECK (to_status <> '{reclassified}'
                    OR (classification_after IS NOT NULL
                        AND transition_rationale IS NOT NULL))
);
{incident_event_alters}-- stmt
-- "How did this incident get here, in order", which is the whole point of the table and
-- is not answerable from the primary key.
CREATE INDEX IF NOT EXISTS incident_event_incident_idx
  ON jetsapi.incident_event (event_incident_ref, transitioned_at);
-- stmt
-- "Which verdicts did people reach, and when" -- the query a labelled population is
-- counted with. Partial on the actor kind because the human rows are
-- the scarce ones and the index exists to make counting them cheap.
CREATE INDEX IF NOT EXISTS incident_event_human_verdict_idx
  ON jetsapi.incident_event (to_status, transitioned_at)
  WHERE event_actor_kind = '{human_kind}';
-- stmt
-- One finding joined to an incident raised on another session: which incident, which
-- session and locus the finding is at, and when triage made the join.
--
-- **A record, and nothing reads it to decide anything.** Which incident a finding belongs
-- to is derived on every read, from the positions, the findings, the incidents and the
-- verdicts (jets/agentic/feedcondition and jets/agentic/runcondition), and stays so
-- whether the rows here are present, absent or wrong. What a derivation cannot say is what
-- the rule concluded on a past day, or when; a row says both, and it cannot be recovered
-- later if it is not written when the join is made.
--
-- **Two times, and they are not the same clock.** joined_at is the time triage made the
-- join, by triage's own clock. finding_dated_at is the date the finding itself carries,
-- which the rule compares with a person's verdict: the earliest detected_at of the feed's
-- anomalies at the locus on the session, or the time a run's present verdict was stored. A
-- backfill dates its anomalies at the run that would have seen them, so a joined_at long
-- after finding_dated_at is a finding dated in the past, not one that waited.
--
-- **A row says the finding was placed on that incident and when it first was**, not that it
-- still is. The key is (incident_ref, session_id, locus) and a row is inserted once and
-- never updated, so triaging the session again keeps the first time. A finding a later run
-- places on another incident has a second row, and the first stays, because that join was
-- made too. A finding given an incident of its own after a person's verdict keeps the row
-- of the join it had before. An incident's own session has no row: incident_session_id and
-- incident_detected_at already say it. A join made before this table existed has none.
--
-- It is a table and not an incident_event because a join is not a transition: an event
-- requires a from and a to status, and a join moves none.
--
-- No foreign key, on hypothesis's precedent. A row goes with its incident, deleted by
-- jets/agentic/retention, and with the finding's session, deleted by jets/sessionpurge,
-- whichever goes first.
CREATE TABLE IF NOT EXISTS jetsapi.incident_join (
  incident_ref                     text NOT NULL,
  session_id                       text NOT NULL,
  locus                            text NOT NULL,
  joined_at                        timestamp with time zone NOT NULL,
  finding_dated_at                 timestamp with time zone,
  PRIMARY KEY (incident_ref, session_id, locus),
  CONSTRAINT incident_join_locus_ck CHECK (locus IN ({loci}))
);
{incident_join_locus_check}-- stmt
-- "Which incidents did this session's findings join", and the deletion of a session's rows;
-- the primary key answers only for an incident.
CREATE INDEX IF NOT EXISTS incident_join_session_idx
  ON jetsapi.incident_join (session_id);
"""
    _assert_tables_agree(sql)
    return sql
