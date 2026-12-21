# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this directory is

The **JetstoreOne CDK app** — the AWS CDK (Go) definition of the entire JetStore deployment:
VPC, Aurora Serverless v2, ECS Fargate services and tasks, Go Lambdas, two Step Functions state
machines, an ALB + WAF, and the optional GPU infer service. One CloudFormation stack.

It is **not its own Go module.** `go.mod` is at the repository root (`github.com/artisoft-io/jetstore`);
this app is the `main` package `cdk/jetstore_one` and imports `.../cdk/jetstore_one/stack`. Only
`cdk/bootstrap_aws` and `cdk/vpc_peering` are separate modules in the root `go.work` — so a change here
compiles against the live `jets/` tree, and the Lambda bundles built by `awslambdago` do too.

The repository root's `CLAUDE.md` covers the platform as a whole and the *Infer Server* deployment
wiring; that section is the system-level companion to `build_infer_*.go` here. Do not duplicate it —
cross-reference by file and identifier, not by line number.

## Commands

```bash
go build ./... && go vet ./...
```

Run from **this directory**. Go stops at the first `go.work` walking up, which is the repository
root's `go.work`; run the same command from a checkout that contains this repository and has its own
`go.work` and you get a different workspace, with the CDK modules dropped out.

**The `stack` package's tests are mostly pure string and parser tests**: they hold a resolved
value or a reader (`stack/build_cpipes_lambdas_test.go`, 2026-09-12, holds that the cpipes node
Lambda's entry, with `JETS_CPIPES_NODE_LAMBDA_ENTRY` unset, resolves to the literal the property
carried before the variable existed), run in milliseconds and need no environment. Some synthesise a
construct or two through jsii (so they need node, and take about a second):
`stack/db_version_test.go` (2026-12-11) holds that declaring a version with
`AuroraPostgresEngineVersion_Of` gives the same template as the `VER_*` constant the old switch
chose, for each of the four. `jetstore_one_test.go` is still the CDK scaffold's example, entirely
commented out. `go test ./...` from the repo root does not reach this directory; `go test ./stack/`
and `go test .` from here do.

**Claims about the whole stack used to live in pull requests**, measured by an A/B synth (stash the
change, synthesise, compare), because reaching the template meant running the whole app with the full
environment exported. **Since 2026-12-20 the whole stack is synthesised in a test**:
`jetstore_one_hub_test.go` (package `main`) calls `NewJetstoreOneStack` with a plausible environment
(`realStackEnv`), no `JETS_GIT_ACCESS` and no `JETS_VPC_ID`, every variable in `realStackUnset` empty,
and the database version resolved as `main` resolves it without the cluster. `synthRealStack` is the
entry point for a claim about the whole stack, and `synthRealStackWith` takes options:

- **Unbundled by default**: the context `aws:cdk:bundling-stacks` is an empty list, so no Lambda is
  bundled. A synth takes under a second and needs neither the network nor AWS credentials (run once
  under `unshare -n` with `JSII_RUNTIME_PACKAGE_CACHE=disabled`). **Unbundled, a Lambda's entry
  leaves no mark on the template**: its `S3Key` is a hash of its construct path, and the
  `aws:asset:path` CDK records (when asset metadata is on) is the module root, the same for every Go
  Lambda. Measured 2026-12-20: two stacks with one `GoFunction` each, the same id and different
  entries, synthesise the same `S3Key`.
- **`bundle: true`** bundles every Go Lambda of the stack (a local `go build` of each, about six to
  twelve seconds a synth with a warm build cache) and turns asset metadata on, as `cdk synth` does. A
  Lambda's `S3Key` and `aws:asset:path` are then the hash of the code built, so two Lambdas built from
  one entry with the same flags have the same `S3Key`. Bundling is per stack, not per Lambda. The
  bundled tests skip under `-short`. The synth writes into `t.TempDir()`, so the bundles are removed.
- **`unset`** makes variables genuinely unset rather than present and empty.

