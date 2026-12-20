package transport

// The hub's metrics: what its ingestion writes (jets/hub/ingest) and its alarms
// watch (hubAlarms, cdk/jetstore_one/stack/build_hub.go). Both ends read them
// from here, so the two cannot name different metrics.

// HubMetricNamespace is the CloudWatch namespace of the hub's metrics.
const HubMetricNamespace = "JetStore/Hub"

// The hub's metrics, one value of each an ingestion cycle, with no dimension. A
// spoke's name is never in a metric: the alarm says how many, the fleet screen
// which. Each is written and watched under HubMetricName, with the stack's
// suffix appended.
const (
	// MetricSilentSpokes counts the stacks of the fleet, direct spokes and the
	// stacks below them, with no batch within JETS_HUB_SILENT_AFTER_MIN.
	MetricSilentSpokes = "SilentSpokes"
	// MetricFailedRuns counts the runs the cycle stored as failed that the hub
	// did not already hold as failed.
	MetricFailedRuns = "FailedRuns"
	// MetricFiringAlarms counts the fleet's alarms whose latest state is ALARM.
	MetricFiringAlarms = "FiringAlarms"
)

// HubMetrics are the three metrics, in the order the hub's alarms list them.
func HubMetrics() []string { return []string{MetricSilentSpokes, MetricFailedRuns, MetricFiringAlarms} }

// HubMetricName is the name metric is written and watched under on the stack
// whose suffix is suffix (JETS_STACK_SUFFIX, which reaches a hub's apiserver as
// JETS_HUB_METRIC_SUFFIX): the metric with the suffix appended, as the stack's
// failed-run metrics are named (FailedRunMetricNames,
// cdk/jetstore_one/stack/jetstore_alarms.go). Two hub stacks in one account
// therefore write and watch metrics of their own.
func HubMetricName(metric, suffix string) string { return metric + suffix }

// HubAlarmPeriodMin is the period, in minutes, of the hub's alarms. Each metric
// is a count the ingestion writes once a cycle, so an alarm reads the cycle's
// largest count in the period (the Maximum): a period no shorter than the
// longest cycle, MaxIngestIntervalMin, sees every cycle.
const HubAlarmPeriodMin = MaxIngestIntervalMin
