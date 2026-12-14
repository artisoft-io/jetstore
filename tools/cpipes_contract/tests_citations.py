"""The matrix's citations, checked by the suite rather than only by `check --code`.

`check --code` is a command somebody has to remember to run, and it was not run: a
change that adds a few lines above a cited declaration moves every citation below it,
and the matrix had collected hundreds of such misses before anybody looked. This
test runs the same rule over every citation into this repository, so the suite fails
at the change that moves a cited line, while the cause is still in the diff.
`cpipes-contract relocate --code ../.. --apply` is the repair.

Citations into `workspaces/` are out of scope here: they resolve only in a checkout
holding the workspaces beside JetStore, which `check --code` covers when it is run
from one.
"""

from __future__ import annotations

import subprocess
from pathlib import Path

import pytest

from cpipes_contract.check import (
    check_citations,
    check_prose_citations,
    cites,
    evidence_problem,
    is_declaration,
)
from cpipes_contract.matrix_schema import ConstraintRow, Evidence, FieldRow, Matrix, TypeRow
from cpipes_contract.relocate import apply, apply_prose, relocate, relocate_prose

HERE = Path(__file__).parent
REPO = HERE.parent.parent


def test_every_citation_into_jetstore_names_what_it_cites():
    matrix = Matrix.load(HERE / "matrix")
    unchecked: list[str] = []
    # A workspaces root that holds no workspace: every `workspaces/` citation is
    # set aside rather than reported, whatever this checkout has beside it.
    problems = check_citations(matrix, REPO, HERE / "matrix", unchecked)
    assert problems == [], (
        f"{len(problems)} citation(s) no longer name what they cite; "
        "`cpipes-contract relocate --code ../.. --apply` carries moved lines:\n"
        + "\n".join(problems[:20])
    )
    # The set-aside citations are the generator evidence, and only that.
    assert all(u.split(": ", 1)[1].startswith("workspaces/") for u in unchecked)


def test_every_line_reference_in_the_prose_resolves():
    """The `file:line` references in `notes` and `description` name a file
    that exists and a line inside it."""
    problems = check_prose_citations(Matrix.load(HERE / "matrix"), REPO)
    assert problems == [], "\n".join(problems[:20])


# --- relocate -------------------------------------------------------------------


def _git(root: Path, *args: str) -> str:
    return subprocess.run(
        ["git", "-C", str(root), "-c", "user.name=t", "-c", "user.email=t@t", *args],
        check=True,
        capture_output=True,
        text=True,
    ).stdout


REAL = Matrix.load(HERE / "matrix")


def _type_row(go_struct: str, doc_ref: str) -> TypeRow:
    return REAL.types[0].model_copy(update={"go_struct": go_struct, "doc_ref": doc_ref})


def _field_row(
    go_struct: str,
    field_name: str,
    json_key: str,
    ref: str,
    evidence: Evidence = Evidence.COMMENT,
    notes: str = "-",
) -> FieldRow:
    return REAL.fields_[0].model_copy(
        update={
            "go_struct": go_struct,
            "type_token": "*",
            "field_name": field_name,
            "json_key": json_key,
            "declared_in": go_struct,
            "evidence": evidence,
            "evidence_ref": ref,
            "notes": notes,
        }
    )


def _commit(repo: Path, message: str, model: str | None = None, matrix: Matrix | None = None) -> None:
    """Commit a version of model.go and of the matrix, as one commit."""
    if model is not None:
        (repo / "model.go").write_text(model)
    if matrix is not None:
        matrix.save(repo / "matrix")
    _git(repo, "add", "-A")
    _git(repo, "commit", "-q", "-m", message)


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    _git(tmp_path, "init", "-q")
    return tmp_path


SPEC = "package m\n\ntype Spec struct {\n\tName string `json:\"name\"`\n}\n"


def test_relocate_carries_a_line_that_moved(repo: Path):
    matrix = Matrix(types=[_type_row("Spec", "model.go:3")], fields_=[], constraints=[])
    _commit(repo, "one", SPEC, matrix)
    _commit(
        repo, "two",
        'package m\n\nimport "fmt"\n\nvar _ = fmt.Sprint\n\n'
        "type Spec struct {\n\tName string `json:\"name\"`\n}\n",
    )
    assert check_citations(matrix, repo) != []

    moves = relocate(matrix, repo, repo / "matrix")
    assert [(m.old, m.new) for m in moves] == [("model.go:3", "model.go:7")]
    assert apply(moves) == 1
    assert check_citations(matrix, repo) == []