What the tests hold today: the apiserver's role copy with the hub on and off (`jetstore_one_hub_test.go`);
the two defaulting Lambda entries (`TestTheRealStacksLambdaEntries`, bundled; see *Lambdas* below);
four toggles' changes, `JETS_UI_HEALTH_CHECK_GRACE_PERIOD_SEC`, `JETS_SKIP_REPORTS_SM`,
`JETS_VPC_ENDPOINTS_EXCLUDE` and `DEPLOY_CPIPES_PYTHON` (`TestTheRealStacksToggles`);
`JETS_API_GATEWAY_EXEC_ROLE_NAME` (`jetstore_one_api_role_test.go`); the alarm topic, every alarm
sending to it when `JETS_SNS_ALARM_TOPIC_ARN` is set (`jetstore_one_alarm_topic_test.go`, possible
since 2026-12-20, when the variable's read moved from `main` into `NewJetstoreOneStack`); the
execution end rule, with the reports state machine's timeout the sweep in `jets/datatable` takes
(`jetstore_one_execution_end_test.go`); and the status update Lambda's own role, exactly its
statements, with the shared role keeping all of its own but `states:DescribeExecution`
(`jetstore_one_status_update_role_test.go`); and the shared role's `states:StartExecution` on the
stack's state machines, covering every ARN its Lambdas carry, and the roles holding the KMS keys
(`jetstore_one_lambda_role_test.go`). The register-key Lambda's `states:StartExecution` on the same ARNs, and
the state machines' roles holding no data grant (`jetstore_one_sm_grants_test.go`). **Every variable a test's shape sets must be in
`realStackUnset`** (or `realStackEnv`, or a hub setting): `synthRealStackWith` fails the test
otherwise, because each synth clears exactly that list, and a value it does not clear reaches the
next synth of the same test. Give each shape its own subtest, so that what it sets is restored when
the subtest ends. **What a test cannot hold is
"byte-identical to the commit before the change"**, which needs that commit: these tests hold the
shape of the change (unset has what it had, set changes exactly the resources named), which is what a
later commit would break. The A/B synth is still the instrument for the first claim, in the pull
request that makes the change. A new toggle's variable goes in `realStackUnset`, so that a shell that
has it set does not change what the other tests synthesise.

### Synth and deploy

```bash
cdk synth      # app command is `go mod download && go run jetstore_one.go` (cdk.json)
cdk deploy
```

Both require the full environment (below) to be exported first — `main` panics on missing required
variables, listing every one it found wrong, before CDK is even reached.

**`cdk` must be run from this directory.** Lambda `Entry` paths are relative
(`Entry: "lambdas/status_update"`, `StatusUpdateLambda` in `BuildLambdas`, `build_lambdas.go`), so `awslambdago` resolves them against the
process working directory. From anywhere else, bundling fails at synth.

### Scripts run against a deployed stack

`scripts/` holds shell scripts an operator runs against a stack that is already deployed, outside
any synth. `scripts/upgrade_db_platform.sh` (2026-12-11) applies Aurora's pending
`serverless-platform-version-update` to the stack's cluster and waits for it; the platform version
is not a CloudFormation property, so the stack cannot do it. Since 2026-12-11 it first puts the
stack's pipeline starts on hold and waits for the running executions to finish, and releases the
hold when the upgrade is done (see *The pipeline hold* below). It finds the cluster, the state
machines and the hold by the names `MkId` gives them, so **renaming `jetstoreDb`, `cpipesSM`,
`cpipesNativeSM`, `reportsSM` or `pipelineHold` means changing the script too**
(`TestPipelineHoldParameterName` pins the last). Its paths were tested against a stand-in `aws`,
not in an account. The Installation Guide's *Upgrade the database* documents it.

### The pipeline hold

`jets/pipelinehold` holds every pipeline start while the Systems Manager parameter
`PipelineHoldParameterName()` (`/jetstore/pipelineHold` + suffix, `stack/stack_model.go`) exists.
**The stack does not create the parameter**; it names it to the components that start pipelines, in
`JETS_PIPELINE_HOLD_PARAMETER` (the UI service, `StatusUpdateLambda`, `registerKeyV2` and
`SqsRegisterKeyLambda`), and grants them `ssm:GetParameter` on it, the UI service's task role also
`PutParameter` and `DeleteParameter` (`jetstore_one.go`). The variable is derived, not a deployer
setting, so it is not in the env-variable list. A component missing the variable or the permission
is not held: a failed read is logged and lets the start through. A new component that starts
pipelines needs the variable and the grant, or it will start them during a hold.

## Configuration is environment variables, read at synth

There is no CDK context or config file driving composition — `os.Getenv` at synth time decides what
gets built and what goes into every container and Lambda environment. Consequences:

- **The authoritative list is the comment block headed `Expected Env Variables` in `jetstore_one.go`**,
  and `main` logs every value at synth. **Adding a toggle means three edits**: read it where it is used,
  add a line to that comment block, add a `log.Println` in `main`. Skipping either of the last two is
  how a variable becomes undiscoverable.
- **The same value is spelled out per consumer.** `JETS_s3_INPUT_PREFIX` and friends are copied into
  each task definition's and each Lambda's `Environment` map independently. Adding a variable the
  runtime needs means adding it to *every* component that runs that code — `build_ecs_tasks.go`,
  `build_ui_service.go`, `build_lambdas.go`, `build_cpipes_lambdas.go`, `build_registerkey_lambdas.go`.
- **Two defaults are computed, not literal**: `GetS3StagePrefix` and `GetS3SchemaTriggersPrefix`
  (`stack_model.go`) derive from `JETS_s3_INPUT_PREFIX` by string replacement of `/input`. Use the
  helpers rather than `os.Getenv` for those.
- **Synth reaches the network.** With `JETS_GIT_ACCESS` naming `github`, `getGithubIps`
  (`jetstore_github.go`) does a live `GET https://api.github.com/meta` and **panics** if it fails,
  so the git security group's rules differ run to run and an offline synth is impossible. Unauthenticated,
  that request is limited to 60 an hour per IP address. On 2026-11-22 a deployment on a CI runner got an answer
  with no `git` key, most likely that limit's 403 for the runner's egress address, and the synth died on a type assertion. Since then a non-200 answer stops the synth with GitHub's message and when
  the limit resets (`fetchGithubGitCidrs`), a 5xx is tried three times, and `GITHUB_TOKEN`, when set,
  authenticates the request. **It also reads the database cluster**: `LookupDbEngineVersion`
  (`stack/db_version.go`) calls `rds:DescribeDBClusters` so the stack never declares an engine version
  below the one Aurora's own upgrades have reached; without credentials or that permission it warns
  and declares `JETS_DB_VERSION`.
- **`JETS_GIT_ACCESS` is synth-time only, and reads as though it were not.** Its one consumer is
  `NewGitAccessSecurityGroup` (`jetstore_github.go`); it is in no task definition's environment
  map, so no container can read it. It decides whether a git operation *could* reach a provider, not
  whether one is attempted, and a stack deployed without it still runs the git commands the Workspace
  Registry offers. The runtime switch is `JETS_NO_GIT_ACCESS`, added to `build_ui_service.go`'s
  `uiEnvironment` in 2026-09; the comment on that entry is the one to read before adding another
  boolean switch, because the map sets every environment-sourced entry from `os.Getenv` without
  filtering and an unset variable therefore arrives present and empty. The Installation Guide's
  `docs/src/content/docs/install/how-to/run-against-a-local-checkout.md` covers the
  local-development case.
- `cdk.context.json`, when a synth writes one, caches context lookups (an availability-zone lookup,
  for one) **pinned to one account and region**. It is **not committed**: the repository's
  `.gitignore` lists it, so each checkout and each deploy job starts without one and looks up afresh.
  A file left behind by a synth against another account is the one to delete.

## Stack composition

`NewJetstoreOneStack` (`jetstore_one.go`) builds shared state into a single
`jetstorestack.JetStoreStackComponents` (`stack/stack_model.go`) and threads it through the
`Build*` methods, each in its own `stack/build_*.go`. Every method reads earlier fields and assigns
later ones, so **the call order in `NewJetstoreOneStack` is the dependency graph** and reordering
breaks things silently (nil field, not a compile error).

Roughly: secrets → bucket → VPC + security groups → RDS → ECR images and the two shared ECS roles →
`BuildEcsTasks` → `BuildLambdas` → `BuildApiLambdas` → `BuildRunReportsSM` → `BuildCpipesLambdas` →
`BuildCpipesSM` → infer (gated) → `BuildRegisterKeyLambdas` → `BuildUiService` → `BuildELB` →
`BuildWAFV2` → alarms.

Three arrangements worth knowing before editing:

**State machine ARNs are strings built before the state machines exist.** `CpipesSmArn`,
`ReportsSmArn` and `CpipesNativeSmArn` are `fmt.Sprintf`'d from `AWS_REGION`/`AWS_ACCOUNT` and
`props.MkId(name)` at the top of the stack function, so tasks and Lambdas can carry them in their
environment without a CloudFormation circular dependency. That makes the **construct-id string the
contract**: `props.MkId("cpipesSM")` here must match `StateMachineName: props.MkId(stateMachineName)`
in `buildCpipesSMInternal` (`build_cpipes_sm.go`). Rename one and the ARN points at nothing, at runtime only. The same
pressure explained the `Resources: "*"` on `states:StartExecution` for `LambdaExecutionRole` and the
register-key Lambda until 2026-12-20, when both statements came to name the ARN strings
(`StateMachineArns`, `stack/status_update_role.go`). Since
2026-12-20 the status update Lambda has its own
role (`newStatusUpdateLambdaRole`, `stack/status_update_role.go`), whose `states:StartExecution`
names those ARN strings too, and whose `states:DescribeExecution` names the executions by the same
names (`executionStateMachineNames`, `stack/execution_end_rule.go`): a policy on it naming a state
machine's attribute is the cycle CloudFormation refuses, and `assertions.Template_FromStack` panics on
it, so `synthRealStack` catches one.

**`ReportsSmArn` is empty and `jsComp.ReportsSM` is nil when `JETS_SKIP_REPORTS_SM` is on**
(`SkipReportsSMFromEnv`, `stack/stack_model.go`). Every container and Lambda then carries
`JETS_REPORTS_SM_ARN=""`, and the task role's `states:StartExecution` names `cpipesSM` alone. A new
reference to `ReportsSM`, `RunreportTaskDefinition` or `RunReportsLambda` needs the same nil guard:
`RunReportsLambda` is left out too when `JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY` gives `cpipesSM`
`CpipesRunReportsLambda` instead.

**`props.MkId` is how a second stack coexists in one account.** `JETS_STACK_SUFFIX` is appended to a
name, or not; `JETS_STACK_ID` names the stack. Use `MkId` for anything whose *name* must be unique
across stacks, and a bare `jsii.String` for construct ids that need not be.

**`BuildELB` runs after `BuildUiService` and back-fills environment.** `JETS_INFER_URL` cannot be
known until the load balancer exists, so `build_elb.go` calls `AddEnvironment` on the UI container,
the cpipes container and the cpipes node Lambdas. Its *absence* is meaningful — the apiserver reports
"not part of this deployment" rather than a connection error.

## Lambdas

`lambdas/` holds the handler sources, bundled by `awslambdago.NewGoFunction` on
`Runtime_PROVIDED_AL2023` — Go source in this repo, compiled at synth, not a prebuilt artifact.
`lambdas/dbc` is the shared credential-refreshing pgx pool the handlers use.

**Five variables name a Lambda's source path, and the split is three that gate and two that
default.** The distinction is the thing to read before adding a sixth, because the two forms fail
differently when an operator forgets the variable.

**Three gate: the Lambda is *not built at all* when the variable is unset.**
`JETS_API_GATEWAY_LAMBDA_ENTRY` (`BuildApiLambdas`, `build_api_lambdas.go`),
`JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY` (`BuildRegisterKeyLambdas`, `build_registerkey_lambdas.go`) and
`JETS_CPIPES_RUN_REPORTS_LAMBDA_ENTRY` (`BuildLambdas`, `build_lambdas.go`). The path points outside
this directory — typically a workspace repository's `go/lambdas/` — which is what a `go.work`
listing that workspace beside JetStore is for. So the API Gateway, the SQS trigger path and the cpipes run-reports
step are all deployment-conditional, and a stack without them is normal rather than broken.

**Two default: unset means the stock entry, not no Lambda.** Both resolve through
`lambdaEntryOrDefault` (`stack/stack_model.go`), which treats empty as unset and does not trim.

| Variable | Default entry | Added |
|---|---|---|
| `JETS_CPIPES_NODE_LAMBDA_ENTRY` (`cpipesNodeLambdaDefaultEntry`, `stack/build_cpipes_lambdas.go`) | `lambdas/compute_pipes/cp_node` | 2026-09-12 |
| `JETS_REGISTER_KEY_LAMBDA_ENTRY` (`registerKeyLambdaDefaultEntry`, `stack/build_registerkey_lambdas.go`) | `lambdas/register_keys/register_keys_v2` | 2026-09-16 |

**Which form a variable takes follows from what it names, not from taste.** The three gating ones name
a component only some sites deploy. These two name an *alternative source* for a component every
deployment already runs — the cpipes node Lambda and the main ingest path — so absent has to mean
"the stock entry" rather than "nothing". Reading the gating pattern as the model to copy for either of
them would produce a stack with no ingest, which is why both say so in their doc comments and in
`jetstore_one.go`'s variable block.

**Neither is visible in the synthesised template when it is unset**, unlike the three gating ones,
whose absence removes a resource. So the deploy log is the only place an operator can see which entry
was built, and `main`'s `log.Println` for each is load-bearing rather than decorative — that is the
third of the three edits the *Adding a toggle* rule above asks for, and for a defaulting variable it
is the only one a reader of the stack can observe.

**Both claims that unset changes nothing were measured by A/B synth rather than argued**: the same
tree synthesised before and after each change, with the variable unset, gives a byte-identical
`JetstoreOneStack.template.json` and `.assets.json` (2026-09-12 for the cpipes node Lambda, with
`DEPLOY_CPIPES_NATIVE` off and on; 2026-09-16 for the register-key Lambda, where setting the variable
moves exactly four lines — `registerKeyV2`'s `aws:asset:path` and `S3Key`, which is the control that
makes the null result mean something rather than mean disconnected plumbing). **Since 2026-12-20
`TestTheRealStacksLambdaEntries` (`jetstore_one_lambda_entry_test.go`) holds both on the bundled
stack**: unset gives the template the stock entries give when named, and setting either variable
changes that Lambda's `S3Key` and `aws:asset:path` and nothing else in the template. Each is set to
another Lambda's stock entry (a cpipes starter's), and the Lambda's `S3Key` becomes that Lambda's,
which shows the entry reached the build rather than merely that something moved. It takes about
thirty seconds, most of it four bundlings.

