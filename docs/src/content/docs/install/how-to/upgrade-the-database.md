---
title: Upgrade the database
description: How the stack declares the Aurora engine version and follows Aurora's own minor upgrades, how to upgrade the engine on purpose, how to choose the maintenance window, and how to move the cluster to a new Aurora serverless platform version.
kind: how-to
sidebar:
  order: 15
---

This guide is written from the code it describes, `NewJetstoreOneStack` and `main` in
`cdk/jetstore_one/jetstore_one.go` and `ResolveDbVersion` and `LookupDbEngineVersion` in
`cdk/jetstore_one/stack/db_version.go`, from the script `cdk/jetstore_one/scripts/upgrade_db_platform.sh`,
and from AWS's Aurora documentation as read on 2026-12-11. On 2026-12-11 a stack's synth read a cluster
on 15.17 and declared 15.17, and the same cluster was moved from platform version 2 to 4 with the
commands in *The platform version* below; the script itself has been tested only against a stand-in
for the `aws` CLI.

The database is an Aurora PostgreSQL Serverless v2 cluster with one writer instance. Two things about
it change over time, and they are managed differently:

| | What it is | Who changes it |
|---|---|---|
| **The engine version** | PostgreSQL's version, such as 15.17 | the stack, from `JETS_DB_VERSION`; and Aurora, which upgrades the minor version on its own |
| **The platform version** | the Aurora serverless hardware and software generation the cluster runs on | Aurora only: a new cluster starts on the latest; an existing one moves when its maintenance is applied or it restarts. The stack has no setting for it |

## The engine version

### What the stack declares

`JETS_DB_VERSION` is a **minimum**, written `major.minor` (`15.10`, `15.17`, `16.4`), default `15.10`.
When the stack is synthesised it reads the deployed cluster's engine version (`rds:DescribeDBClusters`
on the cluster `jetstoreDb`, with `JETS_STACK_SUFFIX` appended) and declares the higher of the two.
The synth log says which:

```
Database cluster jetstoreDb runs engine version 15.17
Note: the database cluster runs engine version 15.17, above JETS_DB_VERSION 15.10: declaring 15.17, since a cluster cannot be taken to a lower version
Database engine version declared: 15.17
```

**Why.** The cluster has automatic minor version upgrades on (`AutoMinorVersionUpgrade`), and Aurora
also upgrades a minor version that reaches its end of support. Either moves the cluster past the
version the stack last deployed, and CloudFormation refuses to take a cluster to a lower version, so a
stack that declared `JETS_DB_VERSION` as it stood failed to deploy until the variable was raised. The
stack now follows the cluster instead, and the minor upgrades can stay on: they carry Aurora's
security fixes.

**When the cluster cannot be read**, the synth warns and declares `JETS_DB_VERSION`, as it did before
it read the cluster:

```
Warning: could not read the engine version of database cluster jetstoreDb, declaring JETS_DB_VERSION: ...
```

That happens when the identity running the synth has no `rds:DescribeDBClusters` permission. The role
a GitHub workflow deploys with has it from this release on; re-deploy the bootstrap stack to add it
(see [Bootstrap an account](/docs/install/how-to/bootstrap-an-account/)). If the cluster has moved
ahead, the deploy then fails with CloudFormation's downgrade error, and raising `JETS_DB_VERSION` to
the cluster's version is the fix.

On a first deployment there is no cluster yet; the log says so, and the cluster is created at
`JETS_DB_VERSION`.

### Upgrading the engine on purpose

Raise `JETS_DB_VERSION` and deploy. A higher minor version is an in-place upgrade; a higher major
version (15 to 16) is a major upgrade, which the writer allows (`AllowMajorVersionUpgrade`). Aurora
never starts a major upgrade on its own while the major version is supported.

**A major upgrade is a change to plan and test, not a setting.** The cluster's parameter group
(`rds.force_ssl=1`) is per major version, so the stack replaces it; the database restarts; and
JetStore's database code should be tried against the new version on a non-production stack first.
Check the version on the [Aurora PostgreSQL release calendar](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraPostgreSQLReleaseNotes/aurorapostgresql-release-calendar.html):
as read on 2026-12-11, standard support for Aurora PostgreSQL 14 ends on 2027-02-28 and for 15 on
2028-02-29, after which a cluster still on that major version is enrolled in RDS Extended Support,
which is charged.

### Seeing what a cluster runs

```bash
aws rds describe-db-clusters --query 'DBClusters[].[DBClusterIdentifier,EngineVersion,ServerlessV2PlatformVersion]' --output table
```

## The maintenance window

Aurora applies minor version upgrades, and the platform upgrades below when they are scheduled for
the next window, in the cluster's weekly maintenance window. Set it with
`JETS_DB_MAINTENANCE_WINDOW`, in UTC, as `ddd:hh24:mi-ddd:hh24:mi`, at least 30 minutes:

```bash
export JETS_DB_MAINTENANCE_WINDOW=sun:07:00-sun:07:30
```