def test_relocate_does_not_guess_when_the_line_itself_changed(repo: Path):
    matrix = Matrix(types=[_type_row("Spec", "model.go:3")], fields_=[], constraints=[])
    _commit(repo, "one", SPEC, matrix)
    _commit(
        repo, "two",
        "package m\n\ntype Renamed struct {\n\tName string `json:\"name\"`\n}\n"
        "\n// Spec is mentioned here.\n",
    )

    moves = relocate(matrix, repo, repo / "matrix")
    assert len(moves) == 1 and moves[0].new is None
    assert apply(moves) == 0
    assert matrix.types[0].doc_ref == "model.go:3"


# Two structs with a field of the same name, which `--code`'s substring rule
# cannot tell apart. The citation is ShufflingSpec's Comment, at line 9.
TWO_STRUCTS = (
    "package m\n\n"
    "// filler 1\n// filler 2\n// filler 3\n// filler 4\n// filler 5\n"
    "type ShufflingSpec struct {\n"
    "\tComment string `json:\"comment,omitempty\"`\n"
    "\tSize    int    `json:\"size\"`\n"
    "}\n\n"
    "type DistinctSpec struct {\n"
    "\tComment    string   `json:\"comment,omitempty\"`\n"
    "\tDistinctOn []string `json:\"distinct_on\"`\n"
    "}\n"
)
# The fillers removed: DistinctSpec's Comment is now at line 9.
FILLERS_REMOVED = TWO_STRUCTS.replace(
    "// filler 1\n// filler 2\n// filler 3\n// filler 4\n// filler 5\n", ""
)
# Two lines added at the top: line 9 names nothing, ShufflingSpec's Comment is at
# 6 and DistinctSpec's at 11.
IMPORT_ADDED = FILLERS_REMOVED.replace("package m\n\n", 'package m\n\nimport "fmt"\n\n', 1)


def _comment_matrix(ref: str) -> Matrix:
    return Matrix(
        types=[], fields_=[_field_row("ShufflingSpec", "Comment", "comment", ref)], constraints=[]
    )


def test_relocate_starts_from_the_commit_that_wrote_the_citation(repo: Path):
    """The same-name field: the newest revision in which line 9 names `comment` is
    the one where it is DistinctSpec's, and anchoring there carried the citation
    onto DistinctSpec's Comment at 11, which `--code` accepts. The commit that
    wrote the citation says line 9 was ShufflingSpec's, which is at 6 now."""
    matrix = _comment_matrix("model.go:9")
    _commit(repo, "the citation is written", TWO_STRUCTS, matrix)
    _commit(repo, "lines removed above", FILLERS_REMOVED)
    _commit(repo, "lines added above", IMPORT_ADDED)
    assert check_citations(matrix, repo) != []

    moves = relocate(matrix, repo, repo / "matrix")
    assert [(m.old, m.new) for m in moves] == [("model.go:9", "model.go:6")]


def test_relocate_all_finds_a_citation_on_a_namesake(repo: Path):
    """A citation `--code` accepts can still be on the wrong line: once the fillers
    go, line 9 is DistinctSpec's Comment. `all_citations` follows every citation
    from the commit that wrote it, and says where it belongs."""
    matrix = _comment_matrix("model.go:9")
    _commit(repo, "the citation is written", TWO_STRUCTS, matrix)
    _commit(repo, "lines removed above", FILLERS_REMOVED)
    assert check_citations(matrix, repo) == []

    assert relocate(matrix, repo, repo / "matrix") == []
    moves = relocate(matrix, repo, repo / "matrix", all_citations=True)
    assert [(m.old, m.new, m.rejected) for m in moves] == [("model.go:9", "model.go:4", False)]


def test_relocate_recovers_a_citation_carried_onto_a_namesake(repo: Path):
    """A later commit carried the citation onto DistinctSpec's Comment. At that
    commit its line declares a field of DistinctSpec, not of ShufflingSpec, so it
    was wrong when written, and the citation it replaced is followed instead."""
    _commit(repo, "the citation is written", TWO_STRUCTS, _comment_matrix("model.go:9"))
    matrix = _comment_matrix("model.go:11")
    _commit(repo, "a bad carry", IMPORT_ADDED, matrix)
    assert check_citations(matrix, repo) == []

    [move] = relocate(matrix, repo, repo / "matrix", all_citations=True)
    assert (move.old, move.new) == ("model.go:11", "model.go:6")
    assert "model.go:9" in move.reason


