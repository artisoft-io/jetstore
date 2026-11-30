---
title: "Limits, memory safety and the sanitizer build"
description: "The default vertex visit limit, the leaks and crash fixed in the engine and its bridge, the sanitizer build, and a literal the engine did not create."
kind: explanation
sidebar:
  order: 4
---

## A literal or resource the engine did not create says so — 2026-11-27

`compute_pipes.JetResourceManager`'s `New*` methods (`NewTextLiteral`, `NewResource`,
`NewIntLiteral`, `NewDateLiteral` and the rest) return a node and no error. The native adaptor's
(`JetResourceManagerNative`, `jets/compute_pipes/jetrules_native_adaptor`) discarded the bridge's
error and returned a node holding nothing: its `Type()` was `""`, its `Value()` nil, an `Insert`
with it failed with the engine's bare return code, and nothing said which value or why. The bridge
fails such a call for **a literal or resource made through the meta graph's manager
(`GetMetaResourceManager`) after the first RDF session opened**, when the meta graph is locked and
only what it already holds is returned, and for a date it cannot read.

Changing the interface to return the error would change some 250 call sites, so the node carries it
instead:

- **The error is logged once, with the value**, when the node is made:
  `jetrules native: the rule engine did not create the text literal "...": ...` (a value is cut at
  200 characters).
- **The node carries it**: `Err()` returns a `*NodeCreationError`, and `compute_pipes.NodeErr(node)`
  reads it from any `RdfNode`. `ParseRdfNodeValue`, which reads a rule configuration, and
  `NewRdfNode` return it.
- **Whatever uses the node gets it**: `Insert`, `Erase` and `Retract` return it, naming the subject,
  predicate or object; `Contains` and `ContainsSP` are false; `GetObject` is nil; and `FindSPO`,
  `FindSP` and `FindS` return an empty iterator, not nil.
- The node reads as null (`IsNil`, `Type()` `"null"`, `Value()` nil, `String()` `""`), and
  `Equals` is false for it.

A meta literal is therefore made before the first session opens, as rule configuration is, or made
through the session's own manager (`GetResourceManager`). `TestANodeNotCreatedCarriesTheError` in
the adaptor's package.

## Leaks, a crash, a default limit and the sanitizer gate — 2026-10-23

On the one engine. None of it changes what a session computes unless the session failed or ran
without a limit before.

- **A session with no `jets:max_vertex_visits` stops at 10,000 visits of a vertex** (decided
  2026-10-23: without one, a rule that never settles ran until the pipeline timed out, with no
  message). `ReteSession::kDefaultMaxVertexVisits`. The error is the one a set limit gives, with
  the limit and the setting named: `{"error":"Maximum vertex visits reached","limit":10000,
  "reason":"the default limit of 10000 visits of a rule's vertex, since jets:max_vertex_visits is
  not set; ...","data":{...}}`. A set limit gives the message it always gave. A value of 0 or less
  still turns the limit off; an integer of any width is read as the limit, where only an `int32`
  was, and a value that is not an integer gets the default with a warning. Production processes
  set 1,000,000. `VertexVisitLimitTest` in `meta_store_sharing_test.cc`.
- **The bridge's ISO date and datetime getters read text that nothing else can change**. The C wrapper's getters returned `c_str()` of a temporary, so the bridge read freed
  memory; a datetime's text is past the small-string buffer, so it read freed heap.
  `get_date_iso_string3` and `get_datetime_iso_string3` now write the text into a buffer the
  caller passes, and `GetDateIsoString` and `GetDatetimeIsoString` in `jets/bridge` pass one of
  64 bytes. The four older getters are kept, deprecated, for C callers: they copy the text into a
  fixed buffer of the calling thread, never freed, but **not safe from Go**. A first version of
  this fix had the bridge use that buffer, and the review found wrong values under concurrency:
  between the cgo call and `C.GoString` a goroutine can move, and another goroutine's call on the
  first thread overwrites the buffer, about one call in 8,000 at 32 goroutines.
  `cwrapper_test.cc`; `TestIsoGettersFromManyGoroutines` in `jets/bridge`.
- **A factory closes what it opened, and so does the lookup helper**.
  `~ReteMetaStoreFactory` calls `reset()` (it was commented out); `LookupSqlHelper` and each
  connection pool close their connections when they go, so a factory deleted any way, not only
  through `delete_jetstore_hdl`, leaks nothing; the helper is owned by the meta stores, so it goes
  after the last session using it. And `TypeOf::type_of` on an unknown data property, and a reset
  or bind error in a lookup, now give their connection back to the pool: each kept one, which
  nothing closed. `LookupDbOpenTest.AFactoryClosesWhatItOpened` counts SQLite's own memory.
