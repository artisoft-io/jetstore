---
title: Rotate secrets
description: The secrets a JetStore stack holds, how their rotation is scheduled, how to rotate one now, and how a rotation reaches the running apiserver and Lambdas.
kind: how-to
sidebar:
  order: 6
---

This guide is written from the code it describes, not from a run in an account: the secrets and their
schedules in `cdk/jetstore_one` (`BuildSecrets` and `AddSecretRotationSchedules` in
`stack/build_secrets.go`, the database secret in `NewJetstoreOneStack`, `jetstore_one.go`), the
rotation Lambda (`cdk/jetstore_one/lambdas/rotate_secret/`), and what reads a rotation:
`SecretsRotated` (`jets/apiserver/secrets_rotated.go`) and its callers in `jets/apiserver/server.go`
and `jets/apiserver/api_users.go`, and the Lambdas' connection helper
(`cdk/jetstore_one/lambdas/dbc/db_connection.go`).

## The secrets

The stack creates four secrets in Secrets Manager, with generated names. The apiserver and the Lambdas are
given a secret's **name** in their environment and read the value themselves; the scheduled detection
task is given the database secret's value, as `JETS_DSN_JSON_VALUE`, when it starts
(`stack/build_agentic_detect.go`).

| Secret (construct id) | Holds | Environment variable | Rotation's effect |
|---|---|---|---|
| `rdsSecret` | the database's `postgres` user, as JSON: host, port, user name, password | `JETS_DSN_SECRET` | `ALTER USER ... PASSWORD` in the database, with the password's SCRAM-SHA-256 verifier rather than the password (see below), unless the new value already logs in, then a test connection with the new value; if the test fails after the password changed, the old password is put back |
| `apiSecret` | the key that signs and checks sign-in tokens (15 characters) | `AWS_API_SECRET` | none in the database |
| `adminPwdSecret` | the password of the administrator, `JETS_ADMIN_EMAIL` (15 characters) | `AWS_JETS_ADMIN_PWD_SECRET` | the administrator's password hash in `jetsapi.users` is replaced |
| `encryptionKeySecret` | the key that encrypts users' git tokens (32 characters, no punctuation) | `JETS_ENCRYPTION_KEY_SECRET` | every git token in `jetsapi.users` is decrypted with the old key and encrypted with the new one; one that cannot be decrypted is skipped and logged |

To find their names:

```bash
aws secretsmanager list-secrets --query 'SecretList[].[Name,Description,RotationEnabled]' --output table
```

Their descriptions are *API secret used for jwt token encryption*, *JetStore UI admin password* and
*JetStore Encryption Key*; the database secret is the one CDK generates for the cluster. After a
rotation, read the administrator's new password from `adminPwdSecret`.

**The restricted database logins are not among them.** Their passwords are generated once per
database and kept in `jetsapi.restricted_login` (`jets/dblogin/dblogin.go`); no rotation changes
them.

## How rotation is scheduled

`AddSecretRotationSchedules` puts all four secrets on one schedule, run by one Lambda,
`SecretRotationLambda`:

- **Every `JETS_SECRETS_ROTATION_DAYS` days**, default 30. A value that is not a number falls back to
  30, and synth prints the schedule it used (*Using secret rotation schedule of ... days*). Changing it
  takes a deploy.
- **Not on deploy**: `RotateImmediatelyOnUpdate` is false, so creating or updating a schedule does not
  rotate.

The Lambda runs Secrets Manager's four steps. `createSecret` stores a new random value as
`AWSPENDING`, or keeps the one a failed rotation left there; `setSecret` applies it in the database,
as the table above says; `testSecret` logs in with a pending database secret and runs `SELECT NOW()`;
`finishSecret` makes the new value `AWSCURRENT` and records the rotation in `jetsapi.secret_rotation`
(`recordSecretRotation`). That last row is how the running processes find out.

