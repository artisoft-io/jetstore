---
title: "How a workspace's rules are compiled"
description: "The steps the JetRules compiler takes for each main rule file, from reading the source to writing workspace.db."
kind: explanation
sidebar:
  order: 1
---

A workspace is compiled by `jets/workspace` (`compileWorkspaceV2`), which runs this compiler once for
each **main rule file**, the `rule_sets` of `workspace_control.json`, in sorted order so that two
compiles of one workspace write the same `workspace.db`. For each main rule file:

1. **Read** (`rule_file_reader.go`). The main file and every file it imports, recursively, are read
   into one buffer. The reader keeps the mapping from buffer lines to authored files, so a
   diagnostic names the file and line the author wrote. Each line goes into the buffer as written,
   without the carriage return of a CRLF line end, so a string literal written across lines keeps
   its spaces and tabs (see [String literals](#string-literals)).
2. **Parse** (`JetRule.g4`, `parser/`). An ANTLR grammar; `parser/` is generated from it by
   `compiler/build.sh`. Regenerate with that script rather than with ANTLR alone: it also moves
   the `goto errorExit` ANTLR writes after each rule function's `return` to just before the label,
   where it does the same thing, so that `go vet ./jets/compilerv2/...` has no unreachable code to
   report in the generated parser.
3. **Walk** (`jet_rule_listener*.go`). A listener over the parse tree builds the model: resources and
   literals, classes and their properties, lookup tables, rule sequences and the rules. The
   declarations, `resource`, `volatile_resource` and the typed literals, are read first, by a walk
   of their own (`collectDeclarations`, `declarations.go`), so that a name a rule uses resolves to
   its declaration wherever in the buffer the declaration is (see
   [Declarations and import order](#declarations-and-import-order)). When a rule
   ends (`ExitJetRuleStmt`) it is, in order:
   - given its properties: `o` (optimization, on unless `o=false`) and `s` (salience), either of
     which may be written in quotes (see [Rule properties](#rule-properties));
   - **validated** (`ValidateJetruleNode`). Every antecedent has a variable. A filter reads only
     variables bound by its antecedent or earlier ones, and a negated antecedent only variables
     bound before it. A consequent uses only variables the antecedents bind. Every operator is one
     the engine registers, and no filter writes to the graph;
   - labelled, with the authored and normalized forms of each term;
   - **optimized** ([Reordering a rule's antecedents](/docs/developer/engine/compiler/antecedent-order/)): its antecedents reordered, unless it is invalid or sets `o=false`.
4. **Build the network** (`BuildReteNetwork`, `jet_rule_listener_rete.go`). Once every rule is read,
   the rules' antecedents are joined into one network. Rules that begin with the same terms, by
   normalized label, share those nodes, and each rule's consequents hang off its last antecedent.
   That last node is shared only by rules of the same salience (`terminalReteNode`), so that each
   rule fires at the salience it declares.
   Salience is then checked: an aggregate in a consequent must fire after the rules that feed it.
5. **Analyze and save.** `analyzer/` lists the predicates the rule set reads and the ones it infers, and
   `workspace_db.go` (`SaveJetRuleModel`) writes the model and the network to `workspace.db`.
   `-s` on the command line (`main.go`) also writes the model as JSON.

   **The compiler does not update a `workspace.db`.** A main rule file the database already records
   as one is refused, and the refusal comes before anything is written (`CheckNewMainRuleFile`,
   `workspace_db.go`): `compilerv2 -s` on a directory whose `workspace.db` already holds the file
   exits non-zero having written neither the JSON nor the database, and says so. Save into a new
   `workspace.db`, by moving or removing the old one first, or compile the whole workspace with
   `compile_workspace`, which deletes `workspace.db` before it starts. Until 2026-12-13 the JSON
   was written first and the save refused after. A file the database records only as one another
   main rule file includes is not refused: it becomes a main rule file, keeping its key.

   Everything saved for a main rule file is keyed by it: its network, its triples and its rules
   carry its `workspace_control` key in `source_file_key`, which is how the engine loads one main
   rule file's network. A rule in a file that two main rule files include is therefore saved under
   each. Two things record where the rules came from: `jet_rules.authored_file_key` is the file a
   rule is written in (the main rule file or an included file; a class's generated `ci_` rule is
   its class's file), and `main_support_files` lists every file the main rule file includes,
   directly or through another included file, in the order they were read. Every included file
   has a `workspace_control` row, with `is_main` unset unless it is a main rule file itself.

Once every main rule file is compiled, the workspace compile saves the `rule_sequences` of
`workspace_control.json` (`SaveRuleSequences`): one `rule_sequences` row per sequence, and in
`main_rule_sets` the main rule files it runs, in order, each by its `workspace_control` key. A
sequence's `source_file_key` is the file it is declared in, `workspace_control.json`, which gets a
`workspace_control` row of its own, with `is_main` unset, when the workspace has a rule sequence.
A sequence naming a file that is not a compiled main rule file fails the compile.

The workspace compile then builds `lookup.db` from the lookup tables and archives what the
pipelines and reports fetch (`workspace.tgz`, `reports.tgz`).

A lookup whose `$key` names several columns is keyed on their values joined with no separator, which
is also how the rule engine computes the key it looks up, so the two cannot change apart. Two rows
whose key columns differ but join to the same text, `["1","23"]` and `["12","3"]`, would be one key.
Since December 2026 the compile refuses such a file, naming the lookup table, the two keys and their
rows (`compositeKeyCollision`, `jets/workspace/lookup_tables.go`); until then the two were served as
one key. A key repeated on several rows, as a lookup returning several rows has, is not a collision.

## Compiling a workspace on a workstation

`compile_workspace` (`jets/cmds/compile_workspace`) runs the workspace compile from the command line,
as the image build does: `WORKSPACES_HOME=<dir> WORKSPACE=<name> compile_workspace -w <name> -v <version>`.
Before the rules, it validates the workspace's `user_flows/` and `table_configs/` with
`jets_validate_workspace.mjs`, run by `node` (`jets/workspace/asset_validation.go`). The images carry
the script beside the binary. On a workstation, build it with `npm run build:validator` in
`jetsclient_ide` and set `JETS_WORKSPACE_VALIDATOR` to its path; without either, the compile stops
with an error naming both, before it starts. For a compile check of the rules alone,
`-skip_asset_validation` skips the validation, and the compile log says it was skipped. It is off by
default, and the image build does not pass it.

## The config block, and `$max_rule_exec` refused

A main rule file's `main { ... }` block sets the rule set's configuration, which the compiler
stores in `workspace.db`'s `jetstore_config` and the rule file's `.config.json`:
`$max_looping` (read by the pipeline, the number of loops of a rule set), `$input_types` and
`$main_rule_sets`.

**`$max_rule_exec` is a compile error since 2026-11-27**, at the line that sets it:

```text
error in main.jr at line 4: $max_rule_exec is refused: nothing reads it. The limit it names is
jets:max_vertex_visits on jets:iState; set it with triple(jets:iState, jets:max_vertex_visits,
1000000); in the rule file, or as jets:max_vertex_visits in the process's rule configuration
```

Until then the compiler stored it and nothing read it: neither the engine nor the pipeline, so a
rule author who set it got no limit and no message. The limit it names is the engine's visits of
a rule's vertex, which `ReteSession::initialize` reads from `jets:max_vertex_visits` on
`jets:iState`, as an integer; without it a session stops at 10,000 visits (see
[Limits, memory safety and the sanitizer build](/docs/developer/engine/rule-engine/limits-and-memory-safety/)).
Set it in the main rule file with the triple, or in the process's rule configuration:

```text
triple(jets:iState, jets:max_vertex_visits, 1000000);
```

A workspace that sets `$max_rule_exec` stops compiling until the line is removed or replaced by the
triple. The token stays in the grammar (`MaxRuleExec`, `JetRule.g4`) so that this message, and not a
syntax error, is what the author reads; the refusal is `MaxRuleExecRefused` in
`jet_rule_listener_methods.go`.

## String literals

A string in a rule file is written in double quotes. It is read the same way wherever it appears: a
`text`, `date`, `datetime` or `bool` declaration, a resource or volatile resource value, a rule's
terms (`"..."` or `text("...")`), a `triple(...)`, a compiler directive, a rule sequence's rule sets,
and a lookup table's file, key and column names. Inside the quotes a backslash starts an escape
(`UnquoteString`, `compiler/string_literal.go`):

| Written | Stored |
|---|---|
| `\"` | a double quote |
| `\\` | a backslash |
| `\t`, `\n`, `\r` | a tab, a line feed, a carriage return |

**Any other backslash is kept, with the character after it**, so a regular expression is written with
single backslashes: `"^(\d\d\d)"` stores `^(\d\d\d)`, which is what `literal_regex` receives. To
store a backslash before `"`, `\`, `t`, `n` or `r`, double it: `"\\d"` stores `\d`, and `"a\\tb"`
stores a backslash followed by `t`. A rule property (`[R1, description="..."]`) is kept as written;
see [Rule properties](#rule-properties).

**A cast's value may hold parentheses.** In `text("...")`, `date("...")`, `int(...)` and the other
casts, the type is the word before the first `(` and the value is everything up to the closing `)`,
so `text("a(b")` is the text `a(b`. A cast the compiler cannot read is a compile error at its line.

**A resource name may be written with its name in quotes**, `acme:"has value"` or `rdf:"type"`, when
the name is a keyword or holds characters a name cannot (`EscR`, `jet_rule_listener_utility.go`):
the quotes are removed, and `acme:"has value"` names `acme:has value`. This applies to a name only.
A string literal or a cast in a term is read as this section describes, so `text("\"x:")` is the
text `"x:`.

**A string may be written across lines**, and keeps the line breaks and the spaces and tabs around
them: a literal opened with `"first ` on one line and closed with `   second"` on the next is the
text `first `, a line feed, then `   second`. A line end is a line feed whether the file has LF or
CRLF line ends. To write a tab or a line break without breaking the line, use `\t` or `\n`. A line
that begins or ends with whitespace the parser does not skip itself, such as a form feed or a
no-break space, is still trimmed of all of it, as every line used to be; inside a literal that
removes the spaces at that line's ends too.

**Changed 2026-11-14.** A cast's value was split on every `(`, so `text("a(b")` was read as nothing
and the term holding it was dropped without a message: an antecedent or a triple disappeared, and a
consequent or a filter lost its value. And every line was trimmed, so a literal written across lines
lost the spaces and tabs at the end of each line and at the start of the next. Neither changes what
a workspace that avoided both compiles to.

**Changed 2026-11-14, again.** The quotes of a name written `prefix:"name"` were removed from the
whole text of a term before it was read: an antecedent's subject, predicate and object, a
consequent's subject and predicate, and a triple's three. So a string literal or a cast there that
held `:"` lost every double quote, and `text("\"x:")` was the text `\x:`. A filter and a
consequent's value were read as written. And a consequent whose subject or predicate could not be
read, which happens when the parser recovers from a missing token as in `(?x  1)`, stopped the
compiler with a nil pointer instead of reporting the syntax error; it is now an error at its line
too. A workspace with no such literal compiles to the same `workspace.db`.

**And an antecedent or a triple with a term the parser's recovery left empty**, as in
`(?x  acme:A)` or `triple(acme:s, , 1)`, is now an error at its line too, naming the term and the
part that could not be read; until then it was dropped with only the syntax error to say so. A term
already refused with its own error, such as a bool literal the compiler cannot read, is not reported
a second time.

**An empty literal is a value.** `""`, `text("")` and a `text` declaration of `""` are the empty
text; `bool("")` is null, as an empty bool is everywhere; `date("")` and `datetime("")` are a date
that does not parse, as any other unparsable date literal is. A `volatile_resource` declared with an
empty value names nothing, and is a compile error at its line. So is a `resource` declared with an
empty value, `resource x = "";` or `resource x = "_0:";`: `resource x has an empty value`, in the
file and at the line it is written.

**Changed 2026-12-11.** A `resource` declared with an empty value was dropped without a word: the
declaration declared nothing, and a rule that used its name used a resource named by itself, with
a warning only when the workspace does not set `auto_add_resources`. Both walks now agree: the
declarations' walk does not record it (`declarations.go`), and the listener reports it
(`ExitNamedResourceStmt`). No rule file of the workspaces measured on 2026-12-11 declares one, and
each compiles to the same `workspace.db`.

**Changed 2026-12-10.** `workspace.db` stored an empty literal's value as `NULL`, which the engine
reads as a resource with no value, and it refused to load the workspace: every rule set failed with
`read_resources_cb: resource ... has no value and no symbol`, so one `""` in one rule file stopped
every pipeline of the workspace. The value is now stored as the empty string (`SaveResources`,
`workspace_resource_manager.go`), and a workspace that has no empty literal compiles to the same
`workspace.db`. A `workspace.db` compiled before the change still fails to load, and its log line
now names the resource and says to compile the workspace again.

## Declarations and import order

A name a rule uses is the resource or literal its declaration gives it, whether the declaration
comes before the rule in the buffer or after it, in the same file or in a file imported later. So
the order of a main rule file's imports does not decide whether it compiles, and two orders give
the same rules. Two declarations of one name that disagree, in type or value, are still an error,
`resource Id conflict`, reported at the second of them. A name with no declaration anywhere is
created as a resource named by itself, as it always was, with a warning unless the workspace sets
`auto_add_resources`.

**Changed 2026-12-10.** The listener resolved names in one walk, in buffer order. A name used
before its declaration became a resource named by itself, and the declaration that came later was a
`resource Id conflict` whenever its type or value was not that: a resource declared with a value
other than its name, a `volatile_resource`, a typed literal. So whether a main rule file compiled
depended on its import order. Worse, when the literal had already been written in a rule, as `10`
before `int limit = 10;`, the declaration raised no error, and a rule that had used `limit` before
it compared with a resource named `limit` rather than with 10, without a word. Every main rule file
of the workspaces measured on 2026-12-10 compiles to the same `workspace.db` before and after the
change: none uses a name before its declaration.

**A literal written before its declaration is the declared literal.** `10` in a triple or a rule,
and `int limit = 10;` after it, give one resource, `limit`, as the declaration written first does;
it keeps the key of its first use. The terms before the declaration and those after it are the same
resource, and a rule that writes `10` and one that writes `limit` read the same value either way. A
declaration that names such a literal is checked against the other declarations of its name like
any other, so `int limit = 5;`, then `10`, then `int limit = 10;` is a `resource Id conflict`. Two
names of one value, `int a = 10;` and `int b = 10;`, are still two resources of that value.

**Changed 2026-12-11.** The declaration named the literal and added a second resource of the same
type, name and value, so the compiled model (`.jr.json`, and `build/*.rete.json` in a workspace
compile) held both, the terms before the declaration using the first and those after it the second,
and each resource after it had a model key one higher. `workspace.db` held one row for the two,
because `SaveResources` writes a resource of the same type, name and value once, so the engines read
the same rules. The declaration was also not checked against an earlier one of its name, so
`int limit = 5;`, `10`, `int limit = 10;` compiled, and the rules after the second declaration read
`limit` as 10. A name used before two declarations of its value, `b` before `int a = 10;` and
`int b = 10;`, likewise became two resources `b`; it is one. A workspace with a literal written
before its declaration, or a name used before two declarations of its value, compiles to the same
`workspace.db` as before, and only the model's keys change; one with two declarations of a name that
disagree no longer compiles. None of the workspaces measured on 2026-12-11 has any of them: each
compiles to the same `workspace.db` and the same `.jr.json`, byte for byte.

## Rule properties

A rule's properties are written in its header, `[R1, o=false, s=10, description="..."]`, each a
string, `true`, `false` or an integer. The compiler keeps each **as written**, quotes and escapes
included: in the rule's label and in `workspace.db`'s `rule_properties`, which is where the workspace
guide reads a rule's `description` from. The guide reads a quoted property with the escapes of a
string literal, as below, and shows a line break in it as a space
([Document a workspace](/docs/developer/how-to/document-a-workspace/#2-describe-the-rules)).

**It reads a property it acts on as the value it stands for** (`RuleProperty`,
`jet_rule_listener_validation.go`): a quoted value is read as its string, with the escapes of a
string literal, so `o="false"` is `o=false` and `s="10"` is `s=10`. The properties it acts on are
`o` (optimization: off for `false`, `f` or `0`, in any case), `s` (salience: an integer, refused
otherwise), `aggregate_check` (the aggregate salience check: off for `false`, `f` or `0`) and `i`,
which it writes itself, as `i=true`, on a class's generated `ci_` rule. Any other property, such as
`description` or `flag`, is kept for whoever reads it.

**Changed 2026-11-14.** The compiler used to read a property with its quotes, so `o="false"` left
optimization on, `aggregate_check="false"` left the check on, and `s="10"` was an invalid salience. A
workspace that writes these unquoted compiles to the same `workspace.db`.

**Changed 2026-11-13.** The compiler used to remove the quotes and nothing else, so `"\""` was stored
as a backslash and a quote, `"a\\b"` kept both backslashes, and `"\t"` was a backslash and a `t`.
A workspace whose strings contain `\"`, `\\`, `\t`, `\n` or `\r` compiles to different values
after the change; one that writes a backslash only before other characters, as regular expressions
usually do, compiles to the same `workspace.db`.
