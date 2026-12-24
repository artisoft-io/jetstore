package datatable

import (
	"log"
	"os"

	"github.com/artisoft-io/jetstore/jets/awsi"
)

// The failed-run metrics
// ----------------------
// The stack has two alarms on the namespace JetStore/Pipeline, autoLoaderFailed and
// autoServerFailed (AddJetStoreAlarms, cdk/jetstore_one/stack/jetstore_alarms.go). Their
// metrics were written by the loader and the rules server, both removed in release 3.1.0, so
// until this was written nothing wrote them and neither alarm could fire. The status update
// is where every run's terminal status is recorded, so it writes them: one value of 1 when it
// records a run as failed, and nothing for any other status.
//
// Which metric: a loader run (the Jets_Loader pipeline, the run that loads a file into its
// staging table, the one with $INPUT_LOADER_STATUS_KEY in its cpipes env) writes the loader
// metric, and every other run the server metric. Today both are compute pipes runs; the names
// are the stack's, kept so the alarms it already creates fire. A loader run recorded from its
// execution's status change event, or from its sharding start's failure, has that env too,
// read from its schema provider (StatusUpdate.recoverLoaderEnv, status_update.go); until
// 2026-12-20 neither had it, and both wrote the server metric.
//
// The stack names the two metrics to the status update Lambda in these variables, with its
// suffix (JETS_STACK_SUFFIX) appended as the alarms' names have it. With a variable unset (a
// workstation, the apiserver's dev mode, a stack deployed before this) nothing is written.

// EnvLoaderFailedMetric and EnvServerFailedMetric name the variables holding the metric names.
const (
	EnvLoaderFailedMetric = "JETS_LOADER_FAILED_METRIC"
	EnvServerFailedMetric = "JETS_SERVER_FAILED_METRIC"
)

// putFailedRunMetric writes one value of a metric; a test replaces it.
var putFailedRunMetric = func(name string) error {
	return awsi.LogMetric(name, nil, 1)
}

// failedRunMetric returns the metric a run recorded with status writes, and "" for none:
// a failed run writes the loader metric when it is a loader run and the server metric
// otherwise, read from the environment; any other status writes nothing.
func failedRunMetric(status string, isLoader bool) string {
	if status != "failed" {
		return ""
	}
	if isLoader {
		return os.Getenv(EnvLoaderFailedMetric)
	}
	return os.Getenv(EnvServerFailedMetric)
}

// isLoaderRun reports whether the status update is for a loader run.
func (ca *StatusUpdate) isLoaderRun() bool {
	return ca.CpipesMode && ca.CpipesEnv["$INPUT_LOADER_STATUS_KEY"] != nil
}

// emitFailedRunMetric writes the failed-run metric for a run just recorded with status.
// **Best effort**: a metric not written is logged and the status update goes on, because a
// run's recorded status must not depend on an observability write.
func (ca *StatusUpdate) emitFailedRunMetric(sessionId, status string) {
	name := failedRunMetric(status, ca.isLoaderRun())
	if name == "" {
		return
	}
	if err := putFailedRunMetric(name); err != nil {
		log.Printf("%s WARNING the failed-run metric %s was not written: %v\n", sessionId, name, err)
		return
	}
	log.Printf("%s wrote the failed-run metric %s\n", sessionId, name)
}
