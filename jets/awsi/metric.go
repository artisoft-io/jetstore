package awsi

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"time"
)

// PipelineMetricNamespace is the CloudWatch namespace of the pipeline metrics, the one the
// stack's pipeline alarms watch (AddJetStoreAlarms, cdk/jetstore_one/stack/jetstore_alarms.go).
const PipelineMetricNamespace = "JetStore/Pipeline"

// metricOut is where LogMetric writes; a test replaces it.
var metricOut io.Writer = os.Stdout

// LogMetric writes one value of the metric metricName in namespace JetStore/Pipeline, with
// the dimensions given (none when dimensions is empty), as a line of CloudWatch embedded
// metric format on standard output. In a Lambda, CloudWatch Logs extracts the metric from the
// function's log, so it needs no permission and no call to CloudWatch; elsewhere the line is
// only a line of the log.
//
// **The metric's dimensions are exactly the ones given.** CloudWatch identifies a metric by
// its name and its dimensions, and an alarm matches only the metric with its own dimensions,
// so a metric written with a dimension the alarm does not name is a metric the alarm never
// sees. Until this was written by hand it was written by an embedded metric format library
// that adds the Lambda's ServiceName and ServiceType to every metric written in a Lambda, and
// the stack's alarms name no dimension. An empty dimension set is how the format publishes a
// metric without dimensions ("A DimensionSet MAY be empty", CloudWatch User Guide,
// "Specification: Embedded metric format").
func LogMetric(metricName string, dimensions map[string]string, count int) error {
	return LogMetricIn(PipelineMetricNamespace, metricName, dimensions, count)
}

// LogMetricIn is LogMetric in the namespace given: the line is the same, the namespace is
// namespace. The hub's ingestion writes its three counts in JetStore/Hub with it, from the
// apiserver, whose standard output its ECS task sends to CloudWatch Logs with the awslogs
// driver; CloudWatch Logs extracts a metric from a line of embedded metric format in any log
// group, so there too it needs no permission and no call to CloudWatch.
func LogMetricIn(namespace, metricName string, dimensions map[string]string, count int) error {
	if namespace == "" {
		return fmt.Errorf("LogMetric: no namespace")
	}
	if metricName == "" {
		return fmt.Errorf("LogMetric: no metric name")
	}
	keys := make([]string, 0, len(dimensions))
	for k := range dimensions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	doc := map[string]any{}
	for _, k := range keys {
		doc[k] = dimensions[k]
	}
	doc[metricName] = count
	doc["_aws"] = map[string]any{
		"Timestamp": time.Now().UnixMilli(),
		"CloudWatchMetrics": []map[string]any{{
			"Namespace":  namespace,
			"Dimensions": [][]string{keys},
			"Metrics":    []map[string]string{{"Name": metricName, "Unit": "Count"}},
		}},
	}
	line, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("LogMetric %s: %v", metricName, err)
	}
	if _, err = fmt.Fprintln(metricOut, string(line)); err != nil {
		return fmt.Errorf("LogMetric %s: %v", metricName, err)
	}
	return nil
}
