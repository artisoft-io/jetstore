---
title: Stack components
description: Every service, task, Lambda and state machine a JetStore stack builds, what gates it, its IAM role and security groups, and what it integrates with.
kind: reference
sidebar:
  order: 1
---

One entry per component of the `cdk/jetstore_one` stack. The shared roles and security groups named
here are described in [Network and security](/docs/install/planning/network-and-security/); the stack
as a whole in [Architecture](/docs/install/planning/architecture/).

## UI service (`jetstore-ui`)

The apiserver — REST API, both web UIs, and the origin of every pipeline execution.

- **Deployment**: always built; no gating variable. `JETS_UI_PORT` (ALB listener port, default 8080)
  and `JETS_TEMP_DATA` shape it. `JETS_INFER_URL` and `JETS_INFER_ASG_NAME` are injected only when
  the infer service is deployed.
- **Rollout**: one task, minimum healthy 50% and maximum 200% (with one task ECS rounds the minimum
  up to one, so the old task serves until the new one is healthy), and the **deployment circuit
  breaker with rollback**. A new task that never passes the ALB health check (a failed start-up
  compile, say) stops the deployment, ECS rolls back to the previous task definition, and
  CloudFormation fails the update, instead of relaunching the task until its stabilisation wait
  runs out, about three hours. **The breaker's failure count is fixed by ECS**: half the desired
  count, at least 3, so 3 failed tasks here. **A start-up that is only slow is covered by the
  health-check grace period**, `JETS_UI_HEALTH_CHECK_GRACE_PERIOD_SEC`, during which ECS ignores
  the ALB's checks. Unset, it is CDK's 60 seconds. The apiserver opens its port only after the
  database migrations and the workspace check, which compiles when overrides apply, so set it
  above the slowest start-up seen in the UI service's logs. The ALB checks
  `/healthcheck/status` every 30 seconds and marks a target unhealthy after 2 failures. The infer
  service has no breaker: its deployments need the server stopped by hand.
- **IAM / SG**: `EcsTaskExecutionRole` + `EcsTaskRole`. Security groups `VpcEndpointsSg`,
  `RdsAccessSg`, `GitAccessSecurityGroup`. Private subnets, `AssignPublicIp: false`.
- **Security**: `ReadonlyRootFilesystem: true` with a writable `tmp-volume` mounted at
  `JETS_TEMP_DATA`; secrets passed by **name**, resolved at runtime through the task role rather
  than injected as values; reachable only through the ALB, which carries the WAF.
- **Integrations**: Aurora, S3, Secrets Manager (4 secrets), Step Functions (`StartExecution`),
  git providers for workspace pulls, ECS/Auto Scaling for infer start-stop.

## Compute Pipes task

Fargate task started by `cpipesSM` / `cpipesNativeSM`; entry point `cbooter cpipes_native_server`.

- **Deployment**: task definition always built. `JETS_CPIPES_TASK_CPU` (default 4096),
  `JETS_CPIPES_TASK_MEM_LIMIT_MB`, `JETS_DB_POOL_SIZE`. 150 GiB ephemeral storage.
- **IAM / SG**: `EcsTaskExecutionRole` + `EcsTaskRole`; `VpcEndpointsSg` + `RdsAccessSg`; **isolated**
  subnets, no public IP.
- **Security**: `ReadonlyRootFilesystem: true`, with the writable `tmp-volume` mounted at
  `JETS_TEMP_DATA` — `TMPDIR`, `WORKSPACES_HOME` and `SQLITE_TMPDIR` all resolve under it, so
  neither the Go temp helpers nor SQLite's hardcoded `/var/tmp`, `/usr/tmp`, `/tmp` fallbacks are
  reached. DB DSN and API secret are injected as ECS `Secrets` from Secrets Manager rather than as
  plain environment values. Isolated subnets mean no route to the internet.
- **Integrations**: Aurora, S3, Secrets Manager, the notification endpoints in
  `CPIPES_STATUS_NOTIFICATION_*`, and the infer server when deployed.

## Run Reports task

Fargate task started by `reportsSM`; entry point `cbooter run_reports`.

- **Deployment**: built unless `JETS_SKIP_REPORTS_SM`. 3072 MiB / 1024 CPU, 100 GiB ephemeral storage.
- **IAM / SG**: `EcsTaskExecutionRole` + `EcsTaskRole`; `VpcEndpointsSg` + `RdsAccessSg`; isolated
  subnets, no public IP.
- **Security**: `ReadonlyRootFilesystem: true` and the same isolation as the compute pipes task; the
  state machine's `ecs:RunTask` grant is scoped to this task definition's ARN.
- **Integrations**: Aurora, S3, `StatusUpdateLambda` for success/failure reporting.

## Infer service (GPU, optional)

Ollama on an EC2-backed ECS service — Fargate has no GPU support. Spans `build_infer_ec2.go` (ASG,
launch template, EBS volume, lifecycle hook) and `build_infer_service.go` (task and service), both in
`cdk/jetstore_one/stack/`. Its memory settings are explained in
[Inference server memory](/docs/install/planning/infer-server-memory/).

- **Deployment**: `BUILD_INFER_SERVICE` = TRUE/1. Then `INFER_ECR_REPO_ARN` and `INFER_IMAGE_TAG`
  are **required** — `log.Fatal` if absent. Tuning: `INFER_EC2_INSTANCE_TYPE` (default
  `g6e.2xlarge`), `INFER_MEM_LIMIT_MB`, `INFER_ROOT_VOLUME_GB`, `INFER_DESIRED_COUNT` (an override: by default a new service is created at
  0 and an existing one keeps its scale),
  `INFER_AMI_NAME`/`_OWNER`/`_ROOT_DEVICE`, `JETS_INFER_PORT`, and the `OLLAMA_*` variables.
- **IAM / SG**: `InstanceRole` on the instances, `LifecycleLambdaRole` on the hook Lambda,
  `InstanceSG` on the ASG. Private-with-egress subnets, pinned to `AvailabilityZones()[0]`.
- **Security**: the 100 GiB model volume is **encrypted** and `RemovalPolicy_RETAIN`; instances are
  managed through SSM rather than SSH. Note that `InstanceSG` allows **:11434 ingress from
  `Peer_AnyIpv4()`** — inside the VPC, but not narrowed to the load balancer.
- **Integrations**: ECS capacity provider, EBS (re-attached on every launch by the hook Lambda), the
  ALB (extra listener on 11434), and `JETS_INFER_URL` injected into the UI, cpipes container and
  cpipes node Lambdas by `BuildELB`.

## Register Key Lambda (`registerKeyV2`)

Turns S3 object-created events into pipeline executions. The main ingest path, described step by step
in [How a file starts a pipeline](/docs/install/planning/ingest-data-flow/).

- **Deployment**: always built. Event filters use `JETS_s3_INPUT_PREFIX` and, when set,
  `JETS_SENTINEL_FILE_NAME` as a suffix filter; a second notification covers the schema-triggers
  prefix.
