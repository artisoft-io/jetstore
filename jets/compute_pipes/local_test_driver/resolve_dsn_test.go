package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestResolveDsn(t *testing.T) {
	var read []string
	fromSecret := func(secret string) (string, error) {
		read = append(read, secret)
		if secret == "bad" {
			return "", errors.New("no such secret")
		}
		return "postgresql://from-secret", nil
	}
	for _, c := range []struct {
		uri, secret, want, wantErr string
		reads                      int
	}{
		{"postgresql://given", "", "postgresql://given", "", 0},
		{"postgresql://given", "some-secret", "postgresql://given", "", 0},
		{"", "some-secret", "postgresql://from-secret", "", 1},
		{"", "bad", "", "no such secret", 1},
		{"", "", "", "JETS_DSN_URI_VALUE or JETS_DSN_SECRET", 0},
	} {
		read = nil
		got, err := resolveDsn(c.uri, c.secret, fromSecret)
		if got != c.want || len(read) != c.reads || (err == nil) != (c.wantErr == "") ||
			(err != nil && !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("uri %q, secret %q: got %q, %v, secrets read %v", c.uri, c.secret, got, err, read)
		}
	}
}

// main takes the connection string from the environment through resolveDsn: with
// JETS_DSN_URI_VALUE and no secret, the arguments are accepted, and the run fails
// only at the database, on the port the connection string names.
func TestTheDriverRunsWithoutADsnSecret(t *testing.T) {
	out := runDriver(t, "JETS_DSN_URI_VALUE=postgresql://u:p@127.0.0.1:1/db", "JETS_DSN_SECRET=")
	if strings.Contains(out, "** error:") || !strings.Contains(out, "127.0.0.1:1") {
		t.Errorf("with JETS_DSN_URI_VALUE:\n%s", out)
	}
	out = runDriver(t, "JETS_DSN_URI_VALUE=", "JETS_DSN_SECRET=")
	if !strings.Contains(out, "** error: the database connection must be provided") {
		t.Errorf("with neither:\n%s", out)
	}
}

const driverChildEnv = "JETS_LOCAL_TEST_DRIVER_CHILD"

// runDriver runs main in a child process and returns what it printed. The other
// required variables are set, and dev mode, so that nothing is fetched from S3.
func runDriver(t *testing.T, env ...string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDriverChild$")
	cmd.Env = append(os.Environ(), driverChildEnv+"=1", "JETS_REGION=us-east-1", "JETS_BUCKET=b",
		"JETS_s3_INPUT_PREFIX=in", "JETS_s3_OUTPUT_PREFIX=out", "USING_SSH_TUNNEL=1", "JETSTORE_DEV_MODE=1")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("the driver ended with no error:\n%s", out)
	}
	return string(out)
}

func TestDriverChild(t *testing.T) {
	if os.Getenv(driverChildEnv) == "" {
		t.Skip("run by runDriver")
	}
	os.Args = append(os.Args[:1], "-pipeline_execution_key=1", "-file_key=in/f", "-session_id=1")
	main()
}
