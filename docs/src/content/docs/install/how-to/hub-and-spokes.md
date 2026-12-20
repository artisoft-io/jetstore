---
title: Deploy a hub and its spokes
description: Make one JetStore stack the hub of others, each spoke sending it telemetry over S3 from its own account, and deploy them in the right order.
kind: how-to
sidebar:
  order: 16
---

A **hub** is a JetStore stack that other JetStore stacks, its **spokes**, report to. Each spoke
writes batches of telemetry, and answers to the hub's requests, into one S3 bucket in the hub's
account, under a prefix of its own, `spokes/<account>/<stack_id>/`. Nothing listens on a spoke: a
spoke reaches the hub's bucket over its own outbound connection, with its own task role, and the hub
only accepts writes into its bucket.

A hub may also be a spoke of another hub, so stacks can be grouped, by line of business for example,
into a tree with one parent each.

**Every setting on this page is off when it is unset.** A stack that sets none of them synthesises
the template it synthesised before (`TestHubUnsetBuildsNothing`,
`cdk/jetstore_one/stack/build_hub_test.go`). A wrong value stops the synth with a message naming the
setting: both the synth and the apiserver read them through `jets/hub/transport`
(`HubSettingsFromEnv`, `SpokeSettingsFromEnv`).

## The settings

| Setting | Side | Value |
|---|---|---|
| `JETS_HUB_ENABLED` | hub | `true` makes the stack a hub. `false`, or unset, does not; anything else stops the synth |
| `JETS_HUB_SPOKES_JSON` | hub, required | The spokes allowed to write: `[{"stack_id": "lob-a-prod", "account": "123456789012", "group": "Line of business A"}]`. `group` is optional, and seeds the spoke's group on the hub. At most 150 spokes (see [The size of a fleet](#the-size-of-a-fleet)). A `stack_id` or an account listed twice, or a 151st spoke, stops the synth |
| `JETS_HUB_SILENT_AFTER_MIN` | hub | Minutes without a batch after which the hub counts a spoke silent; 180 when unset |
| `JETS_HUB_FORWARD_KINDS` | a hub that is a spoke | The record kinds it forwards to its parent, comma-separated; unset forwards every kind. A hop may narrow what it forwards, never widen it |
| `JETS_HUB_STACK_ID` | spoke, required | The stack's `stack_id` in its parent's list: 1 to 40 lower-case letters, digits and hyphens, starting with a letter or a digit |
| `JETS_HUB_BUCKET` | spoke, required | The parent hub's bucket: the `HubBucketName` output of the hub's stack |
| `JETS_HUB_BUCKET_REGION` | spoke | The bucket's region, when it is not the stack's own |
| `JETS_HUB_PUBLISH_INTERVAL_MIN` | spoke | Turns the publisher on, every so many minutes |
| `JETS_HUB_POLL_INTERVAL_MIN` | spoke | Turns the poll for the hub's requests on, every so many minutes |
| `JETS_HUB_NO_ACO_DATA` | spoke | `true` turns off the suppression of small counts. Unset, or `false`, suppresses |

`JETS_HUB_STACK_ID` and `JETS_HUB_BUCKET` make a stack a spoke together; one without the other, or
any other spoke setting without both, stops the synth. The intervals are whole minutes, from 1 to
10,080 (a week).

## What each side builds

**On a hub** (`stack/build_hub.go`, `buildHubSide`):

- **The hub's bucket**, which blocks public access, refuses a request without TLS, encrypts with
  S3's own keys (SSE-S3: a key of the hub's would need a grant per spoke) and has object ownership
  *bucket owner enforced*, so every object a spoke writes belongs to the hub. It has no lifecycle
  rule: how long the hub keeps what its spokes send is the hub operator's decision. It is
  **retained** when the stack is deleted. Its name is the `HubBucketName` output.