- **Site entry**: `JETS_REGISTER_KEY_LAMBDA_ENTRY` points this Lambda at a site handler — the stock
  one plus site-specific logic before registration — typically in a client workspace repository's
  `go/lambdas/`, and it **defaults to `lambdas/register_keys/register_keys_v2`**, so a stack that has
  never heard of the variable synthesises what it synthesised before (verified 2026-09-16 by an A/B
  synth: `JetstoreOneStack.template.json` and `.assets.json` are byte-identical with the variable
  unset, and setting it moves exactly four lines — `registerKeyV2`'s `aws:asset:path` and `S3Key`).
  Empty counts as unset. **It defaults rather than gates, and it is the second of the two that do**,
  the other being `JETS_CPIPES_NODE_LAMBDA_ENTRY` (see
  [Compute Pipes Lambdas](#compute-pipes-lambdas)); the three that gate a whole Lambda are
  `JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY` ([SQS Register Key Lambda](#sqs-register-key-lambda-optional)),
  `JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY` ([Run Reports Lambdas](#run-reports-lambdas)) and
  `JETS_API_GATEWAY_LAMBDA_ENTRY`
  ([Private REST API](#private-rest-api-and-api-gateway-lambda-optional)). The form follows from what
  the variable names: those three name a component only some sites deploy, and an absent entry here
  cannot mean "no register-key Lambda" because this is the main ingest path that every deployment
  runs.
- **IAM / SG**: **own generated role** with explicit `RdsSecret.GrantRead`,
  `SourceBucket.GrantReadWrite`, external-KMS grant, and `states:StartExecution` on the stack's
  state machines, by their ARN strings (`StateMachineArns`; on `*` until 2026-12-20).
  `VpcEndpointsSg` + `RdsAccessSg`, private subnets. 256 MB / 30 s.
- **Security**: no internet security group; S3 notification is the only invoke path.
- **Integrations**: S3 events, Aurora, Step Functions.

## SQS Register Key Lambda (optional)

Installation-specific ingest from an SQS queue.

- **Deployment**: `JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY` — a path to handler code **outside the
  `cdk/jetstore_one` directory**, typically a client workspace repo. The SQS trigger itself is added
  only when `EXTERNAL_SQS_ARN` is also set. `JETS_SQS_REGISTER_KEY_VPC_ID` selects the network:
  `JETSTORE_VPC_WITH_INTERNET_ACCESS`, `JETSTORE_VPC`, empty (no VPC), or an external VPC id — in
  which case `JETS_SQS_REGISTER_KEY_SG_ID` supplies the security group.
- **IAM / SG**: `LambdaExecutionRole`; security groups follow the VPC choice above.
- **Security**: SQS permissions are scoped to the single queue ARN; batch size 1.
- **Integrations**: SQS, Aurora, S3, Step Functions.

## Segmented EDI Pre-processor Lambda (optional)

Flattens segmented EDI files into one CSV file per record type before the normal registration
([Segmented EDI layout format](/docs/developer/engine/segmented-edi-layout/#the-pre-processor-lambda)).

- **Deployment**: `JETS_EDI_LAYOUTS_DIR`, the absolute path of the layouts in the image, `/edi_layouts`
  as `Dockerfile.compile_ws` installs them. Unset or empty builds nothing, and the synthesised template
  is the one it was before the Lambda existed (`build_edi_preprocess_lambda_test.go`). The Lambda is a
  `DockerImageFunction` from the per-workspace cpipes Lambda image (`CPIPES_LAMBDA_ECR_REPO_ARN` at
  `CPIPES_IMAGE_TAG`) with the entrypoint `/var/runtime/edi_preprocess`. `JETS_s3_EDI_PREFIX` (default:
  `/input` replaced by `/edi_input` in `JETS_s3_INPUT_PREFIX`) is where raw files land, and
  `JETS_s3_EDI_ERROR_PREFIX` (default `/edi_error`) where rejected ones go; the synth stops when any of
  these, the input prefix and the schema-triggers prefix is a string prefix of another.
  `JETS_EDI_MAX_FILE_MB` (default 2048) is the size above which a file is refused unread.
- **IAM / SG**: own generated role with `SourceBucket.GrantReadWrite` and the external-KMS grant; no
  database. `VpcEndpointsSg`, isolated subnets. 2048 MB, 10 GB ephemeral storage, 15 minutes.
- **Security**: the S3 notification on its own prefix is the only invoke path; tagged PHI and PII.
- **Integrations**: S3 only. Its outputs reach the register-key Lambda as any file under the input
  prefix does.
- **No Errors alarm yet**: the Lambda is not a field of `JetStoreStackComponents`, so
  `AddLambdaErrorAlarms` does not list it.

## Compute Pipes Lambdas

`CpipesNodeLambda`, `CpipesStartShardingLambda`, `CpipesStartReducingLambda`, and
`CpipesNativeNodeLambda`.

- **Deployment**: the first three always. `CpipesNativeNodeLambda` requires
  `DEPLOY_CPIPES_NATIVE` = TRUE/1 and is a **container image** function from
  `CPIPES_LAMBDA_ECR_REPO_ARN` + `CPIPES_IMAGE_TAG`, not a Go bundle.
  `JETS_CPIPES_LAMBDA_MEM_LIMIT_MB` sizes them; `CPIPES_DB_POOL_SIZE` and `TASK_MAX_CONCURRENCY`
  tune them.
- **Site entry**: `JETS_CPIPES_NODE_LAMBDA_ENTRY` points `CpipesNodeLambda` at a site main —
  the stock one plus a `compute_pipes` operator registration — and **defaults to
  `lambdas/compute_pipes/cp_node`**, so a stack that does not set it synthesises the template
  it synthesised before (verified 2026-09-12 by an A/B synth: the CloudFormation template is
  byte-identical with the variable unset, with `DEPLOY_CPIPES_NATIVE` off and on).
  `CpipesNativeNodeLambda` takes no such variable because a container-image function has no
  `Entry`; the other two plan a run rather than build a pipe graph, so there is nothing for a
  site operator to register in them.
- **IAM / SG**: `LambdaExecutionRole`; `VpcEndpointsSg` + `RdsAccessSg` + `InternetAccessSg`;
  isolated subnets; 15-minute timeout.
- **Security**: `InternetAccessSg` is present because notification endpoints may be external — this
  is the one compute path with outbound internet.
- **Integrations**: Aurora, S3, notification endpoints, the infer server when deployed.

## Status Update Lambda

Terminal state reporting for every state machine.

- **Deployment**: always built. 256 MB / 15 min.
- **IAM / SG**: `StatusUpdateLambdaRole`, its own since 2026-12-20 (it shared `LambdaExecutionRole`
  before): RDS secret read, read/write on the JetStore bucket, the `JETS_S3_KMS_KEY_ARN` key when
  set, `states:StartExecution` on the stack's state machines, the pipeline hold's read and
  `states:DescribeExecution` on the executions of the state machines;
  `VpcEndpointsSg` + `RdsAccessSg` + `InternetAccessSg`; private subnets.
- **Security**: the state machines are named by their ARN strings, built before the state machines
  exist, not by the state machines' attributes, which would be a circular dependency (the state
  machines invoke this Lambda). Until 2026-12-20 the grant was `StartExecution` on `*`, on the shared
  role, which keeps a `StartExecution` of its own, on the same ARN strings since that day.
- **Integrations**: Aurora, S3, Step Functions, notification endpoints.
- **Run manifest**: this Lambda is also where the run manifest is produced, for a compute pipes
  run that completed and for no other terminal status. It is written to
  `<JETS_s3_RUN_MANIFEST_PREFIX>/process_name=<p>/session_id=<s>/run_manifest.json`, a prefix of
  its own beside the stage (by default the input prefix with `/input` replaced by
  `/run_manifests`), and to `jetsapi.cpipes_execution_status.run_manifest_json`. **The document is a published contract and
  is specified in [Run manifest](/docs/developer/compute-pipes/run-manifest/)** — including what an absent manifest means, which is the
  part a consumer gets wrong.

## Run Reports Lambdas

`RunReportsLambda`, plus `CpipesRunReportsLambda` for installation-specific reporting.

- **Deployment**: `RunReportsLambda` unless both `JETS_SKIP_REPORTS_SM` and
  `JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY` are set; `CpipesRunReportsLambda` requires
  `JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY` (again a path outside the `cdk/jetstore_one` directory), and
  `cpipesSM` uses it in place of `RunReportsLambda` when it exists (`buildCpipesSMInternal`,
  `stack/build_cpipes_sm.go`).
- **IAM / SG**: `LambdaExecutionRole` plus an explicit `s3:GetObjectAttributes` statement scoped to
  the JetStore bucket; `VpcEndpointsSg` + `RdsAccessSg`; **isolated** subnets. 3072 MB, 4 GiB
  ephemeral storage.
- **Security**: no internet SG; isolated subnets.
- **Integrations**: Aurora, S3.

## Purge Data Lambda (optional)

Deletes sessions past the retention window, and the agentic rows nothing still held stands for.

- **What goes with a session**: every row of it, in every table, the detectors' readings of it
  (`jetsapi.anomaly`), shadow triage's verdicts on its runs (`jetsapi.run_finding`) and the record
  of its findings joined to an incident on another session (`jetsapi.incident_join`) included,
  except its **input registrations**: its `jetsapi.input_registry` rows are **marked deleted**
  (`deleted_at` set) and kept, so a run that read the session, live or archived, still resolves its
  input (the schema provider of its main input, its client, org and object type), and a later
  registration of a file it registered first is still known to be re-processing. A marked row is no
  longer a registration: the *Data Registry* tab, a pipeline start, a resubmission and the purge's own
  choice of sessions and tables read the view `jetsapi.input_registry_live`, the rows not marked. The
  log counts them under `Session purge:` as `input_registry rows marked deleted`. On a database the
  migration has not reached, where the column does not exist, they are deleted as before.
  Its incidents are not deleted with it: a feed or process that keeps failing the same way has one
  incident, on its first delivery or run, and later ones join it, so deleting the incident with its
  first session would raise a second one for the same fault.
- **What a session leaves**: for each file the session registered first, a row of
  `jetsapi.purged_delivery` with the feed's table, the file key and that first registration's
  arrival, written in the deletion's transaction by the purge and by a user's *Delete* alike. The
  feed checks read it so that a later registration of the same file stays re-processing rather than
  becoming the file's delivery (see
  [Feed content checks](/docs/user/concepts/feed-content-checks/#what-counts-as-a-delivery-and-how-re-processing-is-reported)).
  The log counts them under `Session purge:`, as first registrations of files recorded, and a dry
  run counts the ones it would record. A reset of the domain tables empties the table.
- **How long that record is kept**: **twice `RETENTION_DAYS`, counted from the file's first
  arrival** (`first_arrival`, the arrival the feed checks read, not the time the row was written).
  The first registration itself goes about one `RETENTION_DAYS` after the arrival, so the record
  outlives it by about one more. Each run deletes the older rows, before the session deletions, and
  logs `Purged N records of deleted first registrations from jetsapi.purged_delivery`; a dry run
  logs the count and deletes nothing, and a database without the table is left alone. **Once a
  file's record is gone, its earliest surviving registration, if any, is read as its delivery**: a
  file re-sent, or re-processed, more than twice `RETENTION_DAYS` after its first delivery is judged
  a new delivery. A row costs about 0.5 KB with its index (measured on PostgreSQL 16: 507 MB for a
  million rows with file keys of about 120 characters); before 4.1.24 the rows were never deleted.
- **When a marked registration goes**: once **no run refers to it**. Each run, after it purges the
  archived runs older than 180 days, deletes every `input_registry` row marked deleted that no row of
  `pipeline_execution_status` or `pipeline_execution_status_archive` names, by its session
  (`input_session_id`), its key (`main_input_registry_key`) or among `merged_input_registry_keys`,
  and logs `Purged N input_registry rows marked deleted that no run refers to`. So a marked row lasts
  as long as the last run that read it, at most the archive's 180 days after that run was last
  updated, and one no run read goes at the next run. A row not marked is never touched by this. One
  statement does it, and no run can start from a marked row: a start and a resubmission read only
  the live registrations, and a registration is marked only when its session's deletion commits,
  after which a start that reads the session is refused. A dry run counts the rows in the
  transaction it rolls back, after the archive purge it would make. A database without the column
  has nothing marked, and the step does nothing.
- **When a coordinator map goes**: its rows (`jetsapi.pipeline_coordinator_map`, `_map_items`,
  `_lock`) go with the last of its sessions, never while a run of the map is pending or submitted.
  After the session deletions, each run also deletes a map no session refers to (one whose first
  step failed to register, having registered nothing) once it was registered more than
  `RETENTION_DAYS` ago, and a lock whose map is gone, and logs `Purged N coordinator map rows and N
  lock rows no session refers to`; a dry run counts them in the transaction it rolls back. See
  [the coordinator map](/docs/install/planning/ingest-data-flow/) for the rule.
- **When an incident goes**: after the sessions, in the same run, the purge deletes each incident no
  session it stands for is still held: its own session is gone (no registration, run, input or
  reading left) and no delivery or run still held is placed in it. Its hypotheses, remediations,
  events and recorded joins go with it, one transaction per incident. A person's verdict goes with
  its incident, so read verdicts before their incidents' sessions age out.
- **The agent's audit trail** (`jetsapi.agent_audit`, `agent_run`, `approval_event`,
  `change_proposal`) is kept by default. `AGENT_AUDIT_RETENTION_DAYS` sets a retention of its own:
  whole runs of `agent_audit` whose latest row is older go, the append-only guard lifted for the
  deletion and restored in the same transaction (the database user must own the table, or the
  table is kept and the log says so); `agent_run` rows older, once their audit rows have gone; and
  `approval_event` rows decided before it. `change_proposal` has no timestamp and is always kept.
  A value that is not a whole number of days, 1 or more, refuses the run, recorded as the purge
  job's failure, as a bad `RETENTION_DAYS` is.
- **Table data on a clock of its own**: `DOMAIN_TABLES_RETENTION_DAYS` deletes a session's table
  data earlier than the session, for an installation that keeps no member data longer than it must.
  Unset or empty, it is `RETENTION_DAYS`, and the purge does what it did before the variable
  existed. Set below `RETENTION_DAYS`, each run, after the session deletions and under the same
  deadline, takes every registered session older than it and not deleted whole that run, and
  deletes the session's rows from **every domain table** (each table named in
  `input_registry.table_name`, the data a pipeline wrote and a file's staging table alike) and from
  **`jetsapi.process_errors`**, whose rows carry the encoded rules session and messages that can
  quote a value. One transaction per session; a session with a pending or submitted run on it, or
  reading it, is left for the next run. **A profiled feed's claim rows are held until they are
  summarised**: a session with rows in a table some feed profile names as its `claim_set.table` is
  left for the next run, counted as held, while no `jetsapi.claim_set_summary` row names it and no
  `feed_detect` run that read its feed has started since the session's rows were loaded and ended
  ok; a run that has, and wrote no summary for it, never will, so the session is released, unless
  the feed's source configuration was saved after that run, when it waits for the next. A
  `-dry-run` releases nothing, a run limited by `-client` or `-profiles` releases only the sessions
  whose feeds it read under their stored profiles, and a run given an `-as-of` in the past only
  those loaded before it (see [What a limited run releases](/docs/install/how-to/run-the-feed-checks/#what-a-limited-run-releases)).
  The hold never lasts past
  `RETENTION_DAYS`, when the session is deleted whole as before, and an installation without the
  agentic layer's summary table holds nothing. Everything else stays until `RETENTION_DAYS`: the session's
  registration and input registry rows, its runs and their details, its agentic rows and the
  summary the agentic layer keeps of a delivery (`jetsapi.claim_set_summary`, deleted with the
  session). The session is then marked, `session_registry.table_data_purged_at`, shown as *Table
  Data Purged At* on the *Session Registry* tab, and never selected again. A value above
  `RETENTION_DAYS` is capped to it and the cap logged; a value that is not a whole number of days, 1
  or more, refuses the run, recorded as the purge job's failure.
- **What a short table-data clock costs**: no pipeline reads a table (its inputs are files, stages
  and memory), so pipelines are unaffected. What reads the rows is people and reports: a report run
  again on a session whose table data is gone, or a look at its rows from the Query Tool or the
  *Process Errors* screen, finds none. Run a session's reports before its table data ages out.
- **Dry run**: unless `PURGE_DRY_RUN` is exactly `false`, the purge logs what it would delete, the
  table data, the incidents, the audit rows, the `purged_delivery` records, the archived runs and
  the marked registrations included, and deletes nothing. The log opens with both
  clocks, and has one line per table under `Session purge:`, `Table data purge:` (lines
  `table data: N rows from T`, and the sessions held for a summary), `Incident retention:` and `Agent audit retention:`.
- **Preview from the UI** (since release 4.1.27): the *Session Registry* tab's *Preview Purge* runs
  the same dry run in the apiserver, on demand, and shows these lines; it does not invoke the
  Lambda, so the apiserver's role needs nothing new. The UI service is given `RETENTION_DAYS`,
  `DOMAIN_TABLES_RETENTION_DAYS` and `AGENT_AUDIT_RETENTION_DAYS` from the same deploy variables as
  the Lambda. A preview is a dry run whatever `PURGE_DRY_RUN` says, records no failure of the purge
  job, runs one at a time per apiserver, and starts sessions for 45 seconds and incidents for 15
  more, where the Lambda has 12 minutes and one more; what it does not reach it reports as not
  reached before the deadline. Its dry run holds the row locks of the sessions it reaches until it
  ends, so a scheduled run or a *Delete* reaching one of those rows waits for it.
- **Deployment**: `RETENTION_DAYS` non-empty. `PURGE_DATA_SCHEDULED_HOUR_UTC` sets the daily
  EventBridge cron hour, default 7 UTC.
- **IAM / SG**: **own generated role** with `RdsSecret.GrantRead`; `VpcEndpointsSg` + `RdsAccessSg`;
  isolated subnets. 128 MB / 15 min.
- **Security**: least-privilege by construction — it reads one secret and talks to the database.
- **Integrations**: Aurora, EventBridge.

## Secret Rotation Lambda

Rotates all four secrets.

- **Deployment**: always built. `JETS_SECRETS_ROTATION_DAYS` sets the interval, default **30 days**,
  applied to `RdsSecret`, `ApiSecret`, `AdminPwdSecret` and `EncryptionKeySecret`.
- **IAM / SG**: **own generated role**, with `GrantRead` **and** `GrantWrite` on the RDS secret;
  `VpcEndpointsSg` + `RdsAccessSg`; private subnets. 128 MB / 3 min.
- **Security**: `RotateImmediatelyOnUpdate: false` on every schedule, so a stack update does not
  rotate credentials underneath running tasks.
- **Integrations**: Secrets Manager, Aurora. A failed step is also written to
  `jetsapi.reported_event` (source `rotate_secret`); see
  [Rotate secrets](/docs/install/how-to/rotate-secrets/#when-a-rotation-fails).

## Private REST API and API Gateway Lambda (optional)

- **Deployment**: three variables, all required together — `JETS_API_GATEWAY_LAMBDA_ENTRY` (handler
  path), a resolved API Gateway VPC endpoint (`JETS_API_GATEWAY_VPC_ENDPOINT_ID` when the VPC is
  imported), and `JETS_API_GATEWAY_EXEC_ROLE_NAME`. Missing any one logs an error and **returns
  without building the API**. A role name IAM would refuse stops the synth; a valid one names
  `JetsApiExecutionRole` verbatim, and must be unique in the account. Optional: `JETS_API_GATEWAY_EXTERNAL_ROLES_ARN`,
  `JETS_API_GATEWAY_RESOURCE_POLICY_JSON`, `JETS_API_GATEWAY_DEPLOY_TEST_LAMBDA`,
  `JETS_API_GATEWAY_CODECOMMIT_REPO_ARN`, `JETS_API_GATEWAY_LAMBDA_ASSUME_ROLE_ARN`.
- **IAM / SG**: Lambda uses `LambdaExecutionRole` with `VpcEndpointsSg` + `RdsAccessSg` +
  `InternetAccessSg`. Callers assume `JetsApiExecutionRole`; a separate `TestLambdaExecutionRole`
  exists only when the test Lambda is deployed.
- **Security**: `EndpointType_PRIVATE`; `AuthorizationType_IAM` as the default method option; a
  resource policy that **allows only** the system role through the named VPC endpoint and carries an
  explicit **`Deny` to `AnyPrincipal`** for any other `sourceVpce`; access logs, execution logs,
  metrics and tracing all enabled on the stage.
- **Integrations**: Lambda proxy, Aurora, optionally CodeCommit and a cross-account assume role.

## State machines

| Machine | Built when | Shape |
|---|---|---|
| `cpipesSM` | always | start sharding → sharding map → start reducing → reducing map → run reports → status update |
| `cpipesNativeSM` | `DEPLOY_CPIPES_NATIVE` | same shape, native-image node Lambda |
| `reportsSM` | unless `JETS_SKIP_REPORTS_SM` | run-reports Fargate task → status update; 1-hour timeout |

- **IAM / SG**: CDK-generated roles per machine, plus an explicit `ecs:RunTask` statement scoped to
  the task definition ARN — added because a state machine must be allowed to run *all revisions* of
  a task definition. The compute pipes machines' roles hold no data grant since 2026-12-20, no
  bucket, no secret and no KMS key: a state machine reads no object and no secret (see
  [The state machines' roles](/docs/install/planning/network-and-security/#the-state-machines-roles)).
- **Security**: ECS tasks run in isolated subnets with `AssignPublicIp: false`; every failure path is
  caught by `MkCatchProps` and routed to the status-update Lambda, so failures are recorded rather
  than silent. An execution that times out or is stopped is not a failure of any task, and reaches
  the status-update Lambda by the execution end rule instead (*Operations*, below). Execution
  logging goes to a dedicated log group with 3-month retention.
- **Integrations**: ECS, Lambda, Aurora (through the tasks).

## Load balancer and WAF

- **Deployment**: always built. `JETS_ELB_MODE` (`public` or private/empty) chooses subnets and
  scheme; `JETS_ELB_INTERNET_FACING` and `JETS_CERT_ARN` are **required** when public;
  `JETS_ELB_NO_ALL_INCOMING` creates a restricted-egress ELB security group; `JETS_UI_PORT` sets the
  listener port.
- **IAM / SG**: no role. Default CDK-managed security group unless `JETS_ELB_NO_ALL_INCOMING=true`.
- **Security**: public mode uses **HTTPS with `SslPolicy_TLS13_EXT1`**; private mode is HTTP inside
  the VPC. `XAmznTlsVersionAndCipherSuiteHeaders` enabled. A WAFv2 web ACL with
  `AWSManagedRulesCommonRuleSet` is associated with the ALB — note `SizeRestrictions_BODY` is
  overridden to **Count**, so large request bodies are recorded rather than blocked. Health check
  path `/healthcheck/status`; the infer listener uses `/` because Ollama serves no such route.
- **Integrations**: ECS service targets (UI on container port 8443, infer on 11434), CloudWatch
  metrics, WAF.

## Data resources

- **S3 bucket**: created by the stack unless `JETS_BUCKET_NAME` names an existing one. When created:
  `BlockPublicAccess_BLOCK_ALL`, versioned, server access logs under `AccessLogs/`,
  `DisallowPublicAccess()`, and `RemovalPolicy_DESTROY` with `AutoDeleteObjects`. An **imported**
  bucket is never destroyed. `EXTERNAL_BUCKETS` and `EXTERNAL_S3_KMS_KEY_ARN` extend read/write and
  KMS grants to third-party buckets; a name in `EXTERNAL_BUCKETS` that is not a bucket stops the
  synth (see [Required variables](/docs/install/reference/required-variables/)). No lifecycle rule
  is set unless `JETS_S3_LIFECYCLE_JSON` is; see [Bucket lifecycle rules](#bucket-lifecycle-rules-optional).
- **Aurora Serverless v2 Postgres**: isolated subnets, `StorageEncrypted`, `DeletionProtection`,
  parameter `rds.force_ssl=1`, CloudWatch `postgresql` log export with 3-month retention, credentials
  in a rotated `DatabaseSecret`. Version from `JETS_DB_VERSION` (`major.minor`, default 15.10), or
  the deployed cluster's when Aurora has upgraded it past that; maintenance window from
  `JETS_DB_MAINTENANCE_WINDOW` ([Upgrade the database](/docs/install/how-to/upgrade-the-database/)); capacity from `JETS_DB_MIN_CAPACITY` / `JETS_DB_MAX_CAPACITY` (0.5 / 6).
- **Secrets**: `apiSecret` (15 chars, JWT signing), `adminPwdSecret` (15), `encryptionKeySecret`
  (32, punctuation excluded), plus the RDS `DatabaseSecret`. All four are on the same rotation
  schedule.
- **VPC**: `RestrictDefaultSecurityGroup: true` and **flow logs on all traffic**.

## Bucket lifecycle rules (optional)

Expires objects of the JetStore bucket by key prefix, from `JETS_S3_LIFECYCLE_JSON`. Without a rule,
what a pipeline leaves under the stage prefix is kept for ever.

- **The value** is a JSON object from an object-key prefix to an expiration in whole days:
  `{"jetstore/stage/process_name=": 15, "jetstore/output/": 90}`. Keys are taken **verbatim** and S3
  matches them as plain prefixes, so a folder's prefix should end in `/`: `jetstore/in` also matches
  `jetstore/input/`. A value that is not an object of positive whole numbers, a key that is empty,
  starts with `/`, has leading or trailing whitespace or is given twice, or more than 1000 entries (S3's
  limit for a bucket) stops the synth with a message naming the variable (`S3LifecycleRulesFromEnv`,
  `cdk/jetstore_one/stack/s3_lifecycle.go`; the parser is `ParseRules` in `jets/s3lifecycle`).
- **Unset, empty or `{}`, the deployment sets nothing**: the bucket's lifecycle configuration is left
  as it is, and the template is the one the stack synthesised before the variable existed. A site
  that manages its bucket's rules itself leaves it unset.
- **Each rule** has the ID `jetstore<JETS_STACK_SUFFIX>-<n>`, numbered in the sorted order of the
  prefixes, is enabled, is filtered by the prefix, expires current objects after the days given,
  expires noncurrent versions 1 day after they become noncurrent, and removes the parts of a multipart
  upload not completed after 7 days. **The bucket is versioned when the stack creates it**, so an
  expiration there makes the object a noncurrent version under a delete marker, and the
  noncurrent-version expiration removes it a day later; on an unversioned bucket that part of the
  rule has nothing to act on.
- **A created bucket** (`JETS_BUCKET_NAME` unset) carries the rules in its own `LifecycleRules`, set by
  CloudFormation with the bucket.
- **An imported bucket** (`JETS_BUCKET_NAME` set), which CloudFormation cannot configure, gets a custom
  resource, `JetStoreBucketLifecycle` (`Custom::S3BucketLifecycle`), backed by the Go Lambda
  `S3LifecycleLambda` (`cdk/jetstore_one/lambdas/s3_lifecycle`), bundled like the stack's other Go
  Lambdas, with its own role and a log group kept three months. The Lambda runs outside the VPC: it
  calls S3's API and answers CloudFormation, and needs nothing in the VPC. A bucket policy that
  refuses requests not made through a VPC endpoint refuses it too, and the deployment fails and rolls
  back.
- **It changes only its own rules.** S3 replaces a bucket's whole lifecycle configuration on every
  write, so the Lambda reads the configuration, removes the rules whose ID is this stack's prefix
  (`jetstore<JETS_STACK_SUFFIX>-`) followed by digits, adds the rules of the value, and writes it back.
  **Every other rule is written back exactly as it was read**: the site's own rules, and the rules of
  another stack on the same bucket, whose suffix gives them another prefix. On a Delete it removes its
  own rules and, when no rule is left, deletes the configuration. A merge that would leave more than
  1000 rules on the bucket is refused, and the deployment fails and rolls back.
- **IAM**: `s3:GetLifecycleConfiguration` and `s3:PutLifecycleConfiguration` on the bucket's ARN only
  (deleting the configuration is authorised by the second), and the basic execution role's log
  permissions. `cdk/bootstrap_aws` is unchanged: the deploy role only assumes the CDK roles, and the
  CDK execution role creates the Lambda and its role. **A site whose CDK bootstrap narrowed the
  execution policy must let it create a Lambda function and an IAM role.**

**When the Lambda runs.** Only during `cdk deploy`, and only when CloudFormation sees the custom
resource change:

- **Create**, on the first deployment that sets the variable;
- **Update**, when its value changes (the rules are compared in a canonical form, so other spacing or
  key order is not a change), or when the bucket or the stack suffix does;
- **Delete**, when the variable is unset, `JETS_BUCKET_NAME` is unset, or the stack is destroyed.

A redeployment with the value unchanged does not run it. So **a rule of this stack's edited by hand
stays edited until the value changes**, and one deleted by hand stays deleted; there is deliberately
no setting that rewrites the rules on every deployment. The read and the write have no conditional
form: **do not edit the bucket's lifecycle rules by hand while a deployment is running**, or the edit
may be lost. A call that fails fails the deployment, and the rollback runs the Lambda again with the
previous value, which restores the previous rules.

**Two cautions about what to expire.**

- **Expiring the input prefix** makes the files under it impossible to resubmit once they are gone: a
  registration in the database still names the file, and the file is no longer there.
- **Expiring a domain entity's prefix sooner than a pipeline's lookback** makes that pipeline read
  fewer periods than it is configured for, with no error: the older files are simply not found.

**Run manifests are not under the stage prefix.** They are written under `JETS_s3_RUN_MANIFEST_PREFIX`
(default: the input prefix with `/input` replaced by `/run_manifests`), so a rule on
`<stage>/process_name=` does not reach them.

## Operations

- **Alarms** (`jetstore_alarms.go`): pipeline failures (`autoLoaderFailed`, `autoServerFailed`), state
  machine executions timed out or stopped, ELB
  target response time / 5XX / unhealthy hosts, and RDS disk queue depth, CPU (above
  `JETS_CPU_UTILIZATION_ALARM_THRESHOLD` percent, default 60), serverless capacity and freeable memory. Each fires an SNS action only when `JETS_SNS_ALARM_TOPIC_ARN` is set.
- **Failed-run alarms** (`AddJetStoreAlarms`, `jetstore_alarms.go`): `autoLoaderFailed` and
  `autoServerFailed`, each plus the stack suffix, fire when the status update records a run as
  `failed`: `autoLoaderFailed` for a loader run (the `Jets_Loader` pipeline, which loads a file into
  its staging table), `autoServerFailed` for every other pipeline run, whoever started it. Either
  alarm goes to `ALARM` within the five-minute period the run fails in, on one failed run, and
  returns to `OK` at the first period with none. The run's failure details are on the run, in the
  UI. The status update Lambda writes the metric, a count of 1 in namespace `JetStore/Pipeline`
  with no dimension, as a line of [embedded metric format](https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/CloudWatch_Embedded_Metric_Format_Specification.html)
  in its log, from which CloudWatch Logs extracts it; the Lambda needs no
  `cloudwatch:PutMetricData`. The names reach the Lambda in `JETS_LOADER_FAILED_METRIC` and
  `JETS_SERVER_FAILED_METRIC`. A metric not written is logged and the run's status is recorded all
  the same. **Before 2026-12-19 neither alarm could fire**: their metrics were written by the loader
  and the rules server, both removed in release 3.1.0, and even then with dimensions the alarms do
  not name. A run that fails before the status update runs, or whose status update fails, raises
  `StatusUpdateLambdaErrors` instead (below), and a run whose state machine execution timed out or
  was stopped raises the state machine alarms (below).
- **Lambda error alarms** (`AddLambdaErrorAlarms`, `jetstore_alarms.go`): one alarm on the `Errors`
  metric of each Lambda that runs unattended and whose failure nothing else records, named
  `<field>Errors` plus the stack suffix (`PurgeDataLambdaErrors`, for one). It fires on any error:
  the sum is 1 or more in one period, and a period with no invocation does not count. These alarms
  are for failures that leave no row in the database, because the Lambda stopped before reaching
  it, at a setting it reads at start-up, or because the database itself was unreachable. The alarm
  names the Lambda; its log group holds the error.

  | Lambda | Triggered by | Period |
  |---|---|---|
  | `PurgeDataLambda` (only when `RETENTION_DAYS` is set) | the daily schedule | 1 hour |
  | `SecretRotationLambda` | each secret's rotation schedule | 1 hour |
  | `RegisterKeyV2Lambda` | S3 object events | 5 minutes |
  | `SqsRegisterKeyLambda` (only when built) | the SQS queue | 5 minutes |
  | `StatusUpdateLambda` | the state machines | 5 minutes |
  | `InferLifecycleHookLambda` (only with the infer server) | an infer instance launching | 5 minutes |

  A scheduled run that fails is retried twice by Lambda within a few minutes, so its period is an
  hour: the run and its retries make one notification, and the alarm stays in `ALARM` for the rest
  of the hour.

  **Not alarmed, and why.** The compute pipes state machine runs its Lambdas (the sharding and
  reducing starters, the node Lambdas, and the run-reports Lambda) under a catch that routes any
  failure to the status update, which records it in `pipeline_execution_status`. An alarm on them
  would notify on every routine pipeline failure, such as a bad input file. The status update is
  alarmed instead: if it fails, nothing records the run's failure. The API Gateway Lambda has no
  alarm because its caller receives the error.

  **Set `JETS_SNS_ALARM_TOPIC_ARN`.** Without it these alarms, like the others, exist and change
  state in the CloudWatch console but notify nobody, and a failure that left no row in the database
  is then seen only by someone reading the Lambda's log.
- **State machine alarms** (`AddStateMachineAlarms`, `jetstore_alarms.go`, since 2026-12-20): two
  alarms on each state machine the stack builds, one on its `ExecutionsTimedOut` metric and one on
  its `ExecutionsAborted` metric (namespace `AWS/States`, dimension `StateMachineArn`), named
  `<field>ExecutionsTimedOut` and `<field>ExecutionsAborted` plus the stack suffix
  (`CpipesSMExecutionsTimedOut`, for one). Each fires on one such execution in a five-minute
  period, and a period with none does not count.

  | State machine | Field | Built | Timeout |
  |---|---|---|---|
  | `cpipesSM` | `CpipesSM` | always | `JETS_CPIPES_SM_TIMEOUT_MIN`, 60 minutes by default |
  | `cpipesNativeSM` | `CpipesNativeSM` | with `DEPLOY_CPIPES_NATIVE` | the same |
  | `reportsSM` | `ReportsSM` | unless `JETS_SKIP_REPORTS_SM` | 1 hour |

  They are for the one way a run ends that the status update does not see. Each task of a state
  machine routes its own failure to the status update, but an execution that runs past the state
  machine's timeout, or that is stopped (`StopExecution`, from the console or the API), ends where
  it is, so no task runs the status update. Since 2026-12-20 the execution end rule (below) runs it
  instead, and the run is recorded `failed`; before then it stayed `submitted` until it was marked
  `timed_out`, with no failed-run metric. The execution's history, in the Step Functions console,
  says where it stopped. Like the other alarms, they notify only when `JETS_SNS_ALARM_TOPIC_ARN` is
  set, and a spoke publishes their states to its hub.
- **Execution end rule** (`AddExecutionEndRule`, `execution_end_rule.go`, since 2026-12-20): an
  EventBridge rule on the default bus, `stateMachineExecutionEnded` plus the stack suffix, on the
  *Step Functions Execution Status Change* events of the state machines the stack builds whose
  status is `TIMED_OUT` or `ABORTED`. Its target is `StatusUpdateLambda`, which reads the run from
  the execution's input and records it `failed`, with failure details saying whether the execution
  timed out or was aborted and naming it, and `failure_source` `execution_status`. The failed-run
  metric is written, so `autoLoaderFailed` fires for a loader run and `autoServerFailed` for any
  other. A run no longer `submitted` is left as it is. The rule is always built; it needs no
  setting. It comes with one IAM statement on `StatusUpdateLambdaRole`, the role of
  `StatusUpdateLambda` alone (on `LambdaExecutionRole`, which the stack's other Lambdas share, until
  2026-12-20): `states:DescribeExecution` on the executions of those state machines, to read an
  input too large for its event. The first look for pending pipelines (hourly in the apiserver, and at each
  status update) still marks `timed_out` a run left `submitted` ten minutes past its state
  machine's timeout (`StartPendingTasks`): `JETS_CPIPES_SM_TIMEOUT_MIN` for `cpipesSM` and
  `cpipesNativeSM`, the hour for `reportsSM`. With the rule, that is only a run whose event could
  not be recorded. [Timed-out and aborted runs](/docs/developer/architecture/timed-out-and-aborted-runs/)
  describes the path.
- **Secret rotation failures** (`AddSecretRotationFailedRule`, `jetstore_alarms.go`, since
  2026-12-17): an EventBridge rule on the default bus, `secretRotationFailed` plus the stack suffix,
  that sends each `RotationFailed` event Secrets Manager logs for one of the stack's four secrets to
  the alarm topic. It is built only
  when `JETS_SNS_ALARM_TOPIC_ARN` is set. It is for a rotation that fails before
  `SecretRotationLambda` runs (Secrets Manager unable to invoke it, for a permission, throttling or a
  deleted function), which leaves no row in the database and no `Errors` datapoint. A step that fails
  inside the Lambda also fails the rotation, so it notifies twice, by this rule and by
  `SecretRotationLambdaErrors`. What AWS's documentation settles, and what it does not:

  - `RotationFailed` is an entry Secrets Manager writes to CloudTrail *when rotation fails*, with
    detail-type `AWS Service Event via CloudTrail`
    ([CloudTrail entries for Secrets Manager](https://docs.aws.amazon.com/secretsmanager/latest/userguide/cloudtrail_log_entries.html));
    the events Secrets Manager sends to EventBridge itself are `Secret Label Updated` only
    ([Secret event notifications](https://docs.aws.amazon.com/secretsmanager/latest/userguide/secret-event-notifications.html)).
    The rule matches `source` `aws.secretsmanager`, that detail-type, `eventSource`
    `secretsmanager.amazonaws.com`, `eventName` `RotationFailed`, and the secret (below).
  - **It needs a CloudTrail trail that is logging in the account.** An event with a CloudTrail
    detail-type reaches EventBridge only then
    ([AWS service events delivered via AWS CloudTrail](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-service-event-cloudtrail.html)),
    and on a best-effort basis
    ([AWS Secrets Manager events](https://docs.aws.amazon.com/eventbridge/latest/ref/events-ref-secretsmanager.html)).
    The stack creates no trail; `aws cloudtrail describe-trails` and `get-trail-status` say whether
    the account has one.
  - **It matches the stack's four secrets only (since 2026-12-19)**, on
    `detail.additionalEventData.SecretId`, each secret by its full ARN. The documentation names no
    field of the entry that holds the secret, and a pattern on a field the event does not carry
    matches nothing without a word, so until then the rule sent a rotation failure of any secret in
    the account and region. A `RotationFailed` entry read from a deployed stack's CloudTrail event
    history on 2026-12-17 names the secret's ARN in that field. The stack creates all four secrets,
    so it holds their full ARNs and matches them exactly. The message is the whole event.
  - The documentation does not list what causes a `RotationFailed`; that a Lambda Secrets Manager
    could not invoke raises one is a reading of *when rotation fails*. The CloudTrail console's
    *Event history* keeps 90 days of events, so a stack whose rotations failed shows the entries:
    filter on event name `RotationFailed`.

  **The topic is imported, so the stack does not change its policy.** The rule's target publishes
  with an IAM role of its own, which the stack creates and grants `sns:Publish` on the topic
  (EventBridge accepts a role or a resource-based policy for an SNS target,
  [Using resource-based policies for Amazon EventBridge](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-use-resource-based.html)).
  For a topic in the stack's account, without encryption, nothing else is needed. The topic's owner
  must allow more in two cases: **a topic encrypted with a customer managed KMS key** needs that
  key's policy to let the role use the key (`kms:GenerateDataKey*` and `kms:Decrypt`), and **a topic
  in another account** needs a statement in its policy allowing the role `sns:Publish`.
- **Bastion host**: built only when `BASTION_HOST_KEYPAIR_NAME` is set. Public subnet, SSH from
  `Peer_AnyIpv4()`, allowed to reach Aurora on 5432. Tagged PHI/PII `false`.
- **Tagging**: `JETS_TAG_NAME_PHI` / `_PII` / `_DESCRIPTION` enable per-resource tags;
  `JETS_TAG_NAME_OWNER` / `_PROD` and `JETS_STACK_TAGS_JSON` apply stack-wide. Tag names are read in
  two places — `jetstore_one.go` and the `init` function of `stack/jetstore_vpc.go` — so a new
  taggable resource needs the same `if … != nil` guard the others have.

## Agentic detection task (optional)

The agentic layer's detectors and its shadow-mode triage, run daily
(`stack/build_agentic_detect.go`). One Fargate task with three containers in order:
`cbooter anomaly_detect -since 26h` writes `jetsapi.anomaly` for the runs, then
`cbooter feed_detect -since 26h` writes it for every client's feeds (see
[Run the feed checks](/docs/install/how-to/run-the-feed-checks/)), then
`cbooter shadow_triage -since 26h` classifies the runs and the sessions carrying a feed anomaly,
writes `jetsapi.incident` and `jetsapi.hypothesis` in shadow mode (nothing past `diagnosed`, nothing
to `jetsapi.remediation`), and ends with its attestation that nothing acted. A finding that belongs to
an incident already raised for the same feed or process joins it, and `jetsapi.incident_join` records
the incident, the finding's session and locus, when triage joined it (`joined_at`) and the date the
finding carries (`finding_dated_at`, in the past after a backfill). **It is a record only**: the
Incidents screen, the feed summaries and triage itself work out membership afresh each time and never
read it. A join that could not be recorded is logged as a warning and counted in the run's summary as
`joinsNotRecorded`, and stops nothing. It triages at most the 200 newest runs and the 200 newest
sessions carrying a feed anomaly, and counts the rest as `runsLeftOut` and `feedSessionsLeftOut` (see
[When a day has more runs than triage reads](/docs/install/how-to/run-the-feed-checks/#when-a-day-has-more-runs-than-triage-reads)).

- **Deployment**: `JETS_AGENTIC_DETECT_HOUR_UTC` set to an hour, 0 to 23; unset or empty builds
  nothing, and any other value stops the synth. 1024 MiB / 512 CPU. Image `JetStoreImage`, which
  carries the three binaries (`dockerfiles/Dockerfile.ui_service`). They read the execution record,
  and `feed_detect` also reads the feeds' registrations and, in aggregate inside the database, each
  delivery's claims; all three write `jetsapi` only. The tables arrive with the apiserver's start-up
  migration.
- **Tags**: because `feed_detect` reads member-level tables, the task definition carries the PHI and
  PII tags set to `true`, and a description, when `JETS_TAG_NAME_PHI`, `JETS_TAG_NAME_PII` and
  `JETS_TAG_NAME_DESCRIPTION` are set. The log group is not tagged: no command logs a member value.
- **Order**: each container waits for the one before it to **complete**, not to succeed.
  `feed_detect` exits non-zero when one feed's checks fail, after judging and writing the others.
  Anomalies are optional evidence to triage, so a detector failure costs corroboration and not the
  incidents. Triage runs last so that the day's feed anomalies become incidents the same day. The
  task's exit status is triage's; a detector's failure is on its own row of the Detection screen.
- **Window**: 26 hours on a daily schedule, overlapping on purpose. Both commands are idempotent
  over the overlap: an anomaly is written once per detector generation, and an incident is keyed
  on its session and locus. The feed checks read every client; a feed with no profile is reported
  as not judged.
- **IAM / SG**: `EcsTaskExecutionRole` + `EcsTaskRole`, the RDS secret as `JETS_DSN_JSON_VALUE`;
  an events role generated for the rule's `ecs:RunTask`; `VpcEndpointsSg` + `RdsAccessSg`;
  isolated subnets, no public IP.
- **Security**: `ReadonlyRootFilesystem: true` on every container. No workspace is copied:
  cbooter requires no `WORKSPACES_*` variable for these three commands (`needsWorkspace`,
  `jets/cmds/cbooter/main.go`).
- **Running it now**: the IDE's **Detection** screen (gated on `agent_supervision`) has *Run
  detection now*, which starts this task through the apiserver with a window of 26 hours to 90
  days, and lists every recorded run (`jetsapi.agentic_detection_run`, written by the three commands
  themselves) with what each found, and what ECS says about a task that has not recorded its end.
  For that the stack sets `JETS_AGENTIC_DETECT_*` on the UI container and grants the shared
  `EcsTaskRole` `ecs:RunTask` on this task definition in this cluster, `ecs:DescribeTasks` on
  this cluster's tasks, and `iam:PassRole` on the two ECS roles. The daily rule passes
  `JETS_AGENTIC_DETECT_TRIGGER=schedule`, so a run says how it was started.
- **Running it by hand** otherwise: the stack outputs `AgenticDetectTaskDefinitionArn`. Use it
  with `aws ecs run-task`, the cluster, and the isolated subnets and the two security groups above.
  Override a container's `command` to change the window, for example `["-since","720h"]`. Such a
  run records itself with trigger `command`.
- **Integrations**: Aurora, EventBridge, CloudWatch Logs (`AgenticDetectContainerLogGroup`).

## Hub bucket and the spoke grants (optional)

The transport between a hub stack and its spokes (`stack/build_hub.go`); see
[Deploy a hub and its spokes](/docs/install/how-to/hub-and-spokes/).

- **Deployment**: `JETS_HUB_ENABLED=true` with `JETS_HUB_SPOKES_JSON` makes the stack a hub;
  `JETS_HUB_STACK_ID` with `JETS_HUB_BUCKET` makes it a spoke; both may be set. Unset or empty builds
  nothing and passes nothing to the UI container; a wrong value stops the synth.
- **On a hub**: one bucket (`HubBucket`), public access blocked, TLS enforced, SSE-S3, object
  ownership *bucket owner enforced*, no lifecycle rule, retained on stack destroy. Its policy gives
  the spokes' accounts `s3:PutObject` under their own account's `spokes/<account>/*/telemetry/`,
  `acks/` and `results/`, and `s3:GetObject` and `s3:ListBucket` on their own account's `requests/`,
  in five statements whatever the number of spokes (`${aws:PrincipalAccount}`), and refuses any
  write under `spokes/` that is not conditional. Three alarms in the namespace `JetStore/Hub`
  (`hubSilentSpokes`, `hubFailedRuns`, `hubFiringAlarms`, with the stack suffix), on metrics with the
  stack suffix, on the alarm topic.
- **IAM**: on a hub or a spoke, the apiserver runs as its own `apiserverTaskRole` (named `JetsApiserverRole<suffix>-<region>`, the `ApiserverTaskRoleArn` output), to which every
  policy of `EcsTaskRole` is attached as well; the other ECS tasks keep `EcsTaskRole`. The
  apiserver's role gets, in `apiserverHubPolicy`, `s3:GetObject`, `s3:PutObject` and `s3:ListBucket` on the hub's bucket on a
  hub; on a spoke, `s3:PutObject` on its own three folders of the parent's bucket, `s3:GetObject` and
  `s3:ListBucket` on its own `requests/`, and `cloudwatch:DescribeAlarms` on the account's alarms in
  its region. No delete on either side. `EcsTaskRole` gets none of these.
- **UI container**: each `JETS_HUB_*` setting that is set; on a hub `JETS_HUB_SELF_BUCKET`, and
  `JETS_HUB_METRIC_SUFFIX` when the stack has a suffix; on a spoke `JETS_HUB_SELF_ACCOUNT` and
  `JETS_HUB_ALARM_NAMES`.
