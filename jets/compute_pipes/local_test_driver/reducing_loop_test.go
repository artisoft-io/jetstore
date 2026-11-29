package main

import (
	"errors"
	"testing"

	"github.com/artisoft-io/jetstore/jets/compute_pipes"
)

// The reducing loop reads the start's error before NoMoreTask: a start that
// fails ends the run as failed, whatever its result says. Until 2026-11-29 the
// loop tested NoMoreTask first, so an error returned with NoMoreTask set would
// have ended the run as completed. StartReducingComputePipes sets NoMoreTask
// only on returning no error today, so no run did.
func TestTheReducingLoopReadsTheStartsErrorFirst(t *testing.T) {
	startErr := errors.New("the start failed")
	cases := []struct {
		name       string
		noMoreTask bool
		err        error
		wantDone   bool
		wantErr    error
	}{
		{"a step to run", false, nil, false, nil},
		{"no step left", true, nil, true, nil},
		{"the start failed", false, startErr, false, startErr},
		{"the start failed with no step left", true, startErr, false, startErr},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			done, err := reducingStartDone(compute_pipes.ComputePipesRun{NoMoreTask: c.noMoreTask}, c.err)
			if done != c.wantDone || !errors.Is(err, c.wantErr) || (err == nil) != (c.wantErr == nil) {
				t.Errorf("reducingStartDone = (%v, %v), want (%v, %v)", done, err, c.wantDone, c.wantErr)
			}
		})
	}
}
