# Test Data

This directory contains test data files for the rete unit tests.

## `rete_meta_store_factory_test0.cc`

- `rete_meta_store_factory_test0.cc` unit test is a basic sqlite 3 test.
- Two further tests loaded a complete workspace db built with compiler v1 and v2. The db was
  never in the repository, so they always skipped; they were removed on 2026-10-21.

## `lookup_reference_db_test.cc`

- `lookup_reference_db_workspace.db` is compiled by the Go compiler (`workspace.CompileWorkspace`)
  from the four files of `lookup_reference_db/`, staged as `jet_rules/ref/` of a copy of
  `jets/jetrules/test_ws` whose `workspace_control.json` lists only `ref_reader.jr`, `ref_free.jr`
  and `ref_by_var.jr`, with `code_names.csv` at `lookups/ref/code_names.csv`. The compile's
  `workspace.BuildReferenceDb` option wrote `lookup_reference_db_reference.db`, its reference
  database. `jets/rulestest/harness/reference_db_test.go` stages and compiles a workspace the same
  way. The workspace has no `lookup.db` table.

## To update workspace and lookup db of test cases

This is based on the compiler v1 (python-based) and will need to be
updated to use compiler v2.

From the `rete` source directory, compile the workspace db:

```bash
docker run --rm -v=`pwd`/test_data:/go/work -w=/usr/local/lib/jets/compiler   --entrypoint=python3 jetstore:bullseye jetrule_compiler.py --base_path /go/work --in_file lookup_helper_test_workspace.jr -d --rete_db lookup_helper_test_workspace.db
```

Alternative if you have a python env, from the `test_data` directory:

```bash
python3 ../../compiler/jetrule_compiler.py --base_path . --in_file lookup_helper_test_workspace.jr -d --rete_db lookup_helper_test_workspace.db
```

Compile the lookup table:

```bash
docker run --rm -v=`pwd`/test_data:/go/work -w=/usr/local/lib/jets/compiler --entrypoint=python3 jetstore:bullseye jetrule_lookup_loader.py --base_path /go/work --rete_db lookup_helper_test_workspace.db --lookup_db lookup_helper_test_data.db
```

Alternative if you have a python env, from `test_data` directory:

```bash
python3 ../../compiler/jetrule_lookup_loader.py --base_path . --rete_db lookup_helper_test_workspace.db  --lookup_db lookup_helper_test_data.db
```
