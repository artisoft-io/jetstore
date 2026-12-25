package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/rulestest"
)

func TestExitStatusOf(t *testing.T) {
	for _, c := range []struct {
		status string
		flag   bool
		want   int
	}{
		{rulestest.StatusPass, false, 0},
		{rulestest.StatusFail, false, 0},
		{rulestest.StatusError, false, 0},
		{rulestest.StatusPass, true, 0},
		{rulestest.StatusFail, true, 3},
		{rulestest.StatusError, true, 3},
	} {
		if got := exitStatusOf(&rulestest.Result{Status: c.status}, c.flag); got != c.want {
			t.Errorf("%s, -exit_status %v: exit status %d, want %d", c.status, c.flag, got, c.want)
		}
	}
}

const exitStatusChildEnv = "JETS_RULES_UNIT_TEST_EXIT_STATUS_CHILD"

// The command itself, in a child process, on a test that ends in error (no
// workspace is named): the result file is written either way, and only
// -exit_status changes the exit status. A result that cannot be written stays 1.
func TestTheCommandsExitStatus(t *testing.T) {
	if args := os.Getenv(exitStatusChildEnv); args != "" {
		os.Args = append(os.Args[:1], strings.Split(args, "\n")...)
		main()
		t.Fatal("main returned") // not reached: main exits
	}
	out := filepath.Join(t.TempDir(), "result.json")
	noDir := filepath.Join(t.TempDir(), "none", "result.json")
	for _, c := range []struct {
		args    []string
		want    int
		written bool
	}{
		{[]string{"-out", out, "t.tst.json"}, 0, true},
		{[]string{"-out", out, "-exit_status", "t.tst.json"}, 3, true},
		{[]string{"-out", noDir, "-exit_status", "t.tst.json"}, 1, false},
		{[]string{"-exit_status", "t.tst.json"}, 2, false},
	} {
		os.Remove(out)
		cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), "WORKSPACES_HOME=", "WORKSPACE=", exitStatusChildEnv+"="+strings.Join(c.args, "\n"))
		output, err := cmd.CombinedOutput()
		got := 0
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			got = exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%v: exit status %d, want %d\n%s", c.args, got, c.want, output)
		}
		if _, err := os.Stat(out); (err == nil) != c.written {
			t.Errorf("%v: result file written %v, want %v", c.args, err == nil, c.written)
		}
	}
}