def test_relocate_follows_a_changed_line_within_its_struct(repo: Path):
    """Where the cited line itself changed, the field is looked for in the struct
    that held it, and nowhere else."""
    matrix = _comment_matrix("model.go:9")
    _commit(repo, "the citation is written", TWO_STRUCTS, matrix)
    _commit(
        repo, "the field is retyped and lines are added above",
        IMPORT_ADDED.replace(
            "\tComment string `json:\"comment,omitempty\"`\n\tSize",
            "\tComment any `json:\"comment,omitempty\"` // retyped\n\tSize",
        ),
    )
    moves = relocate(matrix, repo, repo / "matrix")
    assert [(m.old, m.new) for m in moves] == [("model.go:9", "model.go:6")]


def test_relocate_leaves_an_uncommitted_citation_for_a_reader(repo: Path):
    _commit(repo, "the citation is written", TWO_STRUCTS, _comment_matrix("model.go:9"))
    matrix = _comment_matrix("model.go:2")
    matrix.save(repo / "matrix")
    [move] = relocate(matrix, repo, repo / "matrix")
    assert move.new is None and "working tree" in move.reason


def test_every_citation_is_where_its_history_says():
    """`relocate --all` over the real matrix: no citation `--code` accepts sits on
    a line other than the one its history leads to."""
    shallow = subprocess.run(
        ["git", "-C", str(REPO), "rev-parse", "--is-shallow-repository"],
        capture_output=True, text=True,
    )
    if shallow.returncode != 0 or shallow.stdout.strip() != "false":
        pytest.skip("needs the repository's full history")
    matrix = Matrix.load(HERE / "matrix")
    moves = relocate(matrix, REPO, HERE / "matrix", all_citations=True)
    misplaced = [f"{m.where}: {m.old} -> {m.new}" for m in moves if m.new is not None]
    # And none `--code` accepts whose history cannot be followed: since 2026-11-28 a
    # line the code corrected is followed from the code commit that corrected it.
    misplaced += [
        f"{m.where}: {m.old}: unverified, {m.reason}" for m in moves if m.new is None and not m.rejected
    ]
    # The prose's line references too: carried, or left for a reader.
    misplaced += [
        f"{m.where} {m.column}: {m.old} -> {m.new or m.reason}"
        for m in relocate_prose(matrix, REPO, HERE / "matrix")
    ]
    assert misplaced == [], (
        f"{len(misplaced)} citation(s) on a line they were not written for; "
        "`cpipes-contract relocate --code ../.. --all --apply` carries them:\n"
        + "\n".join(misplaced[:20])
    )


# --- the identifier rule ---------------------------------------------------------


def test_a_name_counts_only_as_a_whole_identifier():
    """A review's cases: a helper or a local named after the field
    passed the substring rule, and passes no longer."""
    error_channel = _field_row("InferSpec", "ErrorChannel", "error_channel", "x.go:1")
    distinct_on = _field_row("DistinctSpec", "DistinctOn", "distinct_on", "x.go:1")
    assert not cites(error_channel, "if errorChannel := errorChannelConfig(t); errorChannel != nil {")
    assert not cites(distinct_on, "if hostIsDistinct && !hasDistinctOn(spec.DistinctConfig) {")
    # What it rightly accepted it still does: the field read, its key, a message.
    assert cites(distinct_on, "return config != nil && len(config.DistinctOn) > 0")
    assert cites(distinct_on, '\tDistinctOn []string `json:"distinct_on"`')
    assert cites(error_channel, 'return fmt.Errorf("error_channel must name a channel")')


def test_a_key_that_is_a_go_keyword_names_the_field_only_in_a_literal():
    """`type PipeSpec struct {` is the struct, not its `type` field."""
    row = _field_row("PipeSpec", "Type", "type", "x.go:1")
    assert not cites(row, "type PipeSpec struct {")
    assert cites(row, '\tType string `json:"type"`')
    assert cites(row, "switch spec.Type {")
    assert cites(row, 'return fmt.Errorf("unknown type %q", t)')


