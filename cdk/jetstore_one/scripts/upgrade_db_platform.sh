#!/bin/bash
# upgrade_db_platform.sh -- move a JetStore stack's Aurora cluster to the latest
# Aurora serverless platform version, and wait until it is there.
#
# The stack cannot do this: the platform version is not a property of the cluster
# in CloudFormation. Aurora offers it as the pending maintenance action
# `serverless-platform-version-update`, and this script applies that action. See
# the Installation Guide, "Upgrade the database" (docs/src/content/docs/install/
# how-to/upgrade-the-database.md), for what the platform version is.
#
# The upgrade restarts the writer: for a few minutes the database does not answer
# and open connections drop. So the script, in order:
#
#   1. finds the cluster, `jetstoreDb` with JETS_STACK_SUFFIX appended, as the
#      stack names it (MkId, stack/stack_model.go), lower-cased as RDS keeps it,
#      and prints its status, engine version, platform version and every pending
#      maintenance action, on the cluster and on its instances. It stops here when
#      no platform update is offered.
#   2. lists the running executions of the stack's state machines (cpipesSM,
#      cpipesNativeSM, reportsSM, with the same suffix) and stops if there are any,
#      unless --force.
#   3. with --dry-run, stops here.
#   4. asks for a y (unless --yes), then applies the action, immediately or, with
#      --next-maintenance, in the cluster's maintenance window.
#   5. when immediate, waits until the cluster is `available` on a higher platform
#      version, printing each change of status, then prints the time it took and
#      the cluster's RDS events since the start.
#
# It needs the aws CLI and credentials for the stack's account, and runs as well
# from AWS CloudShell. It changes nothing but the maintenance action it applies.
#
# Exit status: 0 done or nothing to do; 1 refused or an error; 2 the wait ran out
# (the upgrade carries on; run the script again, or check the cluster, later).

set -euo pipefail

usage() {
  cat <<'EOF'
Usage: upgrade_db_platform.sh [options]

  --region REGION        the stack's region (default: AWS_REGION, AWS_DEFAULT_REGION,
                         then the aws CLI's configured region)
  --suffix SUFFIX        the stack's JETS_STACK_SUFFIX (default: JETS_STACK_SUFFIX, or none)
  --cluster ID           the cluster identifier, instead of jetstoreDb + suffix
  --dry-run              print what would be done, and change nothing
  --next-maintenance     apply in the cluster's next maintenance window, and do not wait
  --include-os-patches   also apply the cluster's and its instances' pending OS patches
                         (os-upgrade, system-update), with the same timing
  --force                apply even while a state machine execution is running
  --yes                  do not ask for confirmation
  --timeout MINUTES      how long to wait for the upgrade (default 60)
  --interval SECONDS     how often to check while waiting (default 30)
  -h, --help             this help
EOF
}

region="${AWS_REGION:-${AWS_DEFAULT_REGION:-}}"
suffix="${JETS_STACK_SUFFIX:-}"
cluster=""
dry_run=""
opt_in="immediate"
include_os=""
force=""
yes=""
timeout_min=60
interval=30

while [ $# -gt 0 ]; do
  case "$1" in
    --region) region="$2"; shift 2 ;;
    --suffix) suffix="$2"; shift 2 ;;
    --cluster) cluster="$2"; shift 2 ;;
    --dry-run) dry_run=1; shift ;;
    --next-maintenance) opt_in="next-maintenance"; shift ;;
    --include-os-patches) include_os=1; shift ;;
    --force) force=1; shift ;;
    --yes) yes=1; shift ;;
    --timeout) timeout_min="$2"; shift 2 ;;
    --interval) interval="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Error: unknown argument: $1" >&2; usage >&2; exit 1 ;;
  esac
done

if [ -z "$region" ]; then
  region=$(aws configure get region 2>/dev/null || true)
fi
if [ -z "$region" ]; then
  echo "Error: no region: pass --region or set AWS_REGION" >&2
  exit 1
fi
case "$timeout_min$interval" in
  *[!0-9]*) echo "Error: --timeout and --interval take whole numbers" >&2; exit 1 ;;
