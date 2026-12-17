package main

// The rotation against a scratch database (JETS_TEST_DSN, see testmain_test.go)
// and a fake Secrets Manager. The database user whose password rotates is a
// login role of the test's own; dsnOf points its credentials at the test's
// database.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/artisoft-io/jetstore/jets/dbtest"
	"github.com/artisoft-io/jetstore/jets/reportedevent"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The names of the four secrets in the tests' environment, and an ARN of the
// shape Secrets Manager sends.
const (
	testDbSecret      = "rdsSecretTEST-abc"
	testApiSecret     = "apiSecretTEST-def"
	testAdminSecret   = "adminPwdSecretTEST-ghi"
	testEncryptSecret = "encryptionKeySecretTEST-jkl"
	testArnPrefix     = "arn:aws:secretsmanager:us-east-1:000000000000:secret:"
)

func init() {
	jetsDnsSecret = testDbSecret
	awsApiSecret = testApiSecret
	awsJetsAdminPwdSecret = testAdminSecret
	jetsEncryptionKeySecret = testEncryptSecret
}

// logs captures the log for the test.
func logs(t *testing.T) *bytes.Buffer {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

// scratch is a test's database: the jetsapi tables, and a login role, with
// password initial, whose credentials the tests rotate.
type scratch struct {
	pool *pgxpool.Pool
	role string
}

var dsnOfMu sync.Mutex

func newScratch(t *testing.T, initial string) *scratch {
	t.Helper()
	pool := purgetest.DB(t, "rotate")
	// purgetest.DB writes source_period key 1 without its sequence, so the
	// failed job's period (datatable.InsertSourcePeriod) would take key 1.
	purgetest.Exec(t, pool, `SELECT setval(pg_get_serial_sequence('jetsapi.source_period', 'key'), 1)`)
	database := pool.Config().ConnConfig.Database
	role := dbtest.CreateRole(t, "rotator", "LOGIN SUPERUSER")
	setPassword(t, pool, role, initial)
	base := dbtest.DSN(t, database)
	dsnOfMu.Lock()
	saved := dsnOf
	dsnOf = func(credentials string) (string, error) {
		creds, err := parseDbCredentials(credentials)
		if err != nil {
			return "", err
		}
		u, err := url.Parse(base)
		if err != nil {
			return "", err
		}
		u.User = url.UserPassword(creds.Username, creds.Password)
		q := u.Query()
		q.Set("pool_max_conns", "1")
		u.RawQuery = q.Encode()
		return u.String(), nil
	}
	t.Cleanup(func() { dsnOf = saved; dsnOfMu.Unlock() })
	return &scratch{pool: pool, role: role}
}

// setPassword sets role's password from the test's own superuser connection,
// with format's own quoting.
func setPassword(t *testing.T, pool *pgxpool.Pool, role, password string) {
	t.Helper()
	var stmt string
	if err := pool.QueryRow(context.Background(), `SELECT format('ALTER ROLE %I PASSWORD %L', $1::text, $2::text)`,
		role, password).Scan(&stmt); err != nil {
		t.Fatal(err)
	}
	purgetest.Exec(t, pool, stmt)
}

// creds is a value of the database secret for the scratch role.
func (s *scratch) creds(password string) string {
	b, _ := json.Marshal(map[string]any{"engine": "postgres", "host": "localhost", "port": 5432,
		"username": s.role, "password": password})
	return string(b)
}

func (s *scratch) logsIn(t *testing.T, password string) bool {
	t.Helper()
	ok, _ := logsIn(context.Background(), s.creds(password))
	return ok
}

// reported reads the rows of jetsapi.reported_event, each as its source,
// code, message and details as text.
func (s *scratch) reported(t *testing.T) []string {
	t.Helper()
	rows, err := s.pool.Query(context.Background(), `SELECT severity, source, event_code, message, details::text
		FROM jetsapi.reported_event ORDER BY key`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (string, error) {
		var sev, src, code, msg, details string
		err := row.Scan(&sev, &src, &code, &msg, &details)
		return strings.Join([]string{sev, src, code, msg, details}, " | "), err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestTheAlreadySetCheckLogsIn(t *testing.T) {
	s := newScratch(t, "current-pw-1")
	ctx := context.Background()
	// The pending password does not log in: setSecret changes the password.
	if s.logsIn(t, "pending-pw-1") {
		t.Fatal("the pending password logs in before it is set")
	}
	changed, err := setDbPassword(ctx, s.creds("current-pw-1"), s.creds("pending-pw-1"))
	if err != nil || !changed {
		t.Fatalf("setDbPassword: changed %v, %v", changed, err)
	}
	if !s.logsIn(t, "pending-pw-1") || s.logsIn(t, "current-pw-1") {
		t.Error("after setSecret the pending password should log in and the current one should not")
	}
	// It does now: a retried setSecret changes nothing.
	changed, err = setDbPassword(ctx, s.creds("current-pw-1"), s.creds("pending-pw-1"))
	if err != nil || changed {
		t.Fatalf("setDbPassword again: changed %v, %v", changed, err)
	}
	if !s.logsIn(t, "pending-pw-1") {
		t.Error("the pending password no longer logs in")
	}
}

func TestRevert(t *testing.T) {
	s := newScratch(t, "current-pw-2")
	ctx := context.Background()
	// The password was never changed: nothing to revert, and no error.
	outcome, err := revertDbPassword(ctx, s.creds("current-pw-2"), s.creds("pending-pw-2"))
	if err != nil || outcome != revertNothingToDo {
		t.Fatalf("revert of an unchanged password: %s, %v", outcome, err)
	}
	if !s.logsIn(t, "current-pw-2") {
		t.Fatal("the current password no longer logs in")
	}
	// It was: the current password is restored.
	if _, err = setDbPassword(ctx, s.creds("current-pw-2"), s.creds("pending-pw-2")); err != nil {
		t.Fatal(err)
	}
	outcome, err = revertDbPassword(ctx, s.creds("current-pw-2"), s.creds("pending-pw-2"))
	if err != nil || outcome != revertRestored {
		t.Fatalf("revert: %s, %v", outcome, err)
	}
	if !s.logsIn(t, "current-pw-2") || s.logsIn(t, "pending-pw-2") {
		t.Error("after the revert the current password should log in and the pending one should not")
	}
}

func TestAPasswordWithAQuote(t *testing.T) {
	s := newScratch(t, "current-pw-3")
	ctx := context.Background()
	for _, pending := range []string{`it's`, `a'; DROP TABLE jetsapi.users; --`, `back\slash'`, `"dq" '' $$x$$`} {
		changed, err := setDbPassword(ctx, s.creds("current-pw-3"), s.creds(pending))
		if err != nil || !changed {
			t.Fatalf("%q: changed %v, %v", pending, changed, err)
		}
		if !s.logsIn(t, pending) {
			t.Fatalf("%q does not log in once set", pending)
		}
		outcome, err := revertDbPassword(ctx, s.creds("current-pw-3"), s.creds(pending))
		if err != nil || outcome != revertRestored {
			t.Fatalf("%q: revert %s, %v", pending, outcome, err)
		}
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.users`).Scan(&n); err != nil {
		t.Fatalf("jetsapi.users: %v", err)
	}
}

// fakeSecret is one secret in fakeStore: its versions' values and labels.
type fakeSecret struct {
	values map[string]string
	stages map[string][]string
}

// fakeStore stands for Secrets Manager. A secret id resolves to the secret
// whose name it contains, as an ARN contains the name.
type fakeStore struct {
	secrets   map[string]*fakeSecret
	updateErr error
}

func (f *fakeStore) secret(id string) (*fakeSecret, error) {
	for name, s := range f.secrets {
		if strings.Contains(id, name) {
			return s, nil
		}
	}
	return nil, fmt.Errorf("ResourceNotFoundException: secret %s", id)
}

func (f *fakeStore) DescribeSecret(id string) (*secretsmanager.DescribeSecretOutput, error) {
	s, err := f.secret(id)
	if err != nil {
		return nil, err
	}
	return &secretsmanager.DescribeSecretOutput{RotationEnabled: aws.Bool(true), VersionIdsToStages: s.stages}, nil
}

func (f *fakeStore) GetSecretValue(id, label string) (string, error) {
	s, err := f.secret(id)
	if err != nil {
		return "", err
	}
	for version, labels := range s.stages {
		for _, l := range labels {
			if v, ok := s.values[version]; ok && l == label {
				return v, nil
			}
		}
	}
	return "", fmt.Errorf("ResourceNotFoundException: no version of %s at %s", id, label)
}

func (f *fakeStore) GetCurrentSecretValue(id string) (string, error) {
	return f.GetSecretValue(id, "AWSCURRENT")
}

func (f *fakeStore) GetRandomPassword(string, int) (string, error) { return "random-pw", nil }

func (f *fakeStore) PutSecretValue(id, value, label, version string) error {
	s, err := f.secret(id)
	if err != nil {
		return err
	}
	s.values[version] = value
	s.stages[version] = append(s.stages[version], label)
	return nil
}

func (f *fakeStore) UpdateSecretVersionStage(id, label, moveTo, removeFrom string) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	s, err := f.secret(id)
	if err != nil {
		return err
	}
	var kept []string
	for _, l := range s.stages[removeFrom] {
		if l != label {
			kept = append(kept, l)
		}
	}
	s.stages[removeFrom] = append(kept, "AWSPREVIOUS")
	s.stages[moveTo] = append(s.stages[moveTo], label)
	return nil
}

// store is a fake Secrets Manager whose database secret has the current
// value current (version v1) and, when pending is not empty, the pending
// value pending (version v2), and whose admin password secret has a current
// value only.
func (s *scratch) store(current, pending string) *fakeStore {
	db := &fakeSecret{
		values: map[string]string{"v1": s.creds(current)},
		stages: map[string][]string{"v1": {"AWSCURRENT"}},
	}
	if pending != "" {
		db.values["v2"] = s.creds(pending)
		db.stages["v2"] = []string{"AWSPENDING"}
	}
	return &fakeStore{secrets: map[string]*fakeSecret{
		testDbSecret: db,
		testAdminSecret: {values: map[string]string{"a1": "admin-current"},
			stages: map[string][]string{"a1": {"AWSCURRENT"}, "a2": {"AWSPENDING"}}},
	}}
}

func dbEvent(step string) RotateSecretEvent {
	return RotateSecretEvent{Step: step, SecretId: testArnPrefix + testDbSecret + "-Xyz12", ClientRequestToken: "v2"}
}

// The rotation that failed every week: a pending version whose password was
// never set. With the check logging in, the next rotation sets it, tests it
// and finishes, and reports nothing.
func TestAStuckPendingVersionRotates(t *testing.T) {
	s := newScratch(t, "current-pw-4")
	ctx := context.Background()
	sm := s.store("current-pw-4", "pending-pw-4")
	for _, step := range []string{"createSecret", "setSecret", "testSecret", "finishSecret"} {
		if err := rotate(ctx, sm, dbEvent(step)); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
	}
	if !s.logsIn(t, "pending-pw-4") || s.logsIn(t, "current-pw-4") {
		t.Error("the database password is not the rotated one")
	}
	if got, _ := sm.GetCurrentSecretValue(testDbSecret); got != s.creds("pending-pw-4") {
		t.Error("AWSCURRENT did not move to the pending version")
	}
	var last string
	if err := s.pool.QueryRow(ctx, `SELECT secret FROM jetsapi.secret_rotation`).Scan(&last); err != nil || last != testDbSecret {
		t.Errorf("secret_rotation: %q, %v", last, err)
	}
	if got := s.reported(t); len(got) != 0 {
		t.Errorf("reported: %v", got)
	}
}

// A failed test whose password was never changed: one row, the revert a
// logged no-op, no password in the row or the error.
func TestAFailedTestIsReported(t *testing.T) {
	s := newScratch(t, "current-pw-5")
	ctx := context.Background()
	sm := s.store("current-pw-5", "pending-pw-5")
	logged := logs(t)
	err := rotate(ctx, sm, dbEvent("testSecret"))
	if err == nil || !strings.Contains(err.Error(), "failed to test the database connection") {
		t.Fatalf("the step returned %v", err)
	}
	if !strings.Contains(logged.String(), "Nothing to revert") {
		t.Errorf("the log does not say there was nothing to revert:\n%s", logged)
	}
	got := s.reported(t)
	if len(got) != 1 {
		t.Fatalf("reported %d rows: %v", len(got), got)
	}
	row := got[0]
	for _, want := range []string{"error | rotate_secret | secret_rotation_step_failed",
		`"step": "testSecret"`, `"revert": "nothing_to_revert"`, `"secret_role": "database"`,
		`"secret_name": "` + testDbSecret + `-Xyz12"`, `"version_id": "v2"`, "password authentication failed"} {
		if !strings.Contains(row, want) {
			t.Errorf("the row has no %s: %s", want, row)
		}
	}
	for _, secret := range []string{"current-pw-5", "pending-pw-5"} {
		if strings.Contains(row, secret) || strings.Contains(err.Error(), secret) || strings.Contains(logged.String(), secret) {
			t.Errorf("%s is in the row, the error or the log", secret)
		}
	}
	if strings.Contains(row, "000000000000") {
		t.Error("the row names the account")
	}
}

// The password was set, and the test failed after it logged in: the revert
// restores the current password and the row says so.
func TestARevertedTestIsReported(t *testing.T) {
	s := newScratch(t, "current-pw-6")
	ctx := context.Background()
	sm := s.store("current-pw-6", "pending-pw-6")
	if err := rotate(ctx, sm, dbEvent("setSecret")); err != nil {
		t.Fatal(err)
	}
	// A test that fails after logging in (its query fails) cannot be made to
	// happen on a scratch server, so the step's test is stood in for: the
	// revert and the report run as rotate runs them after a failed test.
	r := newRotation(sm, &RotateSecretEvent{Step: "testSecret", SecretId: dbEvent("").SecretId, ClientRequestToken: "v2"})
	r.revertDbPassword(ctx, errors.New("error: failed to test the database connection: a query failed"))
	r.report(ctx, errors.New("error: failed to test the database connection: a query failed"))
	if r.revert != revertRestored {
		t.Fatalf("revert: %s, %v", r.revert, r.revertErr)
	}
	if !s.logsIn(t, "current-pw-6") || s.logsIn(t, "pending-pw-6") {
		t.Error("the current password was not restored")
	}
	got := s.reported(t)
	if len(got) != 1 || !strings.Contains(got[0], `"revert": "restored"`) {
		t.Errorf("reported: %v", got)
	}
}

// The step's failure is reported with the pending credential when the
// current one does not log in, and its error returned all the same.
func TestTheReportFallsBackToThePendingCredential(t *testing.T) {
	s := newScratch(t, "pending-pw-7")
	ctx := context.Background()
	sm := s.store("current-pw-7", "pending-pw-7")
	sm.updateErr = errors.New("InternalServiceError: try again")
	err := rotate(ctx, sm, dbEvent("finishSecret"))
	if err == nil || !strings.Contains(err.Error(), "InternalServiceError") {
		t.Fatalf("the step returned %v", err)
	}
	got := s.reported(t)
	if len(got) != 1 || !strings.Contains(got[0], `"step": "finishSecret"`) || !strings.Contains(got[0], `"revert": "not_attempted"`) {
		t.Errorf("reported: %v", got)
	}
}

// Another secret's failure is reported with the database secret's current
// value; a report that cannot be written changes nothing the step returns.
func TestAnotherSecretsFailureIsReported(t *testing.T) {
	s := newScratch(t, "current-pw-8")
	ctx := context.Background()
	sm := s.store("current-pw-8", "")
	event := RotateSecretEvent{Step: "setSecret", SecretId: testArnPrefix + testAdminSecret + "-Q1", ClientRequestToken: "a2"}
	// The admin secret has no pending value: setSecret fails reading it.
	err := rotate(ctx, sm, event)
	if err == nil {
		t.Fatal("setSecret succeeded")
	}
	got := s.reported(t)
	if len(got) != 1 || !strings.Contains(got[0], `"secret_role": "admin_password"`) || !strings.Contains(got[0], `"step": "setSecret"`) {
		t.Fatalf("reported: %v", got)
	}
	if strings.Contains(got[0], "admin-current") {
		t.Error("the admin password is in the row")
	}

	// Without the table: logged, and the step's error is unchanged.
	purgetest.Exec(t, s.pool, `DROP TABLE jetsapi.reported_event`)
	logged := logs(t)
	err2 := rotate(ctx, sm, event)
	if err2 == nil || err2.Error() != err.Error() {
		t.Errorf("the step returned %v, want %v", err2, err)
	}
	if !strings.Contains(logged.String(), "while writing reported event "+reportedevent.SecretRotationStepFailed) {
		t.Errorf("the failed write is not logged:\n%s", logged)
	}
}

// Neither credential logs in: the log is the signal, and the step's error is
// returned.
func TestNoCredentialLogsIn(t *testing.T) {
	s := newScratch(t, "something-else")
	ctx := context.Background()
	sm := s.store("current-pw-9", "pending-pw-9")
	logged := logs(t)
	err := rotate(ctx, sm, dbEvent("testSecret"))
	if err == nil {
		t.Fatal("testSecret succeeded")
	}
	if !strings.Contains(logged.String(), "was not recorded in the database") {
		t.Errorf("the log:\n%s", logged)
	}
	for _, secret := range []string{"current-pw-9", "pending-pw-9"} {
		if strings.Contains(logged.String(), secret) {
			t.Errorf("%s is in the log", secret)
		}
	}
}