def test_a_constraint_member_counts_by_its_key_or_its_go_name():
    row = ConstraintRow(
        go_struct="HashExpression", type_token="*", kind="precedence",
        members="nbr_jets_partitions|max_nbr_jets_partitions", enforce="prompt",
        evidence="comment", evidence_ref="x.go:1", review="unreviewed", reviewed_hash="-",
        notes="-",
    )
    # The key respelled in Go...
    assert cites(row, "// NbrJetsPartitions takes precedence over MaxNbrJetsPartitions.")
    # ...and, given the matrix, the field's actual Go name.
    assert not cites(row, "n := spec.NbrJetsPartitionsAny")
    assert cites(row, "n := spec.NbrJetsPartitionsAny", REAL)
    assert not cites(row, "func nbrJetsPartitionsOf(spec *HashExpression) int {", REAL)


# --- the evidence kind -------------------------------------------------------------

DECLARED = (
    "package m\n\n"
    "type Spec struct {\n"
    "\t// Size is the size.\n"
    "\tSize int `json:\"size\"`\n"
    "\tInner struct {\n"
    "\t\tSize int\n"
    "\t}\n"
    "}\n\n"
    "func build(s *Spec) int {\n"
    "\tfor _, c := range []struct {\n"
    "\t\tsize int\n"
    "\t}{\n"
    "\t\t{s.Size},\n"
    "\t} {\n"
    "\t\t_ = c\n"
    "\t}\n"
    "\t// the Size default\n"
    "\treturn s.Size\n"
    "}\n"
)


def test_is_declaration_reads_the_block_the_line_is_in():
    lines = DECLARED.splitlines()
    declared = {i + 1 for i in range(len(lines)) if is_declaration(lines, i)}
    # The tagged field, the nested struct's field, and the comment in the struct;
    # not the composite literal of an anonymous struct type, nor the function body.
    assert {5, 7} <= declared
    assert not declared & {15, 19, 20}


def test_a_builder_citation_must_be_code(tmp_path: Path):
    (tmp_path / "model.go").write_text(DECLARED)
    lines = DECLARED.splitlines()

    def problems(line: int, evidence: Evidence) -> list[str]:
        row = _field_row("Spec", "Size", "size", f"model.go:{line}", evidence)
        return check_citations(Matrix(types=[], fields_=[row], constraints=[]), tmp_path)

    # The declaration is evidence for a comment row, and for nothing else.
    assert problems(5, Evidence.COMMENT) == []
    assert "declaration" in problems(5, Evidence.BUILDER)[0]
    assert "declaration" in problems(5, Evidence.VALIDATOR)[0]
    # A comment naming the field is not what the code does.
    assert "comment" in problems(19, Evidence.BUILDER)[0]
    # The read is.
    assert problems(20, Evidence.BUILDER) == []
    assert problems(15, Evidence.BUILDER) == []
    assert evidence_problem(_field_row("Spec", "Size", "size", "x", Evidence.BUILDER), lines, 18)


# --- relocate and the stricter rule ----------------------------------------------

BEFORE_MOVE = (
    "package m\n\n"
    "type Spec struct {\n"
    "\tSize int `json:\"size\"`\n"
    "}\n\n"
    "func build(s *Spec) int {\n"
    "\tif s.Size == 0 {\n"
    "\t\treturn 10\n"
    "\t}\n"
    "\treturn 1\n"
    "}\n"
)
# The check moves into a new function and changes on the way, an import is
# added above, and build keeps a comment that mentions the field.
AFTER_MOVE = (
    "package m\n\n"
    'import "fmt"\n\n'
    "var _ = fmt.Sprint\n\n"
    "type Spec struct {\n"
    "\tSize int `json:\"size\"`\n"
    "}\n\n"
    "func build(s *Spec) int {\n"
    "\t// the Size default is applied by withDefault\n"
    "\treturn withDefault(s)\n"
    "}\n\n"
    "func withDefault(s *Spec) int {\n"
    "\tif s.Size <= 0 {\n"
    "\t\treturn 10\n"
    "\t}\n"
    "\treturn 1\n"
    "}\n"
)


