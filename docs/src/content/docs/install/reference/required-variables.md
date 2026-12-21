---
title: Required variables
description: The environment variables a synth refuses to run without, those that are required but fail later, and the components that are skipped silently when a variable is missing.
kind: reference
sidebar:
  order: 2
---

The complete list of variables is the comment block headed *Expected Env Variables* in
`cdk/jetstore_one/jetstore_one.go`. This page covers what is **required**, what fails **loudly**, and
what fails **silently**.

## Preflight: what `main` refuses to run without

These are checked together and reported as a list before CDK is reached; any one of them panics with
`Terminated due to missing or invalid env variables`.

| Variable(s) | Condition |
|---|---|
| `AWS_ACCOUNT`, `AWS_REGION` | always |
| `AWS_PREFIX_LIST_ROUTE53_HEALTH_CHECK`, `AWS_PREFIX_LIST_S3` | always — region-specific prefix list ids |
| `JETS_s3_INPUT_PREFIX`, `JETS_s3_OUTPUT_PREFIX` | always |
| `WORKSPACES_HOME`, `WORKSPACE`, `WORKSPACE_BRANCH` | always |
| `JETS_ECR_REPO_ARN`, `JETS_IMAGE_TAG` | always |
| `JETS_CERT_ARN` | when `JETS_ELB_MODE=public` |
| `JETS_ELB_INTERNET_FACING` | when `JETS_ELB_MODE=public`; must be exactly `true` or `false` |
| `JETS_DB_MIN_CAPACITY`, `JETS_DB_MAX_CAPACITY`, `JETS_CPU_UTILIZATION_ALARM_THRESHOLD` | only if set — must parse as a float |
| `JETS_DB_VERSION` | only if set — an engine version `major.minor`, such as `15.17` (`ParseDbVersion`, `cdk/jetstore_one/stack/db_version.go`) |
| `JETS_DB_MAINTENANCE_WINDOW` | only if set — `ddd:hh24:mi-ddd:hh24:mi` in UTC, such as `sun:07:00-sun:07:30` (`ValidateMaintenanceWindow`, the same file) |
| `EXTERNAL_BUCKETS` | only if set — a comma-separated list of bucket names, each refused if it is empty (two commas together, or one at either end), if it is `jetstore_bucket`, or if it is not a bucket name S3 accepts: 3 to 255 letters, digits, dots, hyphens or underscores, with no spaces, no `s3://` and no path (`ExternalBucketNames`, `cdk/jetstore_one/stack/stack_model.go`) |
| `JETS_S3_LIFECYCLE_JSON` | only if set — a JSON object from an object-key prefix to a positive whole number of days; refused if it is not one, if a key is empty, starts with `/`, has leading or trailing whitespace or is given twice, or if it has more than 1000 entries (`S3LifecycleRulesFromEnv`, `cdk/jetstore_one/stack/s3_lifecycle.go`). Unset, empty or `{}` sets no rule; see [Bucket lifecycle rules](/docs/install/reference/stack-components/#bucket-lifecycle-rules-optional) |

**`jetstore_bucket` is refused in `EXTERNAL_BUCKETS` because it is not a bucket.** In a pipeline
configuration it means the deployment's own bucket and is resolved when the pipeline runs; the
deployment's own bucket needs no entry here. A space after a comma is refused rather than trimmed,
because a name with a space in it is not a bucket either.

**Warnings, not failures**: no `JETS_DOMAIN_KEY_HASH_ALGO`/`JETS_DOMAIN_KEY_HASH_SEED` means domain
keys are not hashed; setting exactly one of `JETS_STACK_ID` / `JETS_STACK_SUFFIX` is reported as
probably unintended; and a database cluster whose engine version cannot be read (no
`rds:DescribeDBClusters`) is reported, and `JETS_DB_VERSION` is declared as it is
([Upgrade the database](/docs/install/how-to/upgrade-the-database/)).

## Required but *not* preflighted

These are not in the check above and fail later, which is worth knowing because the error names a
construct rather than a variable:

- **`CPIPES_ECR_REPO_ARN` and `CPIPES_IMAGE_TAG`** — the cpipes image is resolved unconditionally in
  `NewJetstoreOneStack` (`cdk/jetstore_one/jetstore_one.go`). An empty repo ARN fails inside CDK's ARN parsing, not with a JetStore message.
- **`INFER_ECR_REPO_ARN` and `INFER_IMAGE_TAG`** — `log.Fatal` from `InferEcrRepoArn()` /
  `InferImageTag()` when `BUILD_INFER_SERVICE` is on. Deliberately not defaulted to the JetStore
  image: that would deploy a container with no `ollama` binary and fail only in the container log.
- **`JETS_INFER_MODEL`** — `log.Fatal` from `InferModel()`, but **only when `INFER_BACKEND=vllm`**.
  vLLM serves the single model it was started with, so there is nothing to default to.
- **`JETS_API_GATEWAY_EXEC_ROLE_NAME`**, when the private REST API is built (see below) — `log.Fatal`
  from `BuildApiLambdas` when it is not a name IAM takes for a role: 1 to 64 letters, digits and
  `+ = , . @ _ -` (`apiGatewayExecRoleName`, `cdk/jetstore_one/stack/build_api_lambdas.go`). A name it
  takes is used verbatim. **It must be unique in the account, across regions too**, because a role's
  name is the account's: two stacks given the same value fail the second deployment with
  `EntityAlreadyExists` naming the role. The stack does not add `JETS_STACK_SUFFIX` to it, since a
  trust outside the stack may name the role, so choose a different name per stack.
- **`JETS_VPC_ID`, `JETS_VPC_ENDPOINTS_SG_ID`** — `log.Fatal` from the lookup helpers when the
  imported-VPC path is taken. See [Deploy a second stack in a shared VPC](/docs/install/how-to/deploy-a-second-stack/).

## Choosing the infer backend

`INFER_BACKEND` is `ollama` unless set, and the stack it synthesises with the variable absent is
the one it synthesised before the variable existed. Setting it to `vllm` requires two things
together, and **nothing checks that they agree**:

1. `INFER_IMAGE_TAG` naming an image built from `dockerfiles/Dockerfile.infer_service_vllm`
   rather than `Dockerfile.infer_service`. A mismatch is a task that starts and cannot exec its
   server — visible only in the container log.
2. `JETS_INFER_MODEL` naming what vLLM serves. `JETS_INFER_SERVED_MODEL_NAME` is the alias a
   pipeline configuration's `model` property may use instead of the full repository id; the four
   `JETS_VLLM_*` variables are optional tuning and are left to vLLM's own defaults when unset.

Both arms use the same service, ASG, capacity provider, target group, port and `JETS_INFER_URL`,
so switching is a task-definition revision. Two things do not carry over:

- **The infer admin screen's model actions are Ollama's** — `/api/pull`, `/api/ps`, `/api/show`,
  `/api/delete` (`inferActions`, `jets/apiserver/api_infer_server.go`). vLLM serves none
  of them; expect the screen's model list and pull to fail against a vLLM task.
- **A deploy of this service does not rotate.** `GpuCount` is 1 on a single-GPU instance, so the
  replacement task cannot be scheduled beside the one it replaces; the service is stopped by hand
  first. Two backend arms therefore cost two of those stops, which is an argument for running them
  in one sitting.

## Fails silently — no error, no resource

**The private REST API is skipped, with only a log line, if any of three things is missing**:
`JETS_API_GATEWAY_LAMBDA_ENTRY`, a resolved API Gateway VPC endpoint, or
`JETS_API_GATEWAY_EXEC_ROLE_NAME` (`BuildApiLambdas`, `cdk/jetstore_one/stack/build_api_lambdas.go`). The deploy succeeds and
the API simply is not there. If you expected an API, check for `JetsApiUrl` in the outputs rather
than trusting the exit status.
Nothing of the API is built in that case. **Until 2026-12-20 a missing
`JETS_API_GATEWAY_EXEC_ROLE_NAME` was the exception**: with the entry set, the API's Lambda
(`ApiGatewayLambda`) and its log group were built, and the API's optional grants added to the shared
Lambda role, before the API was skipped. A stack deployed in that configuration loses that Lambda,
its log group and those grants on its next deployment, which is intended: nothing called it.

Other conditional components behave the same way by design, and their absence is normal:
`RETENTION_DAYS` (purge data), `JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY` (SQS ingest),
`JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY`, `DEPLOY_CPIPES_NATIVE`, `BASTION_HOST_KEYPAIR_NAME`,
`JETS_AGENTIC_DETECT_HOUR_UTC` (the daily agentic detection task), `JETS_EDI_LAYOUTS_DIR` (the
segmented EDI pre-processor Lambda), `JETS_HUB_ENABLED` and `JETS_HUB_BUCKET` (the
[hub and its spokes](/docs/install/how-to/hub-and-spokes/), whose settings stop the synth when they
are wrong). The two opt-outs,
`JETS_SKIP_REPORTS_SM` and `JETS_VPC_ENDPOINTS_EXCLUDE`, remove components on purpose; see
[Leaving out what an installation does not use](/docs/install/planning/multiple-stacks/#leaving-out-what-an-installation-does-not-use).

**The purge's retention variables are read by the Lambda and the apiserver, not by the deploy.**
Since release 4.1.27 the stack gives `RETENTION_DAYS`, `DOMAIN_TABLES_RETENTION_DAYS` and
`AGENT_AUDIT_RETENTION_DAYS` to the UI service too, for the *Session Registry* tab's *Preview
Purge*, which runs the purge's dry run in the apiserver; a value wrong for the Lambda is wrong for
the preview, which says so. Unset,
`RETENTION_DAYS` turns the purge off. `RETENTION_DAYS`, `AGENT_AUDIT_RETENTION_DAYS` and
`DOMAIN_TABLES_RETENTION_DAYS`, the table data's shorter clock, are passed through as set: a value
that is not a whole number of days, 1 or more, deploys cleanly and then refuses every purge run,
each refusal recorded as a failure of the purge job on *Pipelines Status*, until it is corrected. A value above `RETENTION_DAYS` is not an error; it is
capped to `RETENTION_DAYS` and the purge log says so. See
[Purge Data Lambda](/docs/install/reference/stack-components/#purge-data-lambda-optional).