The stack sets it on the cluster and on its writer. Unset, the window is the one RDS assigned when the
cluster was created. Choose a time when no pipeline runs: the writer restarts, which takes a few
minutes in which the database does not answer and open connections are dropped. A value that is not
in that form stops the synth.

## The platform version

Aurora serverless runs on numbered platform versions. AWS documents platform version 4 as allowing up
to 384 ACU (from Aurora PostgreSQL 15.18 on) and as faster than version 3. The upgrade itself does not
wait for 15.18: on 2026-12-11 a cluster on 15.17 was offered version 4, and moved to it. A new cluster starts on the
latest. An existing cluster moves only in one of three ways, none of which the stack does:

1. **Apply the pending maintenance action**, with the script below or by hand `serverless-platform-version-update`, now or at the next
   maintenance window:

   ```bash
   aws rds describe-pending-maintenance-actions --resource-identifier <cluster-arn>
   aws rds apply-pending-maintenance-action --resource-identifier <cluster-arn> \
     --apply-action serverless-platform-version-update --opt-in-type immediate
   ```

   `--opt-in-type next-maintenance` waits for the window above.
2. **Stop and start the cluster.** It starts on the latest platform version.
3. **A blue/green deployment.** AWS does not offer it for a cluster whose credentials are kept in
   Secrets Manager, which is how the stack keeps them, so it is not an option here.

The stack has one writer and no reader, so AWS's rolling upgrade, readers first, does not apply: each
way restarts the writer. Do it when no pipeline is running, then check that the apiserver serves
requests ([Verify a deployment](/docs/install/how-to/verify-a-deployment/)). A platform upgrade
cannot be undone, and it changes nothing in the stack's template, so the next deploy does not see it.

### With the script

`cdk/jetstore_one/scripts/upgrade_db_platform.sh` applies that action to one stack's cluster and waits
for it. It needs the `aws` CLI and credentials for the stack's account, so it runs from AWS CloudShell
as well as from a workstation. In order, it:

1. finds the cluster, `jetstoreDb` with `JETS_STACK_SUFFIX` appended, and prints its status, engine
   version, platform version and every pending maintenance action, on the cluster and its writer. With
   no platform update on offer it stops there;
2. lists the running executions of the stack's state machines (`cpipesSM`, `cpipesNativeSM`,
   `reportsSM`, with the same suffix);
3. asks for a `y`, then **puts the stack's pipeline starts on hold**, so a pipeline started from now
   on waits as `pending`, and waits for the running executions to finish (up to `--drain-timeout`);
   if they do not, it releases the hold and stops, having changed nothing;
4. applies the action, and waits until the cluster is `available` on the new platform version, then
   **releases the hold** and prints how long it took and the cluster's events. JetStore starts the
   pending tasks within a minute.

The hold is the Systems Manager parameter `/jetstore/pipelineHold` with `JETS_STACK_SUFFIX` appended,
which exists while starts are held; the dot left of *Home* in JetStore's top bar turns amber, and a
user with the `designated_admin` role can release it there too (see
[Hold pipeline starts](/docs/user/how-to/hold-pipeline-starts/)). A hold that was already on when the
script started is used and left on. The credentials running the script need `ssm:PutParameter` and
`ssm:DeleteParameter` on it.

```bash
cdk/jetstore_one/scripts/upgrade_db_platform.sh --region us-east-1 --dry-run   # steps 1 and 2 only
cdk/jetstore_one/scripts/upgrade_db_platform.sh --region us-east-1             # the upgrade
```

| Option | Effect |
|---|---|
| `--suffix SUFFIX` | the stack's `JETS_STACK_SUFFIX`, when it has one (default: the variable, or none) |
| `--cluster ID` | the cluster's identifier, instead of the stack's name for it |
| `--dry-run` | print what is pending and whether a pipeline runs, and change nothing |
| `--next-maintenance` | apply in the cluster's next maintenance window, and do not wait; a running pipeline does not stop it, and no hold is put on |
| `--include-os-patches` | also apply the operating system patches pending on the cluster and its writer |
| `--force` | apply without waiting for the running pipelines; they lose their database while the writer restarts |
| `--no-hold` | do not hold pipeline starts; the script then stops if a pipeline runs, unless `--force` |
| `--drain-timeout MINUTES` | how long to wait for the running pipelines once starts are held (default 30) |
| `--yes` | do not ask; without it, the script needs a terminal |
| `--timeout MINUTES` | how long to wait for the upgrade (default 60); when it runs out the script exits 2, the upgrade carries on, and the hold stays on: release it once the cluster is `available`, with the command the script prints or from the top bar |

It exits 0 when the cluster is upgraded or nothing is pending, 1 when it refuses or meets an error, and
2 when the wait runs out.

When AWS announces that it will upgrade clusters left on an older platform version, it schedules the
action into each cluster's maintenance window; applying it earlier only chooses when the restart
happens.