def test_relocate_leaves_a_builder_citation_whose_code_moved_for_a_reader(repo: Path):
    """The line changed, so relocate searched `build` as it is now for the field,
    and the one line still naming it there was the comment: until 2026-11-28 it
    carried the citation onto model.go:12 and reported it carried. A comment is not
    a candidate for builder evidence, so nothing is carried and a reader decides."""
    row = _field_row("Spec", "Size", "size", "model.go:8", Evidence.BUILDER)
    matrix = Matrix(types=[], fields_=[row], constraints=[])
    _commit(repo, "the citation is written", BEFORE_MOVE, matrix)
    _commit(repo, "the check moves into withDefault", AFTER_MOVE)
    [move] = relocate(matrix, repo, repo / "matrix")
    assert move.new is None and move.rejected


def test_relocate_still_carries_a_comment_citation_onto_a_declaration(repo: Path):
    """For a comment row the declaration is the evidence, and is still searched."""
    row = _field_row("Spec", "Size", "size", "model.go:4")
    matrix = Matrix(types=[], fields_=[row], constraints=[])
    _commit(repo, "the citation is written", BEFORE_MOVE, matrix)
    _commit(
        repo, "the field is retyped below an added line",
        BEFORE_MOVE.replace("\tSize int `json:\"size\"`\n", "\tName string\n\tSize int64 `json:\"size\"`\n"),
    )
    assert [(m.old, m.new) for m in relocate(matrix, repo, repo / "matrix")] == [
        ("model.go:4", "model.go:5")
    ]


# --- line references in the prose ------------------------------------------------


def test_check_resolves_the_prose_references(tmp_path: Path):
    (tmp_path / "pkg").mkdir()
    (tmp_path / "pkg" / "model.go").write_text(BEFORE_MOVE)

    def problems(notes: str) -> list[str]:
        row = _field_row("Spec", "Size", "size", "pkg/model.go:4", notes=notes)
        return check_prose_citations(Matrix(types=[], fields_=[row], constraints=[]), tmp_path)

    assert problems("read in build (model.go:8) and pkg/model.go:9-10") == []
    assert "past the end" in problems("see model.go:80")[0]
    assert "not found" in problems("see other.go:1")[0]
    assert "no file" in problems("read in build (:8)")[0]
    # A line of a named commit is a snapshot, and is not resolved here.
    assert problems("was 1a2b3c4d:pkg/model.go:80 when written") == []


def test_relocate_carries_the_prose_references(repo: Path):
    notes = "checked in build (model.go:8), returned at model.go:11-12, kept at 1a2b3c4d:model.go:3"
    row = _field_row("Spec", "Size", "size", "model.go:4", notes=notes)
    matrix = Matrix(types=[], fields_=[row], constraints=[])
    _commit(repo, "the notes are written", BEFORE_MOVE, matrix)
    _commit(repo, "two lines added above", BEFORE_MOVE.replace("package m\n", "package m\n\n// one\n// two\n", 1))
    moves = relocate_prose(matrix, repo, repo / "matrix")
    assert sorted((m.old, m.new) for m in moves) == [
        ("model.go:11-12", "model.go:14-15"),
        ("model.go:8", "model.go:11"),
    ]
    assert apply_prose(moves) == 2
    assert matrix.fields_[0].notes == (
        "checked in build (model.go:11), returned at model.go:14-15, kept at 1a2b3c4d:model.go:3"
    )


def test_relocate_leaves_a_prose_reference_whose_line_went(repo: Path):
    row = _field_row("Spec", "Size", "size", "model.go:4", notes="checked at model.go:8")
    matrix = Matrix(types=[], fields_=[row], constraints=[])
    _commit(repo, "the notes are written", BEFORE_MOVE, matrix)
    _commit(repo, "the check moves into withDefault", AFTER_MOVE)
    [move] = relocate_prose(matrix, repo, repo / "matrix")
    assert move.new is None and "changed block" in move.reason


# --- a citation whose line the code corrected ----------------------------------

# Line 5 is the struct's closing brace: a citation of `Name` there was wrong when
# written. A comment added above the struct then moves `Name` onto line 5.
NAME_ON_5 = SPEC.replace("type Spec", "// Spec is a spec.\ntype Spec", 1)


def _name_matrix(ref: str) -> Matrix:
    return Matrix(types=[], fields_=[_field_row("Spec", "Name", "name", ref)], constraints=[])