- **`lookup.db` is opened only when a lookup table is declared, and read-only**. It was
  opened on every engine build with `sqlite3_open`'s default flags, which create a missing file.
  Every pooled connection is read-only too: their statements are all `SELECT`s. A missing
  `lookup.db` with a table declared is now an error that creates nothing. **The workspace db is
  opened read-only by the lookup helper too**, since 2026-11-28, so a missing one is an error that
  creates nothing there (`LookupSqlHelperInitialize.AMissingWorkspaceDbIsAnErrorAndIsNotCreated`).
  The factory's own connection to it, opened first, is read-only as well since 2026-11-28. It
  never created a missing workspace db: `load_database` checks that the file exists before it
  opens it, and refuses one that does not, naming the path. Read-only closes the gap between that
  check and the open, and the factory only reads the file
  (`ReteMetaStoreFactoryLoad.AMissingWorkspaceDbIsAnErrorAndIsNotCreated`). Through the Go bridge,
  a missing workspace db is an error of `LoadJetRules` that names the path, as every failed load
  is since 2026-11-28: the workspace db, the lookup db when there is one, and the engine's return
  code, whose cause the engine log gives. It read *error loading workspace, see logs*, and only
  the log named the file.
- **The lookup helper fails when its `TypeOf` does**, since 2026-11-28. The failure was ignored,
  so a `TypeOf` with no prepared statement was kept and `type_of` ran on it; now the engine build
  fails, and the helper keeps no `TypeOf` (`LookupSqlHelperInitialize.ATypeOfThatFailsFailsTheHelper`).
  And reading `lookup_tables` finalizes its statement when a row fails as when the rows are done: a
  statement left open kept the connection from closing, and its memory with it
  (`LookupSqlHelperInitialize.ALookupTablesErrorFinalizesItsStatement`). Since 2026-11-28 the
  same holds for the reads of a lookup table's `__key__` bounds when the step gives no row or
  fails (`run_count_statement`, `RunCountStatement.FinalizesItsStatementOnEveryPath` and
  `LookupSqlHelperInitialize.ALookupKeyBoundErrorFinalizesItsStatement`), for the factory's own
  count of a vertex's `beta_row_config` rows, and for its reads of `workspace_control` and of a
  process's meta triples when they fail.
- **A workspace db column the engine reads as text and finds `NULL` is an error naming the row**,
  since 2026-11-28: a lookup table's name, a lookup column's name or type, a main rule file's
  `source_file_name`, a resource's type, a variable's `is_binded`, a rete node's type and a
  `beta_row_config` id. Each was a string built from a null pointer, so the engine build threw,
  or crashed. A lookup table with no name fails the build rather than being skipped: the
  compiler writes every name, so a null one means the file was not written by it, and a table no
  rule can name would only hide that. A data property with no type has none, as an unknown
  property has (`WorkspaceDbNullColumn` in `lookup_sql_helper_test.cc`). A workspace db the
  compiler wrote has none of these `NULL`s, so nothing changes for it.
- **A malformed expression is an error naming its key**, since 2026-11-28. `create_expr`, which
  builds a rete node's filter from the `expressions` table, failed with -1 or a SQLite code and
  logged nothing, so the log named only the vertex. It now logs the expression's key and what is
  wrong with it: no row, no type or operator, a missing argument, a resource key that is neither a
  resource nor a variable, or a type it does not build (`function`, or one it does not know), and
  the vertex's log names the filter's key. The return codes are unchanged
  (`ReteMetaStoreFactoryLoad.AMalformedExpressionIsAnErrorNamingItsKey`). The compiler writes none
  of these, so a compiled workspace sees no change.
- **The antecedent query keys are set once, when the meta store is built**.
  `ReteMetaStore::initialize` numbers each vertex's children by the index of the parent relation
  they query (`AlphaNode::antecedent_query_index`); each session's `BetaRelation::initialize` used
  to write the key into the shared node vertex, a data race while the value was the same. A
  session now adds the indexes in the same order and checks the key. `MetaStoreSharingTest`.
- **The sanitizer gate is one command**, from the repository root:

  ```bash
  cmake -S . -B build-san -DCMAKE_BUILD_TYPE=Release -DJETS_SANITIZE=ON \
    -DJETS_ABSEIL_SOURCE=/path/to/abseil-cpp-20260107.1 \
    && make -C build-san -j8 jets_test && (cd build-san/jets && ctest)
  ```

  `JETS_SANITIZE` compiles and links with AddressSanitizer, leak detection on, and
  UndefinedBehaviorSanitizer, every report fatal, less `null`, `nonnull-attribute` and
  `returns-nonnull-attribute`, under which GCC 13 rejects a constexpr comparison in abseil's
  `hash_policy_traits.h`. abseil must be built with the same flags, since under AddressSanitizer
  its headers change the flat tables' layout: `JETS_ABSEIL_SOURCE` builds it in the tree, or
  `CMAKE_PREFIX_PATH` can name one installed so. The three lookup tests' leaks, which the gate had
  to switch leak detection off for, are gone.
- **The `writes_graph` marks are tested against what the operators do**.
  `OperatorWritesGraph` (`operator_writes_graph_test.cc`) evaluates every operator of
  `operators.txt` on a set of operands, in a session with a lookup table, and an operator that grows
  the inferred graph must be marked, and a marked one must grow it. Today that is `lookup`,
  `multi_lookup`, `lookup_rand`, `multi_lookup_rand`, `range` and `create_entity`, the six the
  file marks. An operator that writes only for an operand the test does not try would pass
  unmarked.
- **The reason for keeping the two retraction defects is gone**, corrected in the 2026-10-08
  section of [Retraction and truth maintenance](/docs/developer/engine/rule-engine/retraction/).
