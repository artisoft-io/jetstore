---
title: Network and security
description: The IAM roles, subnets, VPC endpoints and security groups a JetStore stack creates, and the grants that are deliberately broad.
kind: explanation
sidebar:
  order: 2
---

Which roles and security groups each component carries is listed per component in the
[stack components](/docs/install/reference/stack-components/) reference. This page describes the
shared roles and the network they sit in.

## IAM roles

Roles are deliberately shared rather than created per component. Seven are explicit, and an eighth on a hub or a spoke; the rest are
CDK-generated per construct.

| Role | Assumed by | Used by | Key grants |
|---|---|---|---|
| `EcsTaskExecutionRole` | `ecs-tasks` | **All three** Fargate task definitions | ECR pull, `logs:CreateLogStream`, `logs:PutLogEvents` |
| `EcsTaskRole` | `ecs-tasks` | **All three** Fargate task definitions | S3 read/write on the JetStore bucket and external buckets, external KMS encrypt/decrypt, read of all four secrets, `states:StartExecution` on the stack's state machines, CloudWatch logs |
| `apiserverTaskRole`, named `JetsApiserverRole<suffix>-<region>` | `ecs-tasks` | The UI task definition, **on a hub or a spoke only** | Every policy of `EcsTaskRole`, attached to it as well, and the hub's S3 and CloudWatch grants (`apiserverHubPolicy`), which no other task holds ([Deploy a hub and its spokes](/docs/install/how-to/hub-and-spokes/)) |
| `LambdaExecutionRole` | `lambda` | 8 Lambdas (below) | `AWSLambdaBasicExecutionRole`, `AWSLambdaVPCAccessExecutionRole`, RDS secret read, bucket read/write, external buckets, external KMS, `states:StartExecution` on the stack's state machines (on `*` until 2026-12-20), `ssm:GetParameter` on the pipeline hold |
| `StatusUpdateLambdaRole` | `lambda` | `StatusUpdateLambda` alone | The same two managed policies, RDS secret read, read/write on the JetStore bucket, encrypt/decrypt with the `JETS_S3_KMS_KEY_ARN` key when it is set, `states:StartExecution` on the stack's state machines, `ssm:GetParameter` on the pipeline hold, `states:DescribeExecution` on the executions of those state machines |
| `JetsApiExecutionRole` | account root + external role ARNs | API Gateway callers | `execute-api:Invoke` on the private REST API. Named by `JETS_API_GATEWAY_EXEC_ROLE_NAME` |
| `InstanceRole` | `ec2` | Infer GPU instances | `AmazonEC2ContainerServiceforEC2Role`, `AmazonSSMManagedInstanceCore` |
| `LifecycleLambdaRole` | `lambda` | Infer lifecycle hook | `AWSLambdaBasicExecutionRole`, `ec2:AttachVolume`, `ec2:DescribeVolumes`, lifecycle-action completion |

**Sharing `EcsTaskRole` across all three task definitions is a stated convention** (a comment in
`NewJetstoreOneStack`, `cdk/jetstore_one/jetstore_one.go`), not an accident: the UI, compute pipes
and run-reports containers all get the same AWS surface. Its consequence is documented at the infer
grants — the `ecs:UpdateService` and `autoscaling:SetDesiredCapacity` permissions the UI needs to
start and stop the infer server are also held by the cpipes and run-reports tasks.

**Lambdas sharing `LambdaExecutionRole`**: `RunReportsLambda`,
`CpipesRunReportsLambda`, `CpipesNodeLambda`, `CpipesNativeNodeLambda`, `CpipesStartShardingLambda`,
`CpipesStartReducingLambda`, `SqsRegisterKeyLambda`, `ApiGatewayLambda`.

**`StatusUpdateLambda` has a role of its own, `StatusUpdateLambdaRole`, since 2026-12-20**
(`newStatusUpdateLambdaRole`, `cdk/jetstore_one/stack/status_update_role.go`). Until then it shared
`LambdaExecutionRole`, so the `states:DescribeExecution` its execution end rule needs reached every
Lambda of that role. Its role holds what the status update does and nothing else: no external
bucket and no key of `EXTERNAL_S3_KMS_KEY_ARN`, which the status update does not touch, and
`states:StartExecution` on the ARNs of the state machines it starts rather than on `*`, named by the
ARN strings the stack builds before the state machines exist, so that no circular dependency
arises. `LambdaExecutionRole` keeps the `states:StartExecution` and the pipeline hold's read the
status update had put on it, for its Lambdas that start a pipeline (`SqsRegisterKeyLambda`, an
installation-specific entry).