def test_relocate_all_verifies_a_citation_the_code_corrected(repo: Path):
    """The matrix's citation is unchanged since it was written and the code made
    its line right afterwards. It is followed from that code commit, so `--all`
    finds it where its history says it is. Until 2026-11-28 it was unverified for
    ever: its line did not name it at the commit that wrote it."""
    matrix = _name_matrix("model.go:5")
    _commit(repo, "the citation is written ahead of the code", SPEC, matrix)
    _commit(repo, "the code moves its line onto the citation", NAME_ON_5)
    assert check_citations(matrix, repo) == []
    assert relocate(matrix, repo, repo / "matrix", all_citations=True) == []


def test_relocate_carries_a_citation_from_the_code_commit_that_corrected_it(repo: Path):
    matrix = _name_matrix("model.go:5")
    _commit(repo, "the citation is written ahead of the code", SPEC, matrix)
    _commit(repo, "the code moves its line onto the citation", NAME_ON_5)
    _commit(repo, "lines added above", NAME_ON_5.replace("package m\n\n", 'package m\n\nimport "fmt"\n\n', 1))
    assert check_citations(matrix, repo) != []

    [move] = relocate(matrix, repo, repo / "matrix")
    assert (move.old, move.new) == ("model.go:5", "model.go:7")
    assert "anchored at" in move.reason


def test_relocate_leaves_a_citation_no_version_of_the_code_makes_right(repo: Path):
    matrix = _name_matrix("model.go:5")
    _commit(repo, "the citation is written on the brace", SPEC, matrix)
    _commit(repo, "a line added below", SPEC + "\nvar x = 1\n")
    [move] = relocate(matrix, repo, repo / "matrix", all_citations=True)
    assert move.new is None and "nor in any later version" in move.reason


# --- what `relocate` says a carry costs the review stamp --------------------------

THREE_FIELDS = (
    "package m\n\n"
    "type Spec struct {\n"
    "\tSize int `json:\"size\"`\n"
    "\tName string `json:\"name\"`\n"
    "\tKind string `json:\"kind\"`\n"
    "}\n\n"
    "func build(s *Spec) int {\n"
    "\tif s.Size == 0 {\n"
    "\t\treturn 10\n"
    "\t}\n"
    "\treturn 1\n"
    "}\n"
)


def test_relocate_counts_a_description_carry_as_lapsing_its_review(repo: Path, capsys):
    """`description` is inside the review stamp and `notes` is not (`_UNSTAMPED`),
    so a reference carried in a reviewed row's `description` lapses its review, and
    one carried in `notes` does not. Until 2026-12-13 the summary counted carried
    `evidence_ref`s only and said all prose was outside the stamp."""
    from cpipes_contract.main import main
    from cpipes_contract.matrix_schema import Review

    base = next(r for r in REAL.fields_ if r.review is Review.REVIEWED)

    def row(field_name: str, line: int, review: Review, description: str, notes: str) -> FieldRow:
        return base.model_copy(
            update={
                "go_struct": "Spec",
                "type_token": "*",
                "field_name": field_name,
                "json_key": field_name.lower(),
                "declared_in": "Spec",
                "evidence": Evidence.COMMENT,
                "evidence_ref": f"model.go:{line}",
                "review": review,
                "description": description,
                "notes": notes,
            }
        )

    matrix = Matrix(
        types=[],
        fields_=[
            # reviewed, the reference in description: lapses
            row("Size", 4, Review.REVIEWED, "checked in build (model.go:10)", "-"),
            # reviewed, the reference in notes: does not
            row("Name", 5, Review.REVIEWED, "a name", "checked at model.go:10"),
            # not reviewed: nothing to lapse
            row("Kind", 6, Review.UNREVIEWED, "checked in build (model.go:10)", "-"),
        ],
        constraints=[],
    )
    _commit(repo, "the rows are written", THREE_FIELDS, matrix)
    # Two lines above build and below the struct: the evidence_refs stay where
    # they are, every prose reference moves.
    _commit(repo, "two lines added above build", THREE_FIELDS.replace("func build", "// one\n// two\nfunc build", 1))

    assert main(["relocate", "--matrix", str(repo / "matrix"), "--code", str(repo)]) == 1
    out = capsys.readouterr().out
    assert "3 line reference(s) in notes or description carried" in out
    assert "1 reviewed row(s) change in a stamped column" in out
    assert "prose is outside the review stamp" not in out