**The database log never holds the database password.** Since 2026-12-19 the Lambda computes the
password's SCRAM-SHA-256 verifier and sends that in the `ALTER USER` statement, both in `setSecret`
and when it puts the old password back; PostgreSQL stores it as it is, and a login with the password
checks against it. So a parameter group that sets `log_statement` to `ddl` or `all`, or the error log,
which records a failing statement under the default `log_min_error_statement`, records the verifier,
which cannot be used to log in. Before, the statement carried the password itself. The stack's own
parameter group sets only `rds.force_ssl`, so `log_statement` is Aurora's default, `none`, unless
someone has changed it. A password that is not ASCII is refused rather than sent (PostgreSQL
normalises such a password before deriving the verifier); the passwords Secrets Manager generates for
the stack are ASCII.

**When `testSecret` fails for the database secret**, the Lambda logs in with the pending value. If it
logs in, `setSecret` changed the password, and the Lambda puts the `AWSCURRENT` value's password back.
If it does not, the password was never changed and there is nothing to put back; the log says so.

## Rotate a secret now

```bash
aws secretsmanager rotate-secret --secret-id <secret name>
```

Then watch the Lambda's log group, `SecretRotationLambdaLogGroup` in the stack: each step logs
*RotateSecret Lambda Called for secret ... at step ...*, and an error names its step. Rotate one
secret at a time, and wait for `finishSecret` before the next.

## When a rotation fails

A failed step is written to the Lambda's log and, since 2026-12-17, to the database twice, for any of
the four secrets and at any step, once per failed attempt:

- **as a failed job**, `rotate_secret`, with no client: one row on Home's *Pipelines Status* at status
  *failed*, under a session of its own, whose failure details name the secret's role and name, the step,
  the version, the error and, for the database secret's test, how the revert ended. Shadow triage reads
  it as it reads any job's failure, and raises an incident at
  [*Job failed*](/docs/user/screens/incidents/#a-jobs-failure): a rotation that keeps failing is one
  incident, which stays open until someone gives it a verdict.
- **as a row of [`jetsapi.reported_event`](/docs/developer/workspace/system-tables/#table-reported_event)**,
  source `rotate_secret`, code `secret_rotation_step_failed`, with the same particulars as JSON, under
  the failed job's session. Triage reads only *Job failed* on a job's session, so the row raises no
  second incident; it is there for a query, and it is deleted with the session.

No secret value is written to either. Both are written with the database secret's current value, or
its pending one when the database secret is the one rotating; when neither logs in, the log is the
only record. The step still fails, so Secrets Manager records the failure:

```sql
SELECT created_at, session_id, message, details->>'step' AS step, details->>'revert' AS revert
FROM jetsapi.reported_event WHERE source = 'rotate_secret' ORDER BY created_at DESC
```

The stack's `SecretRotationLambdaErrors` alarm fires on the same failures, and on a timeout, which
leaves no row. **A rotation that fails before the Lambda runs**, because Secrets Manager could not
invoke it, leaves neither a row nor an `Errors` datapoint; since 2026-12-17 the stack's
`secretRotationFailed` EventBridge rule sends Secrets Manager's `RotationFailed` events to the alarm
topic, when `JETS_SNS_ALARM_TOPIC_ARN` is set and the account has a CloudTrail trail logging; since
2026-12-19, only those for the stack's own four secrets. See
[Stack components](/docs/install/reference/stack-components/#operations).

**A failed rotation leaves its `AWSPENDING` version**, and Secrets Manager reattempts that version
at the next scheduled rotation, or at once with `rotate-secret`. Nothing needs cleaning up by hand:
`createSecret` keeps the pending value, and `setSecret` applies it if it does not already log in.

**From 2026-06-10 to 2026-12-17 the database secret could not rotate.** When JetStore moved to pgx v5,
`pgxpool.Connect`, which logs in, became `pgxpool.New`, which does not. So `setSecret`'s check that
the pending value already logs in opened a connection pool and never connected, it always passed, and the
password was never changed; `testSecret` then failed to log in, and the revert, which logged in with the
`AWSPREVIOUS` value, failed too. The database kept its `AWSCURRENT` password, so nothing else broke.
On a stack deployed between those dates the database secret may have an `AWSPENDING` version from the
first failed attempt; once the fixed Lambda is deployed, the next rotation applies it.

## How a rotation reaches the running processes

**The apiserver** keeps the database connection, the token-signing key and the encryption key in
memory. `SecretsRotated` reloads them: it reads the current API secret and encryption key, opens a
new database pool from the database secret and logs in with it, and only then closes the old one,
then reopens the restricted logins' pools, which copy its connection settings. A new pool that does
not log in is refused and the old one kept, and the reload is reported as failed; until 2026-12-17 it
was swapped in, because the pool was opened with `pgxpool.New`, which does not log in, and the old
pool was closed. It runs:

- **within the hour**, from the background task `listenAndServe` starts, which reads
  `MAX(last_update)` from `jetsapi.secret_rotation` every hour and calls `SecretsRotated` when it is
  later than the last one seen. The task does not run in dev mode.
- **when a query fails with *no pg_hba.conf entry for host***: `GetLastSecretRotation` regenerates
  the certificate and reopens the pool with the database secret's current value, read then (the
  connection string the apiserver started with when it has no `JETS_DSN_SECRET`). Until 2026-12-19 it
  reopened with the value read at start-up, which after a rotation of the database secret carries the
  old password, so the reopening could not log in.
- **at once, when the database refuses a new connection's password** (since 2026-12-24): the pool
  signals the refusal (`jets/apiserver/refused_login.go`) and the same check as the hourly one runs, at
  most once a minute, so a rotation that is not finished yet is found a minute later. It does not run in
  dev mode or without `JETS_DSN_SECRET`.
- **at once, when a sign-in meets a rotated database password**: `Login` (`api_users.go`) reloads
  the secrets when reading the user fails with *password authentication failed*, and tries again.

So, after a rotation:

- **Database secret**: connections already open stay open. The first request that needs a new one
  fails, and the apiserver then reloads the secret, so a request fails for a few seconds, or for about
  a minute when it meets the rotation before it is finished. Until 2026-12-24 such requests failed until
  the next hourly check or the next sign-in. On a hub and on a spoke, the ingestion and the publisher
  use the new pool from their next query; until 2026-12-24 they kept the closed one, and **sent and
  stored nothing after a rotation until the apiserver restarted**.
- **API secret**: tokens signed with the old key stop validating when the apiserver reloads, so
  signed-in users must sign in again.
- **Encryption key**: a git token that fails to decrypt makes the apiserver re-read the key and try
  again (`DecryptGitToken`, `jets/user/git_profile.go`), so git operations recover without waiting.
- **Administrator password**: nothing to reload; the new password is in the database.

**The Lambdas** that open the database through `NewDbConnection` (`lambdas/dbc/db_connection.go`:
status update, run reports, register key, the cpipes starters and nodes, the API gateway Lambda)
check `jetsapi.secret_rotation` at most every five minutes, and reopen their connection when it shows
a later rotation or the check fails with *password authentication failed*. The new connection logs in
before the old one is closed; one that does not is refused, the old one kept, and the call fails.

**Tasks that start after a rotation** (a compute pipes or run-reports task, the scheduled detection
task) read the current value when they start.

## Check

- `SELECT secret, last_update FROM jetsapi.secret_rotation` names the rotated secret with the time of
  its `finishSecret`. The `secret` column is closed to the [Query Tool](/docs/user/screens/query-tool/);
  read `last_update` there, or the whole row as the database's own user.
- The UI container's log (`UiContainerLogGroup`) shows
  *Secrets have rotated, refreshed cached values in ui container* after the reload, and
  *Warning: while SecretsRotated: ...* if it failed.
- Sign in, then run the checks in [Verify a deployment](/docs/install/how-to/verify-a-deployment/).

## See also

- [Environment variables](/docs/install/reference/environment-variables/): including the rotation schedule and the admin email the rotation Lambda reads.
