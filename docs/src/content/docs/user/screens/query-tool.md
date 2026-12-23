---
title: Query Tool
description: The Query Tool screen, which runs an SQL statement you write against JetStore's database and shows its rows, or what the database said; its two buttons and their limits.
kind: reference
---

The *Query Tool* runs an SQL statement against JetStore's PostgreSQL database and shows the result.
It reads any table, a client's data tables and JetStore's own, and with *Submit DDL* it runs
statements that change them. Use it to answer a question no screen answers.

**Capability:** `workspace_ide`, for the entry in the top bar and for both buttons; the server
checks it again. **Statements run with your authority, and nothing stops a statement that changes
or deletes data.** There is no undo.

**Reached from** *Query Tool* in the top bar.

![The Query Tool with a query on cintel:Patient_Profile, selecting each member's id, first name, gender, model name and session, ordered by member, and its result: one row per member, M007, M008, then M021 onward, each written by the template model under one session.](../../../../assets/screenshots/user/screens/query-tool/query-result.png)

| Control | What it does |
|---|---|
| **Query** | The statement to run. It may span several lines. |
| **Submit Query** | Runs one statement and shows the rows it returns, with its own columns, under *Query Result*: every row, on one page, so put a `LIMIT` on a query that could return many. For a query: `SELECT`, or a statement with `RETURNING`. It is cancelled after 110 seconds. |
| **Submit DDL** | Runs the statement, or several separated by `;`, and shows only what the database replied, such as `CREATE TABLE` or `INSERT 0 5`: no rows. It has no time limit, so use it for a long statement, such as an export. |

![The Query Result after Submit DDL on the same query: one line, SELECT 22, the number of rows and nothing else.](../../../../assets/screenshots/user/screens/query-tool/ddl-result.png)

A few things to know when writing a statement:

- **Quote names that contain a colon**, which is most of them: `"cintel:Patient_Profile"`,
  `"hc:Member_ID"`. A staging table's name has one too: `"CI_D1_hc:Eligibility"`. JetStore's own
  tables are in the `jetsapi` schema: `jetsapi.pipeline_execution_status`.
- **Filter by session.** Every row a pipeline or a load wrote carries `session_id`; the sessions are
  on Home's tabs.
- **The result shows one value per cell**, as text. A date is shown in UTC. An array is shown as
  PostgreSQL writes it: `{a,b}`.
- **An error is shown in the banner** at the top, as the database reported it.
- **What a statement may change.** It runs as the database login `jets_ide`, which reads and changes
  every table except JetStore's security tables (`jetsapi.users`, `roles`, `role_capability`,
  `secret_rotation`): those it may only read, without their password and token columns. It may drop,
  alter or index a table it created, but not one the pipelines or the loader created, which it may
  still empty with `TRUNCATE`. To drop a staging table, use *Drop Staging Table* in the
  [Source Configuration](/docs/user/screens/flows/source-configuration/) or
  [Load Files](/docs/user/screens/flows/load-files/) flow.
- **What a statement may not create.** Where the installation's database has the code guard on (its
  administrator can tell), it may not create or change a function, procedure, trigger,
  policy, rule or operator, nor turn on row-level security, and a default, check, index expression
  or view may not call a function that runs SQL or changes more than its row, such as
  `aws_s3.query_export_to_s3`, `query_to_xml` or `set_config`. Such code would run as whoever reads
  the table, JetStore itself included. The banner then says *not allowed*, naming the statement or
  the function. A call to `aws_s3.query_export_to_s3` in the statement itself still works. The
  [Developer's Guide](/docs/developer/workspace/system-tables/#the-code-jets_ide-may-not-create)
  has the full list.

The result comes in the order your statement gives it, with no column marked as sorted. Press a
column heading to sort the result by that column, and press it again to reverse the order: a
numeric column sorts by value, and empty values go last. Submitting the statement again keeps the
column you sorted on.

The tables that hold a client's data are described by the workspace's data model; JetStore's own
tables are listed in the Developer's Guide, under
[System tables](/docs/developer/workspace/system-tables/).

## See also

- [Query the data](/docs/user/how-to/query-the-data/)
