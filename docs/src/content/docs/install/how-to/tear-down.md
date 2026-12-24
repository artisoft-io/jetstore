---
title: Tear down a stack
description: Lift the deletion guards, delete a JetStore stack, and find and remove what survives it.
kind: how-to
sidebar:
  order: 9
---

Deleting a stack is permanent for its database, its network and its secrets. Several things survive
it on purpose, and some of them hold data and are billed until you remove them by hand:
[What survives](#what-survives) lists them.

## Before you start

- **Note the names you will need.** They are easiest to read while the stack exists, from its outputs:
  `JetStoreBucketName`, `JetStoreRDSClusterID`, and, where the stack has them, `HubBucketName` and
  `PersistentVolumeId`.
- **Keep what only the database holds.** A final snapshot is taken, but the encryption key goes with
  the stack's secrets, so the users' git tokens in a restored copy cannot be read. The CDK app has no
  setting that starts a new stack from a snapshot.
- **Check that nothing is running**, in the stack's state machines.
- **Remove a VPC peering first**, if there is one: it is a stack of its own
  ([Peer a VPC with the stack](/docs/install/how-to/peer-vpcs/)).
- **If the stack is part of a hub's fleet**, first take it off the hub, or its silence raises the
  hub's alarm: remove it from `JETS_HUB_SPOKES_JSON` and redeploy the hub, or, when the hub goes too,
  redeploy the hub with its hub settings unset. If the stack is itself a hub, unset the hub settings
  of its spokes and redeploy them.

## Delete the stack

The stack has `TerminationProtection` and its Aurora cluster has `DeletionProtection`. The deletion
does not complete while either is on.

1. **Turn off the database's deletion protection**, with the cluster's name from
   `JetStoreRDSClusterID`:

   ```bash
   aws rds modify-db-cluster --db-cluster-identifier <cluster> \
     --no-deletion-protection --apply-immediately
   ```

2. **Turn off the stack's termination protection**:

   ```bash
   aws cloudformation update-termination-protection --stack-name <stack> \
     --no-enable-termination-protection
   ```

3. **Delete it**, with `cdk destroy` from the environment that deployed it, or without that
   environment:

   ```bash
   aws cloudformation delete-stack --stack-name <stack>
   ```

**Allow about half an hour.** The services and the database go in the first ten minutes. The rest is
AWS releasing the network interfaces of the Lambda functions in the VPC, and the stack stays in
`DELETE_IN_PROGRESS` meanwhile with nothing wrong. To follow it to the end, use the stack's ARN: a
deleted stack is no longer found by its name.

## What survives

| What | When | Why | How to find it |
|---|---|---|---|
| **The database's final snapshot** | always | CloudFormation takes it before it deletes the cluster | RDS, manual cluster snapshots named `<stack>-snapshot-…`, in lower case |
| **The log groups** | always | `RETAIN`, the default of the CDK's log groups | CloudWatch log groups whose name contains the stack's name, and `/aws/rds/cluster/<cluster>/postgresql` |
| **An imported bucket** | `JETS_BUCKET_NAME` is set | the stack does not own it | `JetStoreBucketName`; the stack's files are under its own prefixes |
| **The hub's bucket** | the stack was a hub, even if its hub settings were unset later | `RemovalPolicy_RETAIN` | `HubBucketName`, or the buckets with `hubbucket` in their name |
| **The infer persistent volume** | the stack had the inference server | `RemovalPolicy_RETAIN` | `PersistentVolumeId`, or the unattached volumes tagged `aws:cloudformation:stack-name` with the stack's name |

The snapshot, the buckets and the volume are billed until they are removed. **Each new deployment of a
stack with the inference server creates a volume of its own**, so a stack that is deployed and torn down
several times leaves a 100 GiB volume every time.

**The log groups are more than the template lists.** AWS services and the CDK's own Lambda functions
create a few that the stack never owned: the cluster's container insights, the database's log, and
one for each custom resource. Most log groups delete their own events after three months, and the
VPC flow log's after two years. A custom resource's, such as
`/aws/lambda/<stack>-BucketNotificationsHandler…`, may have no expiry, and then its events stay until you delete
it.

**In an imported bucket the files stay and the stack's settings go.** The deletion removes this
stack's own notifications and the lifecycle rules set by `JETS_S3_LIFECYCLE_JSON`, and leaves every
other one, another stack's included. The stage files that were waiting to expire then stay until you
delete them.

These do not survive: a bucket the stack created (`JETS_BUCKET_NAME` unset), which is emptied and
deleted with it; the database's automatic backups; and the secrets, which are deleted at once, with no
recovery period. The ECR repositories are not part of the stack, and keep their images.

## Remove what is left

Look inside before you delete: each of these is permanent, and an imported bucket may be shared with
another stack.

```bash
aws rds delete-db-cluster-snapshot --db-cluster-snapshot-identifier <snapshot>
aws logs delete-log-group --log-group-name <log group>
aws s3 rm s3://<bucket>/<the stack's prefix>/ --recursive
aws s3 rb s3://<hub bucket> --force
aws ec2 delete-volume --volume-id <volume>
```

Deleting the volume means the models are pulled again if the inference server is deployed again.