esac
if [ -z "$cluster" ]; then
  cluster="jetstoreDb${suffix}"
fi
# RDS keeps identifiers in lower case, as LookupDbEngineVersion asks for them.
cluster=$(tr '[:upper:]' '[:lower:]' <<<"$cluster")

now() { date -u +%Y-%m-%dT%H:%M:%SZ; }
log() { echo "$(date -u +%H:%M:%S) $*"; }

# describe prints: status engine platform arn window writer-instances...
describe() {
  aws rds describe-db-clusters --region "$region" --db-cluster-identifier "$cluster" \
    --query 'DBClusters[0].[Status,EngineVersion,ServerlessV2PlatformVersion,DBClusterArn,PreferredMaintenanceWindow,join(`,`,DBClusterMembers[].DBInstanceIdentifier)]' \
    --output text
}

# pending ARN prints one line per pending action: action, then its dates.
pending() {
  aws rds describe-pending-maintenance-actions --region "$region" --resource-identifier "$1" \
    --query 'PendingMaintenanceActions[].PendingMaintenanceActionDetails[].[Action,Description,CurrentApplyDate,AutoAppliedAfterDate,ForcedApplyDate]' \
    --output text
}

# 1. The cluster.
account=$(aws sts get-caller-identity --query Account --output text)
log "Account $account, region $region, cluster $cluster"

# Read into a variable first: `read <<<"$(...)"` would carry on with empty fields.
if ! desc=$(describe); then
  echo "Error: cannot read cluster $cluster in $region (above); pass --suffix or --cluster if the stack has a suffix" >&2
  exit 1
fi
read -r status engine platform arn window members <<<"$desc"
log "Cluster status $status, engine version $engine, platform version $platform, maintenance window $window"

