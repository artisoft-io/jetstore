package main

import (
	"slices"
	"strings"
	"testing"
)

// Four toggles whose claim was held by an A/B cdk synth when each was added (see the
// comments of stack/build_ui_service_test.go, stack/stack_optout_test.go and
// stack/build_cpipes_python_test.go), held here on the whole stack: unset, the stack
// has what it had; set, it changes in exactly the resources the toggle names. What
// these cannot hold is "byte-identical to the commit before the toggle", which needs
// that commit; they hold the shape of the change instead, which is what would break.

// changes sorts the resources that differ between base and set into those added,
// removed and changed, by logical id.
func changes(t *testing.T, base, set map[string]map[string]any) (added, removed, changed []string) {
	t.Helper()
	for _, id := range differing(t, base, set) {
		_, inBase := base[id]
		_, inSet := set[id]
		switch {
		case !inBase:
			added = append(added, id)
		case !inSet:
			removed = append(removed, id)
		default:
			changed = append(changed, id)
		}
	}
	return added, removed, changed
}

// prefixesOf are the prefixes of ids, each id matched to the one prefix it starts with;
// an id matching none is returned as itself, so that the comparison shows it.
func prefixesOf(ids []string, prefixes ...string) []string {
	var out []string
	for _, id := range ids {
		p := id
		for _, prefix := range prefixes {
			if strings.HasPrefix(id, prefix) {
				p = prefix
				break
			}
		}
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func sorted(s ...string) []string {
	slices.Sort(s)
	return s
}

func TestTheRealStacksToggles(t *testing.T) {
	// One subtest a shape, so that what a shape sets is restored when its subtest ends
	var base map[string]map[string]any
	if !t.Run("nothing set", func(t *testing.T) { base, _ = synthRealStack(t, nil) }) {
		t.FailNow()
	}

	// JETS_UI_HEALTH_CHECK_GRACE_PERIOD_SEC: unset leaves the grace period to CDK, which
	// gives a service behind a load balancer 60 seconds; set, the UI service alone takes it.
	t.Run("JETS_UI_HEALTH_CHECK_GRACE_PERIOD_SEC", func(t *testing.T) {
		const service = "jetstoreuiService"
		grace := func(resources map[string]map[string]any) any {
			for id, r := range resources {
				if r["Type"] == "AWS::ECS::Service" && strings.HasPrefix(id, service) {
					return r["Properties"].(map[string]any)["HealthCheckGracePeriodSeconds"]
				}
			}
			t.Fatalf("no ECS service %s...", service)
			return nil
		}
		if got := grace(base); got != float64(60) {
			t.Errorf("unset: the UI service's grace period is %v, want CDK's 60", got)
		}
		res, _ := synthRealStack(t, map[string]string{"JETS_UI_HEALTH_CHECK_GRACE_PERIOD_SEC": "600"})
		added, removed, changed := changes(t, base, res)
		if len(added)+len(removed) > 0 || !slices.Equal(prefixesOf(changed, service), []string{service}) {
			t.Errorf("set: added %v, removed %v, changed %v; want the UI service changed alone", added, removed, changed)
		}
		if got := grace(res); got != float64(600) {
			t.Errorf("set to 600: the UI service's grace period is %v", got)
		}
	})

	// JETS_SKIP_REPORTS_SM: set, reportsSM goes with its role, policy, log group and two
	// execution alarms (AddStateMachineAlarms), and runreportTaskDefinition with its log
	// group; nothing is added, and what changes carries JETS_REPORTS_SM_ARN="" or no longer
	// names reportsSM.
	t.Run("JETS_SKIP_REPORTS_SM", func(t *testing.T) {
		gone := []string{"reportsSM", "reportsSMRole", "reportsSMRoleDefaultPolicy", "reportsLogs",
			"runreportTaskDefinition", "RunReportContainerLogGroup",
			"ReportsSMExecutionsTimedOutAlarm", "ReportsSMExecutionsAbortedAlarm"}
		res, _ := synthRealStack(t, map[string]string{"JETS_SKIP_REPORTS_SM": "TRUE"})
		added, removed, _ := changes(t, base, res)
		if len(added) > 0 {
			t.Errorf("set: added %v", added)
		}
		// Longest prefix first, so reportsSMRoleDefaultPolicy is not read as reportsSM.
		byLength := slices.Clone(gone)
		slices.SortFunc(byLength, func(a, b string) int { return len(b) - len(a) })
		if got, want := prefixesOf(removed, byLength...), sorted(gone...); !slices.Equal(got, want) {
			t.Errorf("set: removed %v, want %v", got, want)
		}
	})

	// JETS_VPC_ENDPOINTS_EXCLUDE: set to one service, that endpoint goes with its
	// security group and the ingress rule to it, and nothing else changes.
	t.Run("JETS_VPC_ENDPOINTS_EXCLUDE", func(t *testing.T) {
		const endpoint = "AwsSnsEndpointv2"
		res, _ := synthRealStack(t, map[string]string{"JETS_VPC_ENDPOINTS_EXCLUDE": "sns"})
		added, removed, changed := changes(t, base, res)
		if len(added)+len(changed) > 0 || len(removed) != 3 || !slices.Equal(prefixesOf(removed, endpoint), []string{endpoint, endpoint, endpoint}) {
			t.Errorf("sns excluded: added %v, removed %v, changed %v; want %s's three resources removed alone", added, removed, changed, endpoint)
		}
	})

	// DEPLOY_CPIPES_PYTHON: set, the function and its log group are added, and cpipesSM
	// and its role's policy change (the third arm of ecsOrLambdaChoice, and the invoke).
	// DEPLOY_CPIPES_NATIVE is off here, so cpipesNativeSM does not exist.
	t.Run("DEPLOY_CPIPES_PYTHON", func(t *testing.T) {
		res, _ := synthRealStack(t, map[string]string{
			"DEPLOY_CPIPES_PYTHON":              "TRUE",
			"CPIPES_PYTHON_LAMBDA_ECR_REPO_ARN": "arn:aws:ecr:us-east-2:999999999999:repository/jetstore-cpipes-python",
			"CPIPES_PYTHON_LAMBDA_IMAGE_TAG":    "test",
		})
		added, removed, changed := changes(t, base, res)
		if got, want := prefixesOf(added, "CpipesPythonNodeLambda", "CpipesPythonLambdaLogGroup"), sorted("CpipesPythonNodeLambda", "CpipesPythonLambdaLogGroup"); !slices.Equal(got, want) {
			t.Errorf("set: added %v, want %v", got, want)
		}
		if len(removed) > 0 {
			t.Errorf("set: removed %v", removed)
		}
		if got, want := prefixesOf(changed, "cpipesSMRoleDefaultPolicy", "cpipesSM"), sorted("cpipesSM", "cpipesSMRoleDefaultPolicy"); !slices.Equal(got, want) {
			t.Errorf("set: changed %v, want %v", got, want)
		}
	})
}