**`LambdaExecutionRole`'s `states:StartExecution` names the same ARN strings since 2026-12-20**
(`StateMachineArns`, `cdk/jetstore_one/stack/status_update_role.go`): `cpipesSM`, and
`cpipesNativeSM` and `reportsSM` when the stack builds them. It was on `*` until then. Every path in
JetStore that starts a pipeline takes the state machine from `JETS_CPIPES_SM_ARN`,
`JETS_CPIPES_NATIVE_SM_ARN` or `JETS_REPORTS_SM_ARN` (`startStateMachine`,
`jets/datatable/pipeline_execution.go`), and the stack sets those to the same strings in every
Lambda's environment, so a Lambda of the role can start what it is told to start. **An
installation-specific entry on this role that starts a state machine of its own, outside the stack,
is refused by Step Functions with `AccessDeniedException`**; grant it in that installation's own
infrastructure.

**Lambdas with their own CDK-generated role** — they set no `Role`, so each gets a dedicated one:
`SecretRotationLambda`, `PurgeDataLambda`, `RegisterKeyV2Lambda`. Their permissions are granted
individually (`GrantRead`/`GrantWrite` on secrets, `GrantReadWrite` on the bucket).

**`RegisterKeyV2Lambda`'s `states:StartExecution` names the same ARN strings since 2026-12-20**
(`StateMachineArns`, in `NewJetstoreOneStack`). It was on `*` until then, for the circular
dependency the ARN strings avoid. A registration starts its pipelines through `startStateMachine`,
from the three variables of the Lambda's environment, and so does a site entry of
`JETS_REGISTER_KEY_LAMBDA_ENTRY`, which wraps the stock handler (`registerkey.Run`). A site hook that
starts a state machine outside the stack is refused with `AccessDeniedException`, as on
`LambdaExecutionRole`; grant it in that installation's own infrastructure.

One grant is unscoped: `autoscaling:DescribeAutoScalingGroups` / `ecs:DescribeCapacityProviders` on
`*`, because those actions have no resource types.

## The state machines' roles

Each state machine has a CDK-generated role, which holds what its states call and nothing else:
`lambda:InvokeFunction` on the Lambdas it invokes, `ecs:RunTask` on its task definition with the
`ecs:StopTask`, `ecs:DescribeTasks`, `events:*` rule and `iam:PassRole` on the task's two roles a
`RUN_JOB` task needs, and its log delivery. **No data grant, since 2026-12-20**: the compute pipes
machines' roles held read and write on the stack's bucket and the external buckets
(`EXTERNAL_BUCKETS`) and read of the database secret, and none was used. A state machine's states
invoke Lambdas and run an ECS task, each with its own role, and pass their payloads inline; the
sharding and reducing maps iterate over `$.cpipesCommands`, the start Lambdas' result, and not over
a file. The reports machine never had them.

Re-enabling the distributed maps commented out in `buildCpipesSMInternal`
(`cdk/jetstore_one/stack/build_cpipes_sm.go`) would need some back: a distributed map reading its
items from S3 reads the file with the state machine's role, so it needs `s3:GetObject` on that
file's prefix in the stack's bucket, and the `JETS_S3_KMS_KEY_ARN` key when it is set; a map
writing its results to S3 needs `s3:PutObject` there too. Neither needs an external bucket or the
secret.

## KMS keys

`JETS_S3_KMS_KEY_ARN` names the key JetStore encrypts what it writes with; `EXTERNAL_S3_KMS_KEY_ARN`,
a comma-separated list, names the keys of objects it reads from external buckets or finds in its own
bucket. `GrantEncryptDecryptExternalKmsKey` (`cdk/jetstore_one/stack/stack_model.go`) grants
encrypt and decrypt with all of them. The stack imports the keys, so the grants are statements on
the roles; each key's own policy must also allow the account. Assessed 2026-12-20, by what each
role's code reads and writes:

| Role | Keys | Why |
|---|---|---|
| `LambdaExecutionRole` | all | The compute pipes Lambdas, the run-reports Lambdas and the installation-specific entries read and write the external buckets as well as the stack's |
| `EcsTaskRole` (and `apiserverTaskRole` on a hub or a spoke) | all | The apiserver, the compute pipes server task and the run-reports task read and write the external buckets |
| `registerKeyV2`'s own role | all | It reads only the stack's bucket (the schema triggers, a site hook's files beside the sentinel), and has no grant on an external bucket, but an object another system put in the stack's bucket may be encrypted with an external key |
| The segmented EDI pre-processor's own role | all | The same: the stack's bucket only, where a raw file may arrive under any key |
| `StatusUpdateLambdaRole` | `JETS_S3_KMS_KEY_ARN` only | It reads and writes only what JetStore wrote in the stack's bucket |
| The state machines' roles | none, since 2026-12-20 | A state machine reads and writes no object: its states invoke Lambdas and run an ECS task, each with its own role. The grant it had until then was never used |

`SqsRegisterKeyLambda` runs as `LambdaExecutionRole`, which holds the keys; the grant it was also
given until 2026-12-20 added the same statement to the same policy, and its removal changes nothing.

## Network and security groups

**Subnets.** Three tiers, `MaxAzs: 2`: `public`, `private` (with egress), `isolated`. Anything
holding or processing data runs in **isolated** or **private** subnets; nothing is assigned a public
IP. `JETS_NBR_NAT_GATEWAY` is forced to 0 unless `JETS_VPC_INTERNET_GATEWAY` is true.

**VPC endpoints.** One S3 gateway endpoint plus 18 interface endpoints (ECR, ECR Docker, ECS and
ECS agent/telemetry, Lambda, Secrets Manager, KMS, SNS, SQS, Step Functions and Step Functions Sync,
CloudWatch logs/monitoring/events, API Gateway, CodeCommit Git, Config). This is what lets the
isolated tier work without NAT. All but API Gateway can be left out with `JETS_VPC_ENDPOINTS_EXCLUDE`
(see [Leaving out what an installation does not use](/docs/install/planning/multiple-stacks/#leaving-out-what-an-installation-does-not-use)).

| Security group | Outbound | Purpose |
|---|---|---|
| `VpcEndpointsSg` | default | Reach the VPC endpoints; ingress :443 from the VPC CIDR. Shared when `JETS_VPC_ID` is set |
| `RdsAccessSg` | **restricted** (`AllowAllOutbound: false`) | Only grant is `AllowTo(RdsCluster, tcp/5432)` |
| `InternetAccessSg` | all | Attached only where outbound internet is genuinely needed |
| `GitAccessSecurityGroup` | **restricted** | Egress :443 to GitHub/Bitbucket CIDRs only, per `JETS_GIT_ACCESS` |
| `UiElbSecurityGroup` | restricted | Created only when `JETS_ELB_MODE=public` **and** `JETS_ELB_NO_ALL_INCOMING=true` |
| `InstanceSG` | all | Infer GPU instances; ingress :11434 |

`GitAccessSecurityGroup` is built by fetching `https://api.github.com/meta` **at synth time**
(`getGithubIps`, `cdk/jetstore_one/stack/jetstore_github.go`) and stops the synth if the call fails, naming
GitHub's answer, so its rules differ between synths and an offline synth is impossible when GitHub access is
enabled. `GITHUB_TOKEN`, when set, authenticates the call; see [Deploy](/docs/install/how-to/deploy/).
Bitbucket ranges are hard-coded.

**`JETS_GIT_ACCESS` is consumed at synth and does not reach a container.** Its one reader is
`NewGitAccessSecurityGroup` (`cdk/jetstore_one/stack/jetstore_github.go`), and no task definition's
environment map carries the name, so the apiserver cannot see it. What it decides is whether a git operation
*could* reach a provider, not whether one is attempted: a stack deployed without it still runs the
git commands the Workspace Registry screen offers, and they fail against the network rather than
being skipped. This is worth stating because "deployed without `JETS_GIT_ACCESS`" reads as a
description of the runtime and is a description of the security group. The runtime switch is a
separate variable, `JETS_NO_GIT_ACCESS`, carried in the UI task definition (`build_ui_service.go`),
which turns those operations into logged no-ops; see
[Run against a local checkout](/docs/install/how-to/run-against-a-local-checkout/) for the
local-development case it also serves.