- **Its policy**: each listed spoke's account may write under its own account's
  `spokes/<account>/<stack_id>/telemetry/`, `acks/` and `results/`, and may read and list under its
  own account's `requests/`, and nothing else. The policy names the account with the policy
  variable `${aws:PrincipalAccount}`, which S3 fills in with the account of the caller, so it has
  the same five statements whatever the number of spokes. No spoke may delete, and a write is
  refused unless it is conditional (`If-None-Match`), so no spoke can overwrite an object, its own
  included. A spoke's account could write under a `stack_id` other than its own; the hub reads only
  the `stack_id` it lists for that account, and records anything else under the account as refused
  (`account_mismatch`, see [Read a hub's ingestion and alerts](/docs/install/how-to/hub-ingestion/)).
- **The apiserver's grant**: the apiserver may read, write and list the whole bucket, and may not
  delete. The apiserver gets the hub's settings, `JETS_HUB_SELF_BUCKET`, the bucket's name, and
  `JETS_HUB_METRIC_SUFFIX`, the stack's `JETS_STACK_SUFFIX`, when it has one.
- **Three alarms**, in the namespace `JetStore/Hub`, on `SilentSpokes`, `FailedRuns` and
  `FiringAlarms`, each with the stack's `JETS_STACK_SUFFIX` appended (`SilentSpokesTwo` on a stack
  whose suffix is `Two`), so two hub stacks in one account watch metrics of their own. Each fires
  when its count is 1 or more in a 15-minute period, and sends to `JETS_SNS_ALARM_TOPIC_ARN` when it
  is set. Missing data is not breaching. No metric names a spoke; the hub's fleet screen says which.
- **The ingestion**, which reads the spokes' batches and writes those counts: see [Read a hub's ingestion and alerts](/docs/install/how-to/hub-ingestion/).

**On a spoke** (`buildSpokeSide`): the apiserver may write its own `telemetry/`, `acks/` and
`results/` in the parent's bucket, under `spokes/<its account>/<its stack_id>/`, read and list its
own `requests/`, and read the states of the account's CloudWatch alarms in its region
(`cloudwatch:DescribeAlarms`), which the publisher reports. The apiserver gets the spoke's settings
and `JETS_HUB_SELF_ACCOUNT`, the stack's own account, which its keys begin with. Nothing else is
built.

Each setting reaches the apiserver only when it is set.

**The grants are the apiserver's alone.** Every other ECS task of the stack (the run-reports and
compute-pipes tasks, the detection task) runs as the shared `EcsTaskRole`. On a stack that is a hub
or a spoke, the apiserver runs as a role of its own, which has every policy of `EcsTaskRole`
attached as well (its policy, its managed policies, and any CDK splits off a policy too large for
IAM), so it holds everything the shared role holds, and the hub's grants besides, in a managed
policy of their own (`apiserverHubPolicy`). This is proved on the whole synthesised stack, with the
hub on and off (`TestTheRealStacksApiserverRoleHoldsWhatTheSharedRoleHolds`,
`cdk/jetstore_one/jetstore_one_hub_test.go`).
A stack that sets no hub setting keeps the apiserver on `EcsTaskRole`, as before, and has no such
role.

**The apiserver's role has a fixed name**, so its ARN is known before it exists:

```
arn:aws:iam::<account>:role/JetsApiserverRole<JETS_STACK_SUFFIX>-<region>
```

for example `JetsApiserverRole-us-east-1` on a stack with no suffix, and
`JetsApiserverRoleUat-us-east-1` on one whose suffix is `Uat`. The region is in the name because a
role's name is the account's, in every region. The synth logs the ARN, and the stack's
`ApiserverTaskRoleArn` output gives it after the deployment. IAM takes at most 64 characters, which
leaves `JETS_STACK_SUFFIX` 32; a longer suffix, or one with a character IAM does not take, stops the
synth (`apiserverRoleName`, `stack/build_hub.go`).

## Before the deployment that turns the hub on

**A resource policy outside the stack that names `EcsTaskRole` by its ARN does not name the
apiserver's own role**, so on the deployment that makes a stack a hub or a spoke, the apiserver loses
what that policy gave it. Find those policies first, and add the apiserver's role ARN (above) to
each one the apiserver needs, **before** that deployment: the role's name is fixed, so a policy may
name it before the role exists. The kinds to look for:

- **Bucket policies** of the buckets the stack imports rather than creates (`JETS_BUCKET_NAME`,
  `EXTERNAL_BUCKETS`), and of buckets in other accounts that the stack reads or writes.
- **KMS key policies** of the keys the stack imports (`JETS_S3_KMS_KEY_ARN`,
  `EXTERNAL_S3_KMS_KEY_ARN`), and of keys in other accounts.
