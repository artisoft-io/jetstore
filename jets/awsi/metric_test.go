package awsi

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func logMetricLine(t *testing.T, name string, dimensions map[string]string) map[string]any {
	t.Helper()
	var buf bytes.Buffer
	saved := metricOut
	metricOut = &buf
	defer func() { metricOut = saved }()
	if err := LogMetric(name, dimensions, 1); err != nil {
		t.Fatalf("LogMetric: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("not one JSON line %q: %v", buf.String(), err)
	}
	return doc
}

// Without dimensions the line declares one empty dimension set, which publishes the metric
// with no dimensions: the metric a stack alarm with no dimensions watches. Inside a Lambda
// too, where the library this replaced added the function's ServiceName and ServiceType.
func TestLogMetricWithoutDimensions(t *testing.T) {
	t.Setenv("AWS_LAMBDA_FUNCTION_NAME", "statusUpdate")
	doc := logMetricLine(t, "autoServerFailedTwo", nil)
	if doc["autoServerFailedTwo"] != float64(1) {
		t.Errorf("metric value %v, want 1", doc["autoServerFailedTwo"])
	}
	aws, _ := doc["_aws"].(map[string]any)
	if _, ok := aws["Timestamp"].(float64); !ok {
		t.Errorf("no Timestamp in %v", aws)
	}
	directives, _ := aws["CloudWatchMetrics"].([]any)
	if len(directives) != 1 {
		t.Fatalf("CloudWatchMetrics %v, want one directive", aws["CloudWatchMetrics"])
	}
	d, _ := directives[0].(map[string]any)
	if d["Namespace"] != "JetStore/Pipeline" {
		t.Errorf("Namespace %v", d["Namespace"])
	}
	if !reflect.DeepEqual(d["Dimensions"], []any{[]any{}}) {
		t.Errorf("Dimensions %v, want [[]]", d["Dimensions"])
	}
	if !reflect.DeepEqual(d["Metrics"], []any{map[string]any{"Name": "autoServerFailedTwo", "Unit": "Count"}}) {
		t.Errorf("Metrics %v", d["Metrics"])
	}
	if len(doc) != 2 {
		t.Errorf("members %v, want the metric and _aws only", doc)
	}
}

// With dimensions, they are the one dimension set, each a member of the line.
func TestLogMetricWithDimensions(t *testing.T) {
	doc := logMetricLine(t, "m", map[string]string{"b": "2", "a": "1"})
	d := doc["_aws"].(map[string]any)["CloudWatchMetrics"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(d["Dimensions"], []any{[]any{"a", "b"}}) {
		t.Errorf("Dimensions %v", d["Dimensions"])
	}
	if doc["a"] != "1" || doc["b"] != "2" {
		t.Errorf("dimension members %v", doc)
	}
}

func TestLogMetricRefusesNoName(t *testing.T) {
	if err := LogMetric("", nil, 1); err == nil {
		t.Error("no error for an empty metric name")
	}
}

// LogMetricIn writes the line LogMetric writes, in the namespace given; LogMetric's is
// JetStore/Pipeline.
func TestLogMetricInNamespace(t *testing.T) {
	var buf bytes.Buffer
	saved := metricOut
	metricOut = &buf
	defer func() { metricOut = saved }()
	if err := LogMetricIn("JetStore/Hub", "SilentSpokes", nil, 3); err != nil {
		t.Fatalf("LogMetricIn: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("not one JSON line %q: %v", buf.String(), err)
	}
	d := doc["_aws"].(map[string]any)["CloudWatchMetrics"].([]any)[0].(map[string]any)
	if d["Namespace"] != "JetStore/Hub" || doc["SilentSpokes"] != float64(3) {
		t.Errorf("namespace %v, value %v; want JetStore/Hub, 3", d["Namespace"], doc["SilentSpokes"])
	}
	if !reflect.DeepEqual(d["Dimensions"], []any{[]any{}}) {
		t.Errorf("Dimensions %v, want [[]]", d["Dimensions"])
	}
	if err := LogMetricIn("", "SilentSpokes", nil, 1); err == nil {
		t.Error("LogMetricIn accepted an empty namespace")
	}
}
