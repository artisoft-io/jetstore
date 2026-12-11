---
title: Upgrade the database
description: How the stack declares the Aurora engine version and follows Aurora's own minor upgrades, how to upgrade the engine on purpose, how to choose the maintenance window, and how to move the cluster to a new Aurora serverless platform version.
kind: how-to
sidebar:
  order: 15
---

This guide is written from the code it describes, `NewJetstoreOneStack` and `main` in
`cdk/jetstore_one/jetstore_one.go` and `ResolveDbVersion` and `LookupDbEngineVersion` in
`cdk/jetstore_one/stack/db_version.go`, and from AWS's Aurora documentation as read on 2026-12-11.
It has not been run in an account.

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
to 384 ACU (from Aurora PostgreSQL 15.18 on) and as faster than version 3. A new cluster starts on the
latest. An existing cluster moves only in one of three ways, none of which the stack does:

1. **Apply the pending maintenance action** `serverless-platform-version-update`, now or at the next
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

When AWS announces that it will upgrade clusters left on an older platform version, it schedules the
action into each cluster's maintenance window; applying it earlier only chooses when the restart
happens.