**`JETS_REGISTER_KEY_LAMBDA_ENTRY` arrived on `main` with its default written inline and was collapsed
onto `lambdaEntryOrDefault` here**, ahead of the release merge: a second definition of
`lambdaEntryOrDefault` would not have compiled once the branches met.

**The other three cpipes Lambdas deliberately do not take one.** `CpipesNativeNodeLambda` is a
`NewDockerImageFunction` reading an image out of ECR — `DockerImageFunctionProps` has no `Entry` to
redirect, and its binary is built under `CGO_ENABLED=1` against a `libjets.so` that exists only
inside that image (`dockerfiles/Dockerfile.cpipes_builder`: its `ENV CGO_ENABLED=1` and its `go build ... -o bootstrap` step). The two starters call
`StartShardingComputePipes` / `StartReducingComputePipes`, which plan a run rather than build a pipe
graph: neither constructs a `BuilderContext`, so neither has anywhere to put a site operator.

## Guarded resources

`TerminationProtection` on the stack, `DeletionProtection` on the Aurora cluster, and
`RemovalPolicy_RETAIN` on the infer server's EBS volume are all deliberate. The JetStore bucket is
`RemovalPolicy_DESTROY` with `AutoDeleteObjects` **only when created by the stack** — set
`JETS_BUCKET_NAME` and an existing bucket is imported instead and never destroyed.

## Conventions

- **British spelling is the parent repository's prose standard**, but this is code: match the
  surrounding Go, which is American and uses `jsii.String`/`jsii.Strings`/`jsii.Number` for every
  scalar.
- Comments here carry **measured** facts with dates — the Ollama tuning block in
  `build_infer_service.go`, `InferDesiredCount` in `infer_desired_count.go` and `InferMemLimitMB` in `stack_model.go` are the model.
  When a value is a trade-off someone paid to discover, say what was measured and when, not what was
  reasoned.
- PHI/PII/description tagging is opt-in per resource via `phiTagName`/`piiTagName`/`descriptionTagName`,
  set from `JETS_TAG_NAME_*` in **two** `init`/assignment sites — `jetstore_one.go` for the app and
  `init` in `stack/jetstore_vpc.go` for the `stack` package. A new taggable resource needs the same
  `if … != nil` block the others have.