cluster_actions=$(pending "$arn")
instance_lines=""
for inst in ${members//,/ }; do
  inst_arn="${arn%:cluster:*}:db:$inst"
  lines=$(pending "$inst_arn")
  if [ -n "$lines" ]; then
    instance_lines+="$inst"$'\t'"$inst_arn"$'\n'"$lines"$'\n'
  fi
done

echo "Pending maintenance on the cluster (action, description, current apply date, auto-applied after, forced after):"
if [ -n "$cluster_actions" ]; then sed 's/^/  /' <<<"$cluster_actions"; else echo "  none"; fi
if [ -n "$instance_lines" ]; then
  echo "Pending maintenance on its instances:"
  sed -e '/^$/d' -e 's/^/  /' <<<"$instance_lines"
fi

if ! grep -q "^serverless-platform-version-update" <<<"$cluster_actions"; then
  log "No platform version update is offered for $cluster: nothing to do."
  exit 0
fi
if [ "$status" != "available" ]; then
  echo "Error: the cluster is $status, not available: run this again once it is" >&2
  exit 1
fi

# 2. Running pipelines.
running=0
for name in cpipesSM cpipesNativeSM reportsSM; do
  sm="${name}${suffix}"
  sm_arn=$(aws stepfunctions list-state-machines --region "$region" \
    --query "stateMachines[?name=='$sm'].stateMachineArn" --output text)
  if [ -z "$sm_arn" ] || [ "$sm_arn" = "None" ]; then
    continue
  fi
  execs=$(aws stepfunctions list-executions --region "$region" --state-machine-arn "$sm_arn" \
    --status-filter RUNNING --query 'executions[].[name,startDate]' --output text)
  if [ -n "$execs" ]; then
    n=$(wc -l <<<"$execs")
    running=$((running + n))
    echo "Running on $sm ($n):"
    sed 's/^/  /' <<<"$execs"
  fi
done
if [ "$running" -gt 0 ]; then
  if [ "$opt_in" = "next-maintenance" ]; then
    log "$running execution(s) running now; the upgrade waits for the maintenance window, so this does not stop it."
  elif [ -n "$force" ]; then
    log "$running execution(s) running, and --force given: they will lose the database while it restarts."
  else
    echo "Error: $running state machine execution(s) running; the upgrade restarts the database." >&2
    echo "       Run this again when they have finished, or pass --force." >&2
    exit 1
  fi
else
  log "No state machine execution is running."
fi

# 3. Dry run.
actions="serverless-platform-version-update"
if [ -n "$include_os" ] && grep -q "^os-upgrade" <<<"$cluster_actions"; then
  actions+=" os-upgrade"
fi
plan="apply $actions to $cluster ($opt_in)"
if [ -n "$include_os" ] && [ -n "$instance_lines" ]; then
  plan+=", and system-update to its instances where offered"
fi
if [ -n "$dry_run" ]; then
  log "Dry run: would $plan. Nothing changed."
  exit 0
fi

# 4. Confirm and apply.
if [ -z "$yes" ]; then
  if [ ! -t 0 ]; then
    echo "Error: no terminal to ask for a confirmation; pass --yes to apply without one" >&2
    exit 1
  fi
  read -r -p "This restarts the database. $plan? (y/n) " answer
  if [ "$answer" != "y" ]; then
    log "Not applied (answer: $answer)."
    exit 0
  fi
fi

started_at=$(now)
start_s=$(date +%s)
for action in $actions; do
  aws rds apply-pending-maintenance-action --region "$region" --resource-identifier "$arn" \
    --apply-action "$action" --opt-in-type "$opt_in" \
    --query 'ResourcePendingMaintenanceActions.PendingMaintenanceActionDetails[].[Action,OptInStatus,CurrentApplyDate]' \
    --output text | sed 's/^/  applied: /'
done
if [ -n "$include_os" ]; then
  for inst in ${members//,/ }; do
    inst_arn="${arn%:cluster:*}:db:$inst"
    inst_actions=$(pending "$inst_arn")
    if grep -q "^system-update" <<<"$inst_actions"; then
      aws rds apply-pending-maintenance-action --region "$region" --resource-identifier "$inst_arn" \
        --apply-action system-update --opt-in-type "$opt_in" \
        --query 'ResourcePendingMaintenanceActions.PendingMaintenanceActionDetails[].[Action,OptInStatus,CurrentApplyDate]' \
        --output text | sed "s/^/  applied to $inst: /"
    fi
  done
fi

if [ "$opt_in" = "next-maintenance" ]; then
  log "Scheduled for the next maintenance window ($window, UTC). Check it afterwards with:"
  echo "  aws rds describe-db-clusters --region $region --db-cluster-identifier $cluster --query 'DBClusters[0].[Status,ServerlessV2PlatformVersion]' --output text"
  exit 0
fi

# 5. Wait. The status can stay `available` for a moment after the action is
# applied, so done means available *and* on a higher platform version.
log "Waiting for platform version above $platform (up to $timeout_min min, checking every $interval s)..."
deadline=$((start_s + timeout_min * 60))
last=""
s_now="unknown"; p_now="unknown"
check_deadline() {
  if [ "$(date +%s)" -ge "$deadline" ]; then
    echo "The wait ran out after $timeout_min min, at status $s_now and platform version $p_now." >&2
    echo "The upgrade carries on; check the cluster later, or run this script again." >&2
    exit 2
  fi
}
while :; do
  # A failed read while waiting is reported and retried, not fatal: the
  # upgrade is already under way.
  if ! d=$(describe 2>&1); then
    log "  could not read the cluster ($d); trying again"
    check_deadline
    sleep "$interval"
    continue
  fi
  read -r s_now _ p_now _ <<<"$d"
  if [ "$s_now/$p_now" != "$last" ]; then
    log "  status $s_now, platform version $p_now"
    last="$s_now/$p_now"
  fi
  if [ "$s_now" = "available" ] && [ "$p_now" != "$platform" ] && [ "$p_now" != "None" ]; then
    break
  fi
  check_deadline
  sleep "$interval"
done

elapsed=$(( $(date +%s) - start_s ))
log "Done: $cluster is on platform version $p_now (was $platform), engine version $engine, in $((elapsed / 60)) min $((elapsed % 60)) s."
echo "RDS events for $cluster since $started_at:"
aws rds describe-events --region "$region" --source-type db-cluster --source-identifier "$cluster" \
  --start-time "$started_at" --query 'Events[].[Date,Message]' --output text | sed 's/^/  /'
