package compute_pipes

import (
	"strings"
	"testing"
	"time"
)

// The kill switch's half of a run that a node stopped: once
// cluster_config.kill_switch_min has passed, the reader returns ErrKillSwitch
// itself, unwrapped, which is what ProcessFilesAndReportStatus compares to
// record the node "interrupted" before it returns the error and the worker
// fails. The status update's half is in jets/datatable
// (TestAKillSwitchedRunIsFailedAndSaysWhy).
func TestTheKillSwitchStopsTheReader(t *testing.T) {
	restore := ComputePipesStart
	t.Cleanup(func() { ComputePipesStart = restore })

	for _, c := range []struct {
		name    string
		minutes int
		started time.Duration // how long ago the process started
		wantErr error
	}{
		{"unset", 0, 2 * time.Hour, nil},
		{"not reached", 60, time.Minute, nil},
		{"reached", 1, 2 * time.Minute, ErrKillSwitch},
	} {
		t.Run(c.name, func(t *testing.T) {
			ComputePipesStart = time.Now().Add(-c.started)
			reader, columns, size := dataSet411()
			cpCtx := ComputePipesContextTestBuilder{
				Compression:             "none",
				CpipesMode:              "sharding",
				Delimiter:               ',',
				Format:                  "csv",
				InputColumns:            columns,
				VariableFieldsPerRecord: true,
			}.build()
			cpCtx.CpConfig.ClusterConfig.KillSwitchMin = c.minutes

			computePipesInputCh := make(chan []any, 50)
			_, _, err := cpCtx.ReadCsvFile(
				&FileName{InFileKeyInfo: FileKeyInfo{key: "file/key", size: size}},
				reader, nil, nil, computePipesInputCh, nil)
			close(computePipesInputCh)
			if err != c.wantErr {
				t.Fatalf("got err %v, want %v", err, c.wantErr)
			}
		})
	}
	// The text is what the run's failure details carry, so it says what
	// happened and keeps the name a reader of older logs searches for.
	if msg := ErrKillSwitch.Error(); !strings.HasPrefix(msg, "ErrKillSwitch") ||
		!strings.Contains(msg, "kill_switch_min") {
		t.Errorf("ErrKillSwitch reads %q", msg)
	}
}