- **Secrets Manager resource policies** of secrets shared from another account.
- **Trust policies of roles the apiserver assumes**, in this account or another, that name
  `EcsTaskRole` as their principal.
- **Any other resource policy** (an SQS queue's, an SNS topic's) whose principal is `EcsTaskRole`.

The policies the stack itself writes need nothing: the stack grants the apiserver's role everything
it grants `EcsTaskRole`. Leave `EcsTaskRole` in the outside policies, since the stack's other tasks
still run as it.

## Deploy them in order

The bucket policy on the hub and the grant on the spoke are both needed: S3 lets a spoke in another
account write only when the bucket's policy and the spoke's own role both allow it.

1. **Choose each spoke's `stack_id`** and note its account. Two stacks in one account cannot both be
   spokes of the same hub: the policy grants an account, so either could write the other's prefix.
   **The spoke's `JETS_HUB_STACK_ID` must be the `stack_id` the hub lists for its account**: S3
   accepts a batch under another, and the hub refuses it (`account_mismatch`), so the spoke shows
   silent on the hub.
2. **Deploy the hub** with `JETS_HUB_ENABLED=true` and `JETS_HUB_SPOKES_JSON` listing every spoke.
   Read `HubBucketName` from its outputs.
3. **Deploy each spoke** with `JETS_HUB_STACK_ID`, `JETS_HUB_BUCKET` set to that name, and
   `JETS_HUB_BUCKET_REGION` if the hub is in another region. Then set `JETS_HUB_PUBLISH_INTERVAL_MIN`
   and `JETS_HUB_POLL_INTERVAL_MIN` to turn its loops on.
   What the publisher sends, and how to read its state: [Read a spoke's hub publisher](/docs/install/how-to/hub-publisher/).
4. **To add a spoke later**, add it to the hub's `JETS_HUB_SPOKES_JSON` and redeploy the hub first,
   then deploy the spoke. A spoke deployed first is refused by S3 until the hub lists it.

**What the hub received** is on its [Fleet](/docs/user/screens/fleet/) screen.

**To ask a spoke to run a runbook** from the hub, see [Ask a spoke to run a runbook](/docs/user/how-to/hub-requests/).

**For a hub that is a spoke of another hub**, deploy the top of the tree first: each hub is a spoke
of the one above it, and is listed there before it is deployed with that hub's bucket.

**The network.** The apiserver reaches S3 through the VPC's S3 gateway endpoint when the hub's bucket
is in the stack's region, whatever its account. A bucket in another region is reached over the
private subnets' outbound route, so a spoke whose hub is in another region needs a NAT gateway
(`JETS_NBR_NAT_GATEWAY`).

## The size of a fleet

**A hub takes at most 150 spokes.** A 151st in `JETS_HUB_SPOKES_JSON` stops the synth, and the
apiserver refuses it too: both read the list through `ParseSpokesJSON` (`jets/hub/transport`), and
the cap is its constant `MaxSpokes`. It is a decision rather than a limit AWS sets, and it will be
revisited if a fleet needs more.

**Why 150.** S3 limits a bucket policy to 20 KB (20,480 bytes). The hub's policy has five statements
whatever the number of spokes, and each spoke adds its account to the principals of three of them.
Measured on the synthesised policy, resolved with a 63-character bucket name, on 2026-12-20: 1,727
bytes with two spokes, 11,429 with a hundred, 99 bytes a spoke
(`TestHubBucketPolicyDoesNotGrowBySpoke`), so S3's limit falls near 190 spokes. At 150 the policy is
16,379 bytes, 4,101 short of the limit (`TestHubBucketPolicyAtMaxSpokes`, which holds at least 4,000
to spare), which leaves room for a statement added to the policy later without moving the cap.

**Past 150 spokes**, two ways:

- **A tree of hubs.** A hub may be a spoke of another hub, so a second hub takes the spokes past 150,
  and the two report to a parent hub (or the second to the first). This works today.
- **One AWS Organization.** Where every spoke is in one organization, the three statements could
  name the organization, with an `aws:PrincipalOrgID` condition, in place of the accounts, and the
  policy would no longer grow by spoke. This is not built.
