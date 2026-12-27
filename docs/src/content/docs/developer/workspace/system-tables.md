---
title: "Design of the system tables"
description: "What each JetStore system table is for, how the configuration tables relate, and the design choices behind them."
kind: explanation
sidebar:
  order: 4
---

Notes on the database schema, recording some of the design choices behind JetStore's system tables
in the `jetsapi` schema. Every column of every table is listed in the generated
[System tables](/docs/developer/reference/generated/system-tables/) page, built from
`jets/jets_schema.json`; this page says what the tables are for and how they depend on each other.

Several of them hold configuration that a workspace provides through its initialisation scripts,
which is why these notes sit with the workspace pages.

## Table `users`

Defines the users having access to the platform UI. The users are identified by `email`.
Their passwords are hashed using Provos and Mazières's bcrypt adaptive hashing algorithm.
See [the bcrypt paper](http://www.usenix.org/event/usenix99/provos/provos.pdf).

## Tables `roles` and `role_capability`

`roles` names the roles a user can hold (`users.encrypted_roles`), and `role_capability` the
capabilities each role grants. `jets/jets_init_db.sql` seeds five roles and their capabilities, and
`update_db -initBaseWorkspaceDb` applies it at each new release and at each workspace compile:

- a seeded role is created, or its `details` updated, and holds exactly the capabilities the script
  lists for it, so a capability a release withdraws is removed, and so is one granted to a seeded
  role by hand;
- **a role the installation added is kept, with its `role_capability` rows**. Until November 2026
  the script truncated both tables, so such a role was deleted at the next compile;
- a role a release stops seeding is **not** removed by leaving it out of the list: the script must
  delete it from both tables explicitly. No seeded role has been retired so far.

## The security tables and the restricted logins

`users`, `roles`, `role_capability` and `secret_rotation` change only through JetStore's own
statements: `jets_init_db.sql`, and the Users screen's `update/users` and `delete/users`. **The SQL a
user writes cannot change them**, and cannot read their secret columns (`users.password`,
`users.git_token`, `secret_rotation.secret`), because it never runs as the apiserver's own database
user. It runs as one of two logins, which the apiserver and `update_db` create and keep up to date
at every start (`jets/dblogin`):

| Group role | What runs as it | What it may do |
|---|---|---|
| `jets_reader` | every read whose SQL comes from the client (`raw_query`, `raw_query_map`, a data-table read), a runbook's `query` and `wait` steps, and a pipeline's lookup queries (a `sql_lookup`'s `query`, in a read-only transaction; see [lookup tables](/docs/developer/compute-pipes/lookup-tables/)) | read every table, less the secret columns; call no extension's functions |
| `jets_ide` | the Query Tool's two buttons, a runbook's `ddl` steps, the workspace's own init scripts (`process_config/*_workspace_init_db.sql`), and its reports (`reports/*.sql`, run by `run_reports`) | read and change every table, read-only on the security tables and without their secret columns; create tables outside `jetsapi`, and drop, alter or index only those; no triggers on a table it did not create; call `aws_s3`'s functions |

Each group role is held by a login of the same name with a suffix for the database, such as
`jets_ide_3fa2b1c9d0`. The login is a member of nothing else, so a statement cannot switch to a role
that may do more: a `SET ROLE` on the apiserver's own login could be undone by the statement it was
restricting. **Table `restricted_login`** holds each login's password, generated once per database;
only the apiserver's user may read it, and the password reaches PostgreSQL as a SCRAM verifier.

Both logins reach the schemas that exist when the apiserver starts, and the tables later created in
them. **A schema created after the start**, which the system-table migration does for a table
whose schema does not exist yet (`UpdateTableSchema`, `jets/schema`), is granted to both as it is
created (`dblogin.GrantSchema`); when the logins do not exist yet, the next start grants it.

The apiserver's database user needs `CREATEROLE`, as it did for `jets_reader` before. A login that
holds a privileged attribute, or is a member of another role, stops the start with a message saying
what to revoke.

**`jets_ide` may call `aws_s3`'s and `aws_commons`' functions**, which reports and *Submit DDL* use
to export to S3. Each extension keeps its functions in a schema of its own, `aws_s3` and
`aws_commons`, whatever schema the extension itself is registered in (`public` for
`jets_init_db.sql`), so the start grants the use of those schemas and the call of each of the
extensions' functions, by name. A grant by a user that neither owns them nor holds them `WITH GRANT
OPTION` gives nothing, and PostgreSQL only warns; so the start then checks what `jets_ide` may
call, and when it is not all of it, logs a warning naming the schemas, their owner and the
statements to run as that owner. A report that exports to S3 fails meanwhile with *permission
denied for schema aws_s3*. AWS documents these grants as run by the master user of an RDS or Aurora
database.

**Several JetStore databases on one cluster** share the two group roles, because roles are
cluster-wide; each database has its own logins. Two databases may start together, and whichever
creates a group role first wins; the other carries on with it. From PostgreSQL 16, a user that holds
`CREATEROLE` and is not a superuser may grant only the roles it holds `ADMIN OPTION` on, which are
the roles it created. So when the databases' apiservers connect as different users, the second
database's apiserver stops at its start with a message naming the role and its user, and the one
statement to run as the user that created the roles (or a superuser), such as
`GRANT "jets_reader", "jets_ide" TO "apiserver_b" WITH ADMIN OPTION`. Before PostgreSQL 16,
`CREATEROLE` is enough and no grant is needed.

`update_db` and `run_reports` each run some steps as the apiserver's user and the workspace's SQL as
`jets_ide`:

| Program | As the apiserver's database user | As `jets_ide` |
|---|---|---|
| `update_db` | `jets/jets_init_db.sql` (`$JETS_INIT_DB_SCRIPT`), the system-table migration, the login setup | every `process_config/*_workspace_init_db.sql`, `base__workspace_init_db.sql` included |
| `run_reports` | the session lookups, `input_registry`, `report_execution_status`, the lookup-table sync and compile, a deployment's own report functions | every `reports/*.sql`, scripts and reports alike |

**What follows for ownership:**

- `jets_ide` may drop, alter or index only a table it owns, which is a table it created.
- A table the apiserver's user created cannot be dropped, altered or indexed from a workspace init
  script, a report or the Query Tool. That covers the tables pipelines create, those reports created
  before 2026-11-14, and those init scripts created before release 4.1.6.
- Only the apiserver's user can give such a table to `jets_ide` (`ALTER TABLE ... OWNER TO`); the
  statement is refused from anything that runs as `jets_ide`.

### The code `jets_ide` may not create

PostgreSQL runs some code attached to a table as **whoever reads or writes the table**, not as the
table's owner. The apiserver's user and the pipelines read and write the tables `jets_ide` creates,
so a function `jets_ide` wrote and attached to its own table, in a trigger or a row-level security
policy, would run as the apiserver's user and could change the security tables. The grants cannot
stop it: the privilege to create a table in a schema is also the privilege to create a function
there.

So an event trigger, `jets_ide_code_guard`, refuses that DDL when the login running it is `jets_ide`'s
(`jets/dblogin/codeguard.go`). It refuses:

- `CREATE` and `ALTER` of a function, procedure, trigger, policy, rule, operator or aggregate, and
  `CREATE CAST`, `CREATE EXTENSION`, including the `CREATE OR REPLACE` forms and DDL run inside a
  `DO` block;
- `ALTER TABLE ... ENABLE ROW LEVEL SECURITY` and `FORCE ROW LEVEL SECURITY`, and any `ALTER TABLE`
  that leaves a table with row-level security on;
- a column default, check constraint, generated column, index expression or predicate, domain
  constraint or view that calls:
  - a function outside `pg_catalog`, which includes `aws_s3`'s and every other extension's;
  - a volatile built-in function other than `nextval`, `currval`, `lastval`, `random`,
    `random_normal`, `array_shuffle`, `array_sample`, `gen_random_uuid`, `uuidv4`, `uuidv7`,
    `clock_timestamp` and `timeofday`, which refuses `set_config`, `setval`,
    `pg_terminate_backend`, the advisory locks and the large-object and file functions;
  - a built-in function that runs SQL or reads a table by name: `query_to_xml`, `table_to_xml`,
    `schema_to_xml`, `database_to_xml`, `cursor_to_xml` and their `xmlschema` forms, `ts_stat`,
    `pg_stat_get_activity` and `pg_stat_get_backend_activity`.

The refusal is a `permission denied` error (SQLSTATE `42501`) naming the command, or the object and
the function it calls. Everything else `jets_ide` does is unchanged: tables, inserts, `TRUNCATE`,
indexes, expression indexes on built-in functions, views, defaults such as `now()` or a `serial`
column, check constraints, `DO` blocks, temporary tables, and a call to
`aws_s3.query_export_to_s3` in a statement. The apiserver's own user is not affected.

**Why expressions, and not only functions.** Without functions of its own, `jets_ide` could still
attach a call to a function that exists. `aws_s3.query_export_to_s3` runs the SQL text it is given
and `aws_s3.table_import_from_s3` writes into a table it is named, both as the caller, so on Aurora
a column default calling either would run a statement of the author's choosing as the apiserver's
user. `query_to_xml` in a default would copy a secret column into a row `jets_ide` can read. A call
in a statement is not refused, because it runs as `jets_ide`. What remains is narrower: a view
still runs the built-in functions it calls as its reader, so a view on a system view such as
`pg_stat_activity` shows what its reader may see; that only matters if the apiserver copies the
view's rows into a table `jets_ide` reads.

**Installing it.** Creating an event trigger takes a superuser or, on Amazon RDS and Aurora
PostgreSQL, the master user (`rds_superuser`), which is the apiserver's user on a standard
deployment. The apiserver and `update_db` create or update the trigger at every start, and the
start-up line ends with *IDE code guard on* or *IDE code guard off*. When it is off, a *Warning:*
line says why, and the start goes on: the logins work as before, without the guard. To install it
for an apiserver user that is not a superuser, start the apiserver once (it creates the function),
then, connected to the database as a superuser:

```sql
CREATE EVENT TRIGGER jets_ide_code_guard ON ddl_command_end
  EXECUTE FUNCTION jetsapi.jets_ide_code_guard();
ALTER FUNCTION jetsapi.jets_ide_code_guard() OWNER TO CURRENT_USER;
```

The second statement gives the function to the superuser. The function runs during every user's
DDL, a superuser's included, so it should not stay with a user that could change it. A later
release that changes the function says so in a *Warning:* line; give the function back to the
apiserver's user for one start, which updates it, then take it back.

**Turning it off.** If the guard ever refuses DDL it should not, a pipeline's or the apiserver's own,
set `JETS_IDE_CODE_GUARD=off` in the deploy environment and deploy; the stack passes it to every
component that can set the logins up. No database access is needed: the
apiserver's user drops the event trigger, or disables it, or empties its function when a superuser
owns the trigger, and the start-up line ends *IDE code guard off (disabled by JETS_IDE_CODE_GUARD)*,
followed by a *Warning:* line. When the trigger and its function both belong to a superuser, the
start-up line says the variable could not remove it, and a superuser must drop it. Unset the variable
to put the guard back at the next start; see
[Environment variables](/docs/install/reference/environment-variables/).

Event triggers are per database, and Amazon RDS asks for them to be dropped before a major-version
upgrade: `DROP EVENT TRIGGER jets_ide_code_guard;`. The next start creates it again. To check the
guard at any time: `SELECT evtenabled FROM pg_event_trigger WHERE evtname = 'jets_ide_code_guard'`
returns `O` when it is on.

**Code `jets_ide` created before the guard** stays where it is. At every start the apiserver lists
what `jets_ide` owns that runs as another user, functions, triggers, policies, rules, row-level
security and the expressions above, in a *Warning:* line, and drops none of it: a drop could break a
workspace that relies on it, and its owner is better placed to judge. Review the list, and drop what
is not needed connected as the apiserver's user, which owns `jets_ide`'s objects by membership.

### Reports run as `jets_ide`

`run_reports` (the binary the state machines start, and the `run_reports` Lambda) opens the IDE login
beside its own connection, with the password in `restricted_login`, and runs the workspace's report
SQL on it: a `reports/*.sql` declared `reportOrScript: "script"`, and every statement of a reports
file, including what it exports with `aws_s3.query_export_to_s3`. A deployment's own report functions
(`InstallSpecificFunc`) are deployment code rather than workspace files and stay on the apiserver's
user. A report run that cannot open the IDE login fails; it never falls back to the apiserver's user
(`jets/run_reports/delegate/workspace_sql.go`).

**Upgrading to the release that made this change.** A report that reads, or that inserts, updates,
deletes or truncates rows, needs nothing. So does `CREATE TABLE IF NOT EXISTS` on a table that already
exists, and a temporary table. **A report that indexes, alters or drops a table an earlier release's
`run_reports` created fails with *must be owner of table*,** because that table belongs to the
apiserver's database user. `CREATE INDEX IF NOT EXISTS` is refused too: PostgreSQL checks ownership
before it looks for the index. Give each such table to the IDE login once, connected as the
apiserver's database user (the user in the deployment's DSN secret), for example with `psql`:

```sql
SELECT login_role FROM jetsapi.restricted_login WHERE login_role LIKE 'jets_ide\_%';
ALTER TABLE public.my_report_table OWNER TO jets_ide_3fa2b1c9d0;  -- the login_role above
```

It is refused from the Query Tool and from a workspace init script, which run as `jets_ide`. The
apiserver's user keeps reading and writing the table, as a member of the login. To list the tables the apiserver's user owns outside `jetsapi`:

```sql
SELECT schemaname, tablename FROM pg_tables
WHERE tableowner = current_user AND schemaname NOT IN ('jetsapi', 'pg_catalog', 'information_schema');
```

## A client is never empty

**Since 2026-12-13 the tables whose `client` names a client refuse an empty one**, by a CHECK
constraint `<table>_client_not_empty`, `CHECK (client <> '')`, declared in `jets/jets_schema.json`:
`client_registry`, `client_org_registry`, `source_config`, `input_registry` and
`pipeline_config`, and since 2026-12-14 `process_input`, `rule_config` and `rule_configv2` too. An
empty organisation is still one: `org` may be the empty string, as some clients' organisations are.
`process_input_registry`, the view the *Pipeline Configuration* flow picks a data source from, gives
a domain table's inputs an empty client, since they are every client's; the flow writes the
pipeline's client to the `process_input` row it saves, not the view's.

Before that date `client` was `NOT NULL` with no check, so an empty client could be written by
anything that does not go through the screens' forms, which require a client: the generic insert
statements, a client configuration script loaded by `update_db`, or a registration. Rows with an
empty client were counted at the deployments before the constraints were added, and there were none.

What each write does with an empty client now:

- **The screens and the generic insert and update statements** (`InsertRows`,
  `jets/datatable/data_table_action.go`) are refused with a 400, *a row of ... must name a client*
  (`checkViolation`, `jets/datatable/check_violation.go`).
- **A client configuration script** (`<client>_workspace_init_db.sql`, loaded by `update_db`) is one
  transaction, so the script is refused whole and the error names the constraint.
- **A file key with no client** (no `client=` component, or an empty one) is staged in
  `file_key_staging`, so it is listed among the files that arrived, and registers nothing: it is
  skipped as `no_client` (`RegisterFileKeys`, `jets/datatable/register_file_key_action.go`), and a
  schema event of no client is an error naming it. It was skipped as `no_source_config` before.
- **The other registrations**, of a loaded file (`RegisterFileInputSource`), a domain table
  (`RegisterDomainTables`), a database table (`RegisterDbTableInputSource`) and a report
  (`RegisterReport`, `jets/run_reports/delegate/`), take their client from the run, whose client
  comes from a registration or a pipeline configuration that has one; one with an empty client fails on
  the constraint, as a registration fails on any other database error.
- **A pipeline run whose client is empty is refused at its start** (`applyGlobalConfig`,
  `jets/compute_pipes/global_config.go`); see
  [Global configuration settings](/docs/user/concepts/global-configuration/).

**`pipeline_execution_status` keeps no such constraint, deliberately**: a job's failure is recorded
there with an empty client when the job serves no client, such as the purge (`RecordJobFailure`,
`jets/datatable/job_failure.go`), and so is its session in `session_registry`. The tables that copy a
run's client (`pipeline_execution_details`, `report_execution_status`, `session_deletion`,
`pipeline_execution_status_archive`) keep none either.

**The migration that adds the constraints counts the rows they would refuse before it changes any
table** (`checkNewConstraints`, `jets/migratedb/migrate.go`). A constraint that some rows violate is
added `NOT VALID`: rows written from then on are checked, the rows already there are not, and the
apiserver starts. Its log carries a warning naming the table, the constraint, the count and the query
that finds the rows:

```text
WARNING: 1 row(s) of jetsapi.input_registry violate constraint input_registry_client_not_empty
(CONSTRAINT input_registry_client_not_empty CHECK (client <> '')); the migration adds the constraint
NOT VALID: rows written from now on are checked, these are not. Find them with SELECT * FROM
jetsapi.input_registry WHERE NOT (client <> ''), then correct or delete them; a later migration
validates the constraint once none is left
```

Each later migration counts again: it validates the constraint once no row violates it
(`ValidateChecks`, `jets/schema/schema.go`), and warns again otherwise, in its log and as a row of
[`reported_event`](#table-reported_event) (`check_constraint_not_valid`). Until 2026-12-14 such a row
stopped the migration before it changed any table, and the apiserver did not start. To find the rows
beforehand:

```sql
SELECT 'client_registry' AS t, count(*) FROM jetsapi.client_registry WHERE client = ''
UNION ALL SELECT 'client_org_registry', count(*) FROM jetsapi.client_org_registry WHERE client = ''
UNION ALL SELECT 'source_config', count(*) FROM jetsapi.source_config WHERE client = ''
UNION ALL SELECT 'input_registry', count(*) FROM jetsapi.input_registry WHERE client = ''
UNION ALL SELECT 'pipeline_config', count(*) FROM jetsapi.pipeline_config WHERE client = ''
UNION ALL SELECT 'process_input', count(*) FROM jetsapi.process_input WHERE client = ''
UNION ALL SELECT 'rule_config', count(*) FROM jetsapi.rule_config WHERE client = ''
UNION ALL SELECT 'rule_configv2', count(*) FROM jetsapi.rule_configv2 WHERE client = ''
```

## Table `client_registry`

Is a utility table defining Client identifiers for relating configuration information and
processing results by client. Clients are uniquely defined using a `client` text identifier
of at most 25 characters.

**Since 2026-12-19 two clients may not differ only in letter case**, by a unique index
`client_registry_lower_client_uidx` on `lower(client)`, declared in `jets/jets_schema.json`. A
client's configuration script is found by its lower-cased name
(`process_config/<client>_workspace_init_db.sql`), so `Client_A` and `client_a` would load, and a purge of
either would name, the same script. *Add Client* refuses such a name with a 400 naming the existing
client before the database does (`clientNameCaseClash`, `jets/datatable/client_name_case.go`); the
same name in the same case still updates the client's details. A client configuration script that
inserts one is refused by the index.

**The migration that creates the index counts the names that clash on it first**
(`checkNewUniqueIndexes`, `jets/migratedb/migrate.go`). With none, it creates the index. With some,
it does not create it and goes on, so the apiserver starts; its log carries a warning naming the
clashing names and the query that finds them, recorded as a row of
[`reported_event`](#table-reported_event) (`unique_index_not_created`, the names in
`details.clashes`):

```text
WARNING: 1 value(s) of (lower(client)) of jetsapi.client_registry are held by more than one row, so
unique index client_registry_lower_client_uidx is not created: [Client_A, client_a]. Find them with SELECT *
FROM "jetsapi"."client_registry" WHERE (lower(client)) IN (SELECT lower(client) FROM
"jetsapi"."client_registry" WHERE (lower(client)) IS NOT NULL GROUP BY lower(client) HAVING count(*)
> 1), then rename or delete all but one row of each; a later migration creates the index once none is
left
```

Each later migration counts again, warns again while the names clash, and creates the index once
they do not. Until then *Add Client* still refuses a new clash, and the clients already there keep
working as before. To find them beforehand:

```sql
SELECT lower(client), string_agg(client, ', ') FROM jetsapi.client_registry
GROUP BY lower(client) HAVING count(*) > 1;
```

**The platform clients `Any` and `JetsA`** are deleted and inserted again by `jets/jets_init_db.sql` at
every base init (a new release, a workspace compile, a reset). Once the index exists, a client of the
installation named `any` or `jetsa` in another case, made after the platform client was deleted, keeps
the platform client out: the script's insert skips it rather than fail, since a failed statement rolls
the whole script back and stops a new release's start. **Since 2026-12-20 update_db warns of it** after
the script (`reportPlatformClientsHeldInAnotherCase`, `jets/update_db/platform_clients.go`), in its log
and as a row of [`reported_event`](#table-reported_event) (`platform_client_not_inserted`), at every base
init until the other client is renamed or deleted; the init that follows inserts the platform client.

**Where the names that clash include a platform client's, the migration's warning says to keep the
platform client**, since 2026-12-20 (`platformClientsToKeep`, `jets/migratedb/migrate.go`): the
platform's own configurations name it, and a base init inserts it again when it is deleted. For
`Any` and `any` the warning ends:

```text
... then rename or delete all but one row of each, keeping the platform client, which
jets_init_db.sql writes at every base init and the platform's own configurations name: keep Any and
rename or delete any; a later migration creates the index once none is left
```

Its `schema_provider_json`, like `client_org_registry`'s and `workspace_registry`'s, is a **global
configuration**: a schema provider merged below each configuration of a run when the run starts
(`applyGlobalConfig`, `jets/compute_pipes/global_config.go`). It is saved through the update
statements `update/client_global_config`, `update/org_global_config` and
`update/workspace_global_config`, which check it first (`normaliseGlobalConfig`,
`jets/datatable/global_config.go`), and the client's and organisations' columns are written by
*Export Client Config* with the rest of their rows. See
[Global configuration settings](/docs/user/concepts/global-configuration/).

## Table `mapping_function_registry`

Is a utility table defining the available mapping function used to cleanse and transform
the input data.

These functions are used in `process_mapping` in column `function_name`.

This table is initialized using an initialization script provided by the Knowledge Engineer
in the Workspace.

## Table `object_type_registry`

Is a utility table defining the object type corresponding to the input file.
This is essentially a mapping of a logical name (`object_type`) to a domain
class (`entity_rdf_type`).

This table is initialized using an initialization script provided by the Knowledge Engineer
in the Workspace.

## Table `object_type_mapping_details`

Is a utility table defining required `data_property` of the corresponding `entity_rdf_type`
of the `object_type`.

This table is used by the UI form configuring `process_input` and the associated
entries in `process_mapping`.

This table is initialized using an initialization script provided by the Knowledge Engineer
in the Workspace.

## Table `source_config`

Defines tables where input files are loaded and associate the table with an `object_type`.

The association between `object_type` and the `table_name` where the data is loaded is
not unique for a `client`.
This is to allow to load data set in different tables for the same `object_type`
for testing or for exploring a data set.

As a consequence a `process_input` row names its source configuration by `table_name`, which is
unique, to associate `table_name` to `object_type` and therefore to the associated canonical rdf type
of the input data. (Until 2026-11-29 this page said `process_input` held this table's `key`; it has
no such column.)

The possible values for `object_type` is defined in the workspace, see `process_input` table below.

**`automated` is deprecated (2026-12-03).** Nothing has read it since the loader became a compute
pipes pipeline (2026-01-21): **`pipeline_config.automated`** decides which pipelines start when a
file arrives (`getPipelineConfig`, `jets/datatable/pipeline_start_with_input_registry.go`). The
*Source Configuration* flow no longer reads or writes it, and an export of a client's configuration
leaves it out (`notExported`, `jets/datatable/wsfile/save_client_config.go`). **The column is
kept, not dropped**: every client's configuration script names it, so dropping it would stop those
scripts loading. A script that names it still loads, and its value is stored and ignored.

Depends on `object_type_definition` (workspace) and `client_registry` tables

## Table `input_loader_status`

One row per load of a file, identified by `file_key`, into the staging table `table_name`: what the
*File Loader Status* screen lists. The *Load Files* flow inserts it as `submitted`, and its insert
starts the loader, the `Jets_Loader` compute pipes run (`startLoader`,
`jets/datatable/pipeline_execution.go`). When the run ends, `StatusUpdate.CoordinateWork`
(`jets/datatable/status_update.go`) records its `status`, `completed` or `failed` as for the run in
`pipeline_execution_status` (below), with `load_count` and `bad_row_count` from the run's
`cpipes_execution_status_details` and the failure's message in `error_message`. A run none of whose
workers finished (its sharding start failed, or its execution timed out with every worker in
progress) has no counts: it is recorded `failed` with its message, and `load_count` and
`bad_row_count` stay empty; until 2026-12-20 its row stayed `submitted`. A file with bad rows
loads as `completed`, and `bad_row_count` counts them. A load registers its file in `input_registry`
whether it completed or failed.

Until release 4.1.26 this page named the table `source_loader_status`, which is not in
`jets_schema.json`, and listed an `errors` status, a partly loaded file. Only the loader utility wrote
that status, and it was removed in release 3.1.0; a load recorded `errors` before then still shows as
it did.

Depends on `source_config` and `source_period` tables and an external `file_key`.

## Table `input_registry`

This table records files loaded to table via the `input_loader_status` and domain entities saved in domain table as the result of rule execution pipelines.

The `source_type` is `file` or `domain_table`.
The `file_key` is populated when `source_type` is `file`.

The purpose is to record the `session_id` for each file load and outputs of pipeline execution.

This table is populated by the file loader and the pipeline execution upon successful execution.

**A deleted session's rows are marked, not deleted** (`deleted_at`, NULL while the registration is
live). `jets/sessionpurge` sets it when the session is deleted, by the retention purge or a user's
*Delete*, and deletes the row only once no run, in `pipeline_execution_status` or its archive, refers
to it by `input_session_id`, `main_input_registry_key` or `merged_input_registry_keys`. The view
**`jetsapi.input_registry_live`** (`jets_init_db.sql`) holds the live rows, with every column but
`deleted_at`:

- **Read the view** for the registrations that exist now: what a screen lists, what a pipeline
  starts from, what a report or a runbook selects as the current inputs. Go code names it through
  `jets/inputregistry.LiveRelation`, which gives the table on a database the migration has not
  reached, where nothing is marked.
- **Read the table** for what a run that already happened read: its input's `schema_provider_json`,
  its source (client, org, object type), whether a file arrived before. The marked rows are what
  keeps those answers after the input's session is deleted.
- **Write the table.** A column added to `input_registry` in `jets_schema.json` is added to the
  view's column list too; `TestInputRegistryLiveColumns` (`jets/update_db`) fails until it is.

**A file's registration has one row per domain key, written once.** `RegisterFileKeys`
(`jets/datatable/register_file_key_action.go`) writes a row for each of the file's
`source_config.domain_keys` as its `object_type` (`jets:hashing_override` is not one) when the file
arrives, and nothing revisits them. A file that arrived before its source configuration's domain keys
were set, or changed, keeps the keys it arrived under, so a pipeline whose `main_object_type` is one
of the configuration's keys does not list it (`main_input_registry_key.tc.json` filters on
`object_type = main_object_type`). Since release 4.1.27:

- **The view `jetsapi.input_registry_domain_key_check`** (`jets_init_db.sql`) lists the live `file`
  registrations, one row per (client, org, table, session), whose domain keys a repair would change:
  those lacking one of the configuration's keys, and those holding a key the configuration no longer
  names on a row no run read. A configuration naming no domain key lists nothing.
- **`datatable.RepairInputRegistryDomainKeys`** (`jets/datatable/input_registry_domain_keys.go`)
  repairs them in one transaction, those of one table or all: it adds a row for each missing key, a
  copy of the registration's row, and deletes the rows of keys no longer configured, unless
  `pipeline_execution_history` names the row as a run's main or merged input, in which case the row
  is kept and named in the result. It starts no pipeline.
- **The flows reach it** as the `insert_rows` target `repair/input_registry_domain_keys`
  (capability `client_config`), one row whose `table_name` limits the repair, or is empty for all.
  *Source Configuration* counts the saved table's rows of the view after a save
  (`domainKeyCheckCountForTable`) and *Load Client Configurations* counts every row after a load
  (`domainKeyCheckCount`); either goes to its `check_domain_keys` page when the count is not 0.

## Table `process_input`

Defines the details of the input data. `source_type` can be `file` (for data coming from `source_config`)
or `domain_table` (for data sourced from the output of a previous rule execution pipeline).

Note that the association between `object_type` to `table_name` is unique when `source_type`
is `domain_table` and is defined in the workspace.
However when the `source_type` is `file` this association is not unique and is defined by the
`source_config` table.

The `entity_rdf_type` is uniquely defined by `object_type`.
This unique mapping is defined in the JetStore workspace (rule file definition).

A row is identified by its **alternate key**, the columns of its unique constraint
`process_input_unique_cstraintv4`: `client`, `object_type`, `source_type`, `table_name`,
`entity_rdf_type` and `lookback_periods`. (Until 2026-11-29 this page named a unique `table_name`
constraint, which the table does not have.) Its `key` is a serial, so the same input has a different
key in each database; see [the client configuration scripts](#the-client-configuration-scripts).

Depends on: `source_config` (for `file`) and `object_type_definition` (workspace) tables

## Table `process_mapping`

Define the configuration for mapping the input data defined in the `process_input` to the canonical
model, the canonical model is specified by `entity_rdf_type` of `process_input`.

The associated `process_input` records is specified by `table_name`.

This table specify clean up functions that must be applied to data loaded from external files.

Depends on `process_input`, `domain_classes` (workspace) and `data_properties` (workspace) tables.

## Table `process_config`

Define the configuration for the rule execution process. Specifically it defines which ruleset or rule sequence
to execute and the rdf type of the exported classes.
Values for `process_name` are defined in the workspace with a one-to-one relationship with ruleset or
rule sequence.

This table is not client specific, it is defined in the workspace the Knowledge Engineer.

Column `state_machine_name` names the state machine a deployment starts for the process: `cpipesSM`,
`cpipesNativeSM` or `reportsSM`. It defaults to `cpipesSM`, and the system-table migration sets that
default on an existing table too (`syncColumnDefaults`, `jets/migratedb`). Before release 4.1.26 the
default was `serverv2SM`, a state machine removed in release 3.1.0. A start whose process names any
other value is refused before the run is written, with an error naming the process and the value, on
a workstation as well as in a deployment.

Column `devmode_code` says what a workstation (the apiserver in dev mode) does when it runs the
process itself, in place of a state machine: `run_cpipes_only` runs the pipeline with the local
test driver, `run_cpipes_reports` runs it and then the process's reports, and `run_reports_only`
runs the reports only. A deployment does not read it. It defaults to `run_cpipes_reports`, and the
system-table migration sets that default on an existing table too. Before release 4.1.26 the
default was `run_server_reports`, a code of the server path removed in release 3.1.0. On a
workstation a start whose process holds any other value, `run_server_only` and
`run_server_reports` included, is refused before the run is written, with an error naming the
process and the value; before, a code of the server path failed the run after it was written, and
any other value marked the run completed having run nothing.

Column `env_json` sets env variables for every run of the process: a JSON object such as
`{"$REPORT_RECIPIENT": "ops@example.com"}`, written in the process's row of the workspace's
`process_config/base__workspace_init_db.sql`. A run's start adds each entry to the run's env, so it
replaces a value the global configuration, the pipeline configuration's main input schema provider or
the schema event set, and the run's date and period variables and `$INFER_BACKEND`. The source
configuration's env entries replace it in turn, and so do the variables the start sets after it, such
as `${TABLE_NAME}` and `$FILE_KEY`. Text that is not a JSON object stops every run of the process at
its start (`while unmarshaling env_json`). It is one of the seven levels a run's settings come from;
[Global configuration settings](/docs/user/concepts/global-configuration/) lists them and which one
wins.

## Table `rule_config`

This table contains the rule configuration settings that are provided at runtime.
These settings complement the similar settings available in the rule file.
The difference between the two reside in the fact that the rule settings defined
in the rule file (part of the workspace) is not Client specific and
cannot be changed once the workspace is published to the production environment.

The settings contained in this table are defined in the production environment and are
Client specific to complement those defined in the workspace.
They do not replace them, they are additive.

This table is specific to `client` and `process_name`.
To avoid defining duplicate rows, an *upsert* technique is used.

Depends on `client_registry` and `process_config` tables.

## Table `pipeline_config`

A pipeline entry, a row made in the *Pipeline Configuration* flow, brings together all the configuration
information required to execute rules:

- The process configuration (`process_config`) via `process_name`
- The main input table (`process_input`) via `main_process_input_key` (specifying `main_table_name`)
- The merged-in tables (`process_input`) via the `merged_process_input_keys`
- The `rule_config` rows are specified via `process_name` and `client`

Depends on `process_config` and `process_input` tables and indirectly on `rule_config` table.

**`max_rete_sessions_saved` is deprecated (2026-12-14): nothing reads it.** How many rule sessions a
rules step saves to the errors table is the pipeline configuration's: the step's
`jetrules_config.max_rete_sessions_saved` (`JetrulesSpec`, `jets/compute_pipes/pipes_model.go`),
counted by the pool worker (`jets/compute_pipes/jetrules_pool_worker.go`). The column's value was
last read by the two rule servers removed in June 2026, which took it from this table. Since
2026-12-14 nothing writes it either: the *Pipeline Configuration* flow, its table and the insert and
update statements no longer name it, a new row takes the column's default, 0, and a client's
configuration export no longer writes it. **The column is kept, not dropped**: every client's
existing configuration script names it, so dropping it would stop those scripts loading. A script
that names it still loads, and its value is stored and ignored.

### The client configuration scripts

*Export Client Config* writes a client's rows of `client_registry`, `client_org_registry`,
`source_config`, `rule_config`, `rule_configv2`, `process_input`, `pipeline_config` and
`process_mapping` to `process_config/<client>_workspace_init_db.sql`
(`ExportClientConfig`, `jets/datatable/wsfile/save_client_config.go`), and `update_db` loads it, as
one statement batch and so one transaction, on the `jets_ide` login. **Since 2026-11-29 the script
names a row of another table by its alternate key, never by its serial key**, so it loads into any
database whatever keys that database has assigned:

- `process_input` is written without its `key` and inserted on its alternate key: a row the database
  has keeps its key and takes the script's other values, a new one takes the next serial, and the
  client's rows the script does not name are deleted. Loading the script twice changes nothing.
- `pipeline_config`'s `main_process_input_key`, `merged_process_input_keys` and
  `injected_process_input_keys` are written as lookups of `process_input` by its alternate key, the
  arrays in their order; the `process_config_key` of `pipeline_config`, `rule_config` and
  `rule_configv2` as a lookup of `process_config` by `process_name`.
- Before each table whose rows hold such lookups, a `DO` block checks that every row they name exists.
  **A script naming a process input or a process the database does not have stops there**, with an
  error naming each one missing, and loads nothing. A script whose pipeline names another client's
  input is refused (below; until 2026-12-19 it loaded once that client's script had).
- **The export refuses a client one of whose rows names a key no row has** (a pipeline naming a
  process input that was deleted, say), naming the row and the key: such a reference has no alternate
  key to be written by. Correct or delete the row, then export again.

A script written before that date carries the keys of the database it was exported from, and still
loads as it always has. It loads correctly only into a database whose serial keys do not collide with
those numbers: on a new installation `jets_init_db.sql` takes keys 1 and 2 for JetStore's own process
inputs, and an input of the script with one of those keys is skipped by `ON CONFLICT DO NOTHING`
without an error. The same happens when two installations' clients hold the same key and both
scripts are loaded on one stack. The next export of the client writes the new form.

**No pipeline configuration may read a process input of another client** (since 2026-12-19): a
`pipeline_config` row whose `main_process_input_key`, `merged_process_input_keys` or
`injected_process_input_keys` names a `process_input` row of another client. The query that finds
them is written once, in `jets/crossclient`, and is used three times:

- **The save refuses one.** The pipeline configuration flow's insert and update, and the process
  input edit that may change an input's client (`update2/process_input`), answer 400 naming the
  pipeline, the role (main, merged or injected) and the input (`refuseCrossClientInputs`,
  `jets/datatable/pipeline_config_inputs.go`).
- **The load refuses one.** `update_db` appends a `DO` block to every script it loads
  (`crossclient.LoadCheck`), in the script's own transaction, so a script that leaves a pipeline reading
  another client's input loads nothing, and the error names each one. That is what a script written
  before 2026-11-29 does when a key it carries is another client's here: its input is skipped as a
  conflict and its pipeline names the other client's. A pipeline that already read another client's
  input before the load, and that the script leaves as it is, does not stop it; one the script writes
  again does. Loading every client stops at the first script refused, as at any other error. A script
  that committed its own transaction (none does) would be committed before the check runs.
- **The apiserver's start reports the ones the database holds**, a warning each in
  [`reported_event`](#table-reported_event) (`pipeline_reads_other_client_input`), and starts.

JetStore's own clients, `Any` and `JetsA`, are clients like any other here: a client's pipeline naming
one of their inputs is the key collision above, not a use of JetStore's loader. To find the rows by
hand:

```sql
SELECT pc.key, pc.client, pc.process_name, r.role, pi.key AS input_key, pi.client AS input_client, pi.table_name
FROM jetsapi.pipeline_config pc
CROSS JOIN LATERAL (SELECT 'main' AS role, pc.main_process_input_key AS k
  UNION ALL SELECT 'merged', unnest(pc.merged_process_input_keys)
  UNION ALL SELECT 'injected', unnest(pc.injected_process_input_keys)) r
JOIN jetsapi.process_input pi ON pi.key = r.k
WHERE pi.client <> pc.client
```

Repair such a row by correcting the pipeline in the *Pipeline Configuration* flow, or by loading an
export of its client written by the release that names inputs by alternate key.

**Since release 4.1.27 the export can write every client at once.** The dialog's *All clients* sends
the client `*` (`wsfile.AllClients`), and `SaveAllClientConfigs` exports each row of `client_registry`
except JetStore's own clients, `Any` and `JetsA` (`platformclient.Names`, in `jets/platformclient`,
the one list `update_db` and the migration read too). `jets_init_db.sql` writes those two, with their
process inputs, and a test keeps the script and the list in step. A client whose
export is refused does not stop the others. The answer is then a 422 naming each client not
exported, with its reason, and the rest are written. A refused export of one client is a 422 too:
until 4.1.27 it was a 200 carrying the error, which the IDE read as success.

`jets_init_db.sql` inserts JetStore's own processes (`Jets_Loader`, `Embed_Input_Parts`) on
`process_name` and its own process inputs (clients `Any` and `JetsA`) on their alternate key, so each
keeps its key from one release to the next (since 2026-11-29; it used to delete and insert them again,
with new keys, at every run).

`source_config`, `client_registry`, `client_org_registry` and `process_mapping` hold no other table's
serial key: a mapping names its source configuration by `table_name`.

**A `pipeline_config` row keeps its key when its client's script is loaded again** (since 2026-11-29;
until then each load deleted the client's pipelines and inserted them again, with new keys). A run
names its pipeline by that key (`pipeline_execution_status.pipeline_config_key`). The table has no
unique columns but its key, and none was added: two pipelines of one client may legitimately differ
only by their description or their source period type. So the script's pipelines are matched with the
client's on every column it writes, the references by their lookups, with `IS NOT DISTINCT FROM`, and
identical rows one for one. A pipeline that matches is left as it is and keeps its key; the client's
pipelines that match none are deleted, and the script's that match none inserted. A pipeline whose
values changed in the script is therefore a new row with a new key, and the old one is deleted. A
script written before that date still deletes the client's pipelines and inserts them again.

**A run whose pipeline no longer exists is resubmitted with the one that replaced it, or refused.** A
run recorded before a load of the old kind, or a run of a pipeline deleted since, names a key no
`pipeline_config` row has. *Resubmit as Pending* (since 2026-12-19) and *Resubmit* (since 2026-12-20)
copy it with the client's pipeline of the run's process whose main process input has the org,
`object_type` and `source_type` of the run's main input (`resolveReplacedPipelines`,
`jets/datatable/session_resubmit.go`), and answer with both keys; when none or several match, they
refuse it naming the run. Before those dates both refused it (`CheckResubmittable`,
`jets/datatable/utils.go`, which still does). The run's start refuses it too
(`pipelineMissing`, `jets/compute_pipes/actions_start_common.go`), naming the run and its session:
start the pipeline again instead. The rules step reads the pipeline's rule configuration by the same
key (`readPipelineRuleConfig`, `jets/compute_pipes/pipe_transformation_jetrules.go`) and fails when
there is no such pipeline, where it used to run without it; the registration of the run's domain
tables names the missing pipeline too.

## Table `pipeline_execution_status`

This table provides the status of a rule execution pipeline.
It specify the arguments passed to the server process.
Entries are created upon process starting and updated with the final status upon
completion of all shards.

The table consist of:

- The pipeline entry (table `pipeline_config`) via `pipeline_config_key` to use,
- The main input registry table (`input_registry`) via `main_input_registry_key`
  (specifying the main input table and it's session id unless overriden by `input_session_id`)
- The merged-in input registry tables (`input_registry`) via the `merged_input_registry_keys`
  (specifying merged-in table names and their session id unless overriden by `input_session_id`)
- `input_session_id` overriding the session id specified in the `input_registry` table
- `session_id` for the output tables specified in the `output_tables` of table `process_config`, and
- status of the pipeline execution.

The columns `client` and `process_name` are informative for display in the user interface,
while `input_session_id` is to override the session id found in the `input_registry`.

Note: to make the server process developer friendly, when the input registry keys
are not provided, the latest `session_id` is taken from `input_registry` unless
overriden by `input_session_id`.
This applies to the case when the server process in not provided with a `pipeline_execution_key`.

The `status` is one of seven values, written as follows:

| `status` | Written by | When |
|---|---|---|
| `pending` | `InsertPipelineExecutionStatus` (`jets/datatable/pipeline_execution.go`) | the run is inserted while the installation's throttling limit is reached; `StartPendingTasks` starts it later |
| `submitted` | `InsertPipelineExecutionStatus`, `StartPendingTasks` | the run's state machine was started; `StartPendingTasks` writes it only to a run still `pending`, so a run its status update recorded while the state machine started keeps that status (since 2026-12-20) |
| `timed_out` | `StartPendingTasks` | a run stayed `submitted` longer than its state machine's timeout, plus ten minutes (the cpipes timeout, or the reports state machine's hour); `last_update` is set to the time-out, as every other status change sets it. Since 2026-12-20 a run whose execution timed out or was stopped is recorded `failed` by the execution end rule, so this is a run whose end was not recorded |
| `failed` | `StatusUpdate.CoordinateWork` (`jets/datatable/status_update.go`), `StartPendingTasks`, the dev-mode run | the state machine reported a failure, its execution timed out or was stopped (the execution end rule, `failure_source` `execution_status`), a shard in `pipeline_execution_details` is `failed` or `interrupted` (stopped by the kill switch), its start failed (written only to a run still `pending`, since 2026-12-20), or a dev-mode command failed |
| `recovered` | `CoordinateWork`, in releases from before July 2024 in practice | a shard was `failed`, and the map that ran it was retried and succeeded; no run is recorded so now (see below) |
| `errors` | `CoordinateWork`, in releases before 3.1.0 in practice | a shard was `errors`, which only the rules server and the loader wrote, both removed in release 3.1.0; no run is recorded so now (see below) |
| `completed` | `CoordinateWork` | otherwise |

`skipped_steps` lists the steps a compute pipes run's starts passed over, in order, separated by
` | `, each as `<step index> <step name> (<step id>): <reason>`. The reason is `empty stage`, a step
whose input stage has no partitions (`StartReducingComputePipes`, after the lost-stage guard), or
`when false`, a step whose `when` is not realised and which `GetComputePipes` passed over, in either
starter; a run whose last steps all have a false `when` lists every one of them. The start appends
each entry when it skips the step (`recordSkippedSteps`, `jets/compute_pipes/step_record.go`), and
on a database without the column it logs a warning and the run goes on. NULL when no step was skipped.

`CoordinateWork` records the run `failed` when the state machine reported a failure or a shard is
`failed` or `interrupted`, and `completed` otherwise. The outputs of a `completed` run are registered
in `input_registry` (`outputsAreUsable`); those of a `failed` run are not.

**A run whose rules raised errors is `completed`**, unless the operator's `on_error` is `fail`, which
fails it. A rule execution error is a row of `process_errors`, and the shard that raised it still
records `completed`. Until release 4.1.26 this
page listed `errors` as the status of a run with a shard recorded `errors`. Only the rules server and
the loader wrote that shard status, and both were removed in release 3.1.0; no compute pipes node has
written it. A run recorded `errors` before then keeps its status and its registered outputs, and shows
and filters as it did (*Completed with Errors*).

**A run with a failed shard is `failed`.** A shard that fails returns its error, so its Lambda or ECS
task fails, and no map of the compute pipes state machine tolerates a failed item or retries one
(`build_cpipes_sm.go`), so the state machine reports a failure; a dev-mode run does the same when the
local driver exits on the node's error. Until release 4.1.26 this page listed `recovered` as the
status of a run that went on to the end with a failed shard. `CoordinateWork` recorded it only on the
success path, which such a run reached while a map whose item failed was retried, and no map has
been since 2024-07-08. A run recorded `recovered` before then keeps its status and its registered
outputs, and shows and filters as it did.

**A run whose shard the kill switch stopped is `failed`.** The kill switch, `kill_switch_min`, stops a
node on a Lambda only, at that many minutes from the start of the node's invocation (see
[Sizing an installation](/docs/install/planning/sizing/#the-compute-pipes-cluster)). The shard records
`interrupted` and its worker returns the error, so the state machine reports a failure; the run's outputs are partial, and
the steps after it do not run. Its `failure_details` carry the error the shard recorded, which
names `kill_switch_min`, and `failure_source` is then `node_error_message`. When another node of the
run failed for another reason, that node's error leads, followed in parentheses by what the state
machine was told.
Until release 4.1.26 this page listed `interrupted` as a run status, which no run reached:
`CoordinateWork` recorded it only for a run that ended on the success path, and the kill switch fails
the worker. The kill switch came after the maps stopped retrying, so no release recorded a run
`interrupted`.

Depend on `pipeline_config` and `input_registry` tables

## Table `pipeline_execution_details`

This table provides the detailed status of a rule execution pipeline for a given shard.
The table consist of:

- `pipeline_config_key` specifying the `pipeline_configuration` that is in use,
- `pipeline_execution_status_key` specifying the `pipeline_execution_status` for the current execution,
- `main_input_session_id` indicates the input session id used for the main input table
- `session_id` for the process output tables (specified in the `process_config` table)
- and a number of metrics per `shard_id`.

The `status` is `in progress` when the shard starts, then `completed`, `failed`, or `interrupted`
when it was stopped by the kill switch (`ProcessFilesAndReportStatus`,
`jets/compute_pipes/actions_process_file.go`), with the kill switch's error in `error_message`. An
`interrupted` shard's worker fails all the same, and its run is `failed`. A shard that fails before
it processes any file is inserted and set to `failed` at once, with its error in `error_message` and
every count zero (`RegisterNodeError`), on the Go and the Python compute pipes nodes alike. Rows
written by the rules server or the loader, before release 3.1.0, may be `errors`: a session got a rule
execution error, or a file was partly loaded. `CoordinateWork` reads it as `completed` since release
4.1.26.

Each row names its step twice. `cpipes_step_index` is the step's position in the pipeline's list of
steps (`conditional_pipes_config`, or the deprecated `reducing_pipes_config`), the sharding step being
0; the starters carry it to the nodes as `common_runtime_args.step_index`, and the node writes it with
a statement of its own right after the row's insert (`recordStepIndex`, and `record_step_index` on the
Python node), so a database without the column loses only the index. It is NULL on rows written
before it, and, before release 4.1.26, on the Python node's rows.
`cpipes_step_id` is what the step reads: the `read_step_id` of its main input channel, `reducing00`
for the sharding step, or, for a step reading the stage by `file_key` (a merge step among them), its
input channel's name (`RecordedStepId`). `process_errors.cpipes_step_id` carries the same value, so the
two still join. Two steps reading the same stage share a step id; the index tells them apart. **Both
are written when the row is inserted, `in progress`, since release 4.1.26**
(`InsertPipelineExecutionStatus`, `jets/compute_pipes/actions_process_file.go`), so a worker that
never reaches its status update still names its step; until then both were written with the status,
and such a worker's row had an empty step id and no index.

**`errors_count` is the number of errors the shard's operators met on their records**, since release
4.1.32, whether a `process_errors` row was written for them or not. An operator writes a row for its
first `max_error_count` errors only, counted per operator, or per pool worker for `jetrules`, and logs
that it stopped; the count goes on. It is summed over the step's operators and their workers, and each
error is counted as it is met, so a shard that fails keeps the errors met before
(`RowErrorCounts`, `jets/compute_pipes/row_error_counts.go`). The operators are `map_record`,
`jetrules`, `render` and the inference operators (a failed record and a provenance report each count),
and a site operator, one for each `ReportError` it calls. So a site operator that stops calling
`ReportError` at its own limit makes the count a lower bound.
- `0`: the step has such an operator, and it met no error.
- NULL: no operator of the step reports errors, the shard failed before it processed any file, or the
  row was written before the column. A site operator that names no error channel counts only once it
  reports an error. The Python node does not write the count.

**`rejected_records_count` is the number of records the shard's rules rejected**, by typing them
`jets:Rejected`, since release 4.1.32 (see
[Refuse one record](/docs/developer/engine/rule-engine/reject-a-record/)). Each is counted once per
rule session, however many output channels would have taken it, and it is one of the errors of
`errors_count` too. It is `0` when the rules rejected none, and NULL when the step runs no rules, when
`errors_count` is NULL, and on the Python node's rows.

**`error_code_counts` is those errors by error code**, the ones with no `process_errors` row included
(`RecordErrorCodeCounts`, `jets/compute_pipes/row_error_codes.go`). It is a JSON object:

- **`errors`**, the number of errors, as in `errors_count`;
- **`codes`**, from a code to its count. The code is the one the error's `process_errors` row has, or
  would have had, under [the error code catalogue](#table-error_code_catalogue): the node reads the
  catalogue when it starts, and matches each error's message and operator type as a reader of
  `process_errors` does, the longest matching prefix first. It holds codes only, never a message;
- **`catalogue`**, a fingerprint of the catalogue the codes were given under;
- **`partial`**, `true` when some errors are not in `codes`: the node runs a site operator, which
  applies `max_error_count` itself, or it met more than 256 distinct codes.

It is `{"errors": 0}` on a node that met no error, whether or not its step has an operator that
reports them, and NULL when the errors were not counted by code: on the Python node's rows, on rows
written before the column, or when the node could not read the catalogue. A node whose operators
report errors and that cannot write it logs it and does not fail.

**The errors of a code in a run are known only when every worker of the run is `completed` with a
count that is not partial, under one catalogue**, the one the reader uses. A `process_errors` row does
not name its worker, so one worker without a count leaves the whole run without totals, and the stored
rows are then a lower bound (`errorcode.SumTotals`). A row a pipeline writes to `process_errors` by
another way than an operator's error channel is in no count.

The counts are written by statements of their own after the row's status, so a database without
the columns loses only the counts. `cpipes_execution_status_details.total_errors_count` and
`total_rejected_records_count` are their sums over the step's nodes, NULL when none has a count.

**`cpipes_execution_status_details` has a row per step, the index and the step id together, since
release 4.1.26** (`insertCpipesStatusDetails`, `jets/datatable/status_update.go`): the status update
groups the run's finished worker rows by both, and inserts the rows in step order, so their keys
follow the steps. Until then it grouped by `cpipes_step_id` alone, and two steps reading the same
stage were one row, their nodes and counts summed. Worker rows with no index, written before it, still
group by the step id alone, and so does a database whose `update_db` has not added the column. **The
row carries the step index too, in its own `cpipes_step_index`, since release 4.1.26**, NULL for a step
whose worker rows carry none; *CPIPES Execution Details* shows it as *Step Index*. A database whose
`update_db` has added the worker rows' column and not this one writes the rows grouped by both,
without the index; before that column, two rows of steps reading the same stage carried the same
`cpipes_step_id`, told apart only by their order.

Depend on `pipeline_config`, `pipeline_execution_status`

## Table `pipeline_execution_channel_details`

One row per edge of a worker's compute graph: the channel it read (`input_channel`) and the output it
wrote, so a run's data flow can be read back (`AggregateChannelResults`,
`jets/compute_pipes/compute_pipes_results.go`). `output_type` says how to read the output's columns:

| `output_type` | `output_channel` | `output_channel_spec` |
|---|---|---|
| `db_table` | the output table's `key` | the output table's `channel_spec_name`, which the run's start requires. It may be the same string as the key, and usually is. |
| `jets_partition` | the `output_channel`'s `name` | the `output_channel`'s `channel_spec_name`. The run's start refuses a name equal to it (`validateOutputChConfig`, `jets/compute_pipes/actions_start_common.go`), so the two always differ. |
| `output_file` | the output file's `key` | empty: a merged file names no channel spec. |

So the two columns are the edge and the shape of what crosses it, and neither stands for the other;
before 2026-12-20 the schema's description said they always differ, which holds for `jets_partition`
only.

Depend on `pipeline_execution_details`

## Table `session_registry`

This table is to register session id that are used by jetstore to ensure a session id is not used more than once.

The sessions are registered when the execution is successful.

## Table `reported_event`

What a JetStore component found wrong and would otherwise have said only in its log, one row per
event (`jets/reportedevent`, since 2026-12-14). A component that reports an event still logs it; the
row is for the agent layer, and for anyone who queries the database rather than a log group.

- **`severity`** is `error` or `warning`. An **error** failed the step, but nothing else in the
  database shows it, because the run's status was recorded before the step failed: a status update
  whose output registration `input_registry` refused leaves its run `completed`. A **warning** is
  one the component went on past, because failing the pipeline for it would be worse.
- **`source`** is the component (`status_update`, `migratedb`, `update_db`, `apiserver`, `rotate_secret`), **`event_code`** what happened, as a
  stable code. A new kind of event adds a code to `jets/reportedevent`; the codes in use:

| `event_code` | Severity | Source | What it means |
|---|---|---|---|
| `output_registration_failed` | error | `status_update` | An output of the run (a domain table of its process, or its db_table) was not registered, so the pipelines that read it did not start. |
| `pipeline_coordinator_update_failed` | error | `status_update` | The run's request's coordinator map was not updated, so a pipeline waiting on it may not start. |
| `run_manifest_not_written` | warning | `status_update` | A completed run has no [run manifest](/docs/developer/compute-pipes/run-manifest/). |
| `run_input_summary_not_written` | warning | `status_update` | The run's main input count and span, shown on Pipeline Status, were not written. |
| `pending_tasks_not_started` | warning | `status_update`, `apiserver` | The pipelines waiting as `pending` were not started by this status update, the apiserver's hourly start, or its start when the pipeline hold was released (`details.trigger`); the next one tries again. |
| `check_constraint_not_valid` | warning | `migratedb` | A system table's CHECK constraint is `NOT VALID` because rows violate it (above); reported by every migration until none does. |
| `unique_index_not_created` | warning | `migratedb` | A system table's unique index was not created because rows hold the same value of it, such as two clients differing only in letter case (see [`client_registry`](#table-client_registry)); `details.clashes` names the rows' values. Reported by every migration until none does, and that migration creates it. |
| `platform_client_not_inserted` | warning | `update_db` | A platform client of `jets_init_db.sql` (`Any`, `JetsA`) was not inserted by the base init, because a client holds its name in another letter case and the unique index on `lower(client)` refuses a second (see [`client_registry`](#table-client_registry)); `details` names the platform client (`client`), the clients holding its name (`held_by`) and the index. Reported by every base init until none does (since 2026-12-20). |
| `secret_rotation_failed` | error | `apiserver` | The secrets rotated and an apiserver task did not reload them: the API secret, the database connection, the restricted logins or the encryption key. It tries again every hour, and within a minute of the database refusing a new connection, and reports each failure, until it reloads them. |
| `session_deletions_failed` | error | `apiserver` | A run of the user deletions stopped before it finished; the sessions it did not reach stay queued in `session_deletion`. |
| `workspace_status_not_written` | error | `apiserver` | A workspace compile or client configuration load finished after its request was answered, and its status was not written to `workspace_registry`, which still reads in progress. |
| `secret_rotation_step_failed` | error | `rotate_secret` | A step of a secret's rotation failed in the secret rotation Lambda, so the secret did not rotate; Secrets Manager tries again. Since 2026-12-17 the failure is also a failed job, `rotate_secret` (`datatable.RecordJobFailure`), and the row carries that job's `session_id`. `details` names the secret's role (`database`, `api`, `admin_password`, `encryption_key`) and name, the step (`createSecret`, `setSecret`, `testSecret`, `finishSecret`), the version, the error, and `revert`: for a failed test of the database secret whether its password was restored (`restored`), had never been changed (`nothing_to_revert`) or could not be restored (`failed`, with `revert_error`), otherwise `not_attempted`. No secret value is written. See [Rotate secrets](/docs/install/how-to/rotate-secrets/#when-a-rotation-fails). |
| `startup_step_failed` | warning | `apiserver` | A step of the apiserver's start it went on past (`details.step`): stashing the workspace files, registering the active workspace, syncing the overrides from the database, sweeping the work a stopped apiserver left running, or checking the pipeline configurations for another client's input (`cross_client_pipelines`). |
| `pipeline_reads_other_client_input` | warning | `apiserver` | At the apiserver's start, one per input: a pipeline configuration reads a process input of another client ([above](#the-client-configuration-scripts)). `client` is the pipeline's; `details` names the pipeline (`pipeline_config_key`, `process_name`), the role (`input_role`: main, merged or injected) and the input (`process_input_key`, `input_client`, `input_org`, `input_object_type`, `input_table_name`, `input_source_type`). Reported at every start until the row is corrected (since 2026-12-19). |

- **`client`**, **`session_id`** and **`pipeline_execution_status_key`** name the run, where there is
  one; a migration's and the apiserver's events have none, and the secret rotation's carry the session
  of the failed job it also records, with no client. **`message`** is the sentence the log carries, and
  **`details`** the particulars as a JSON object (the table, the constraint, the count).

Shadow triage reads a run's errors, not its warnings, at the locus **run_error_reported** (see
[Incidents](/docs/user/screens/incidents/#an-error-reported-for-a-run-that-completed)), so a
run that reports one raises an incident. **An event with no session raises none**: triage reads a
session's events, so a migration's and the apiserver's events are read by a query, not by the agent
layer. A component whose failure the agent layer must see records it as a failed job as well
(`datatable.RecordJobFailure`), as the secret rotation Lambda does since 2026-12-17: the job raises an
incident at *Job failed*, and its event, under the job's session, raises no second one, because a
job's session is read at that locus only. A session's events are deleted with it. A write that does not land (a database not yet
migrated) is logged, and never fails the step that reports it. To see what was reported lately:

```sql
SELECT created_at, severity, source, event_code, client, session_id, message
FROM jetsapi.reported_event WHERE created_at > now() - interval '7 days' ORDER BY created_at DESC
```

## Table `error_code_catalogue`

A workspace's error codes. Every row of `process_errors` gets a short code when it is read
(`jets/errorcode`), and nothing is stored on the row: the operator's fixed prefix is stripped
(`jets:exception caught: ` for a rule exception, `map_record: ` for `map_record`), and the code is
that of the entry whose `match_prefix` reaches furthest into what is left. A message no entry
matches reads `<operator>: uncatalogued`.

**JetStore's own messages need no row.** The jetrules worker's messages, the rule engine's
exceptions, and the per-record forms of `map_record`, `render` and the inference operators have
fixed codes, `errorcode.Fixed`. **The rows are the workspace's**, in its
`process_config/base__workspace_init_db.sql`, which fills this table as it fills
`process_config` and the other configuration tables: a `DELETE` then an `INSERT`, one row per
distinct message head its rules raise (`source = 'rules'`, the head being the literal before
`+ ?value`), or per configured map expression message (`source = 'pipeline_config'`).

- **`kind`** is `error`, or `debug` for a raise a workspace makes only while debugging, which is
  counted and never reported.
- **`report_threshold`** counts the stored rows of the code in one run. It is a lower bound: an
  operator instance stops storing rows at its `max_error_count`, 20 by default. The errors met are
  counted by code in `pipeline_execution_details.error_code_counts`, and **no threshold is compared
  with that count**. Null takes the
  workspace default row's threshold, else 1.
- **The workspace default row** has `operator_type = '*'` and an empty `match_prefix`; it matches no
  message and sets the default threshold.
- **A fixed code's threshold or kind** is overridden by a row with `source = 'jetstore'` and the
  fixed entry's `operator_type` and `match_prefix`. A fixed code reports at 1 otherwise, and so does
  an uncatalogued message.
- **A null `process_errors.operator_type`**, which an error channel declared before the column
  existed writes, is read from the message's fixed prefix where it has one, else every operator's
  entries are tried.

The key is (`operator_type`, `match_prefix`). Each workspace compile compares the rules' raises with
the rows; see [Compiling a workspace](/docs/developer/workspace/compiling/).

**Shadow triage reads the codes, per run.** Its per-record failures locus counts a run's rows by
code (`jets/agentic/triage`, `ReadErrorCodes`), reports the codes whose stored rows reach their
threshold, raises one incident per reporting code, and stores each code's verdict for the run in
`jetsapi.run_finding`, from which a run condition is read (`jets/agentic/runcondition`). The code's
errors in the run, where they are known, are stored beside its stored rows, in `total_errors`, and no
verdict is read from them. That table
is installed with the agentic tables and deleted from with the session. A database without this
catalogue reads as an empty catalogue, and the run's log says so once.

Depend on `process_errors`

## See also

- [Add a system table](/docs/developer/how-to/add-a-system-table/).
