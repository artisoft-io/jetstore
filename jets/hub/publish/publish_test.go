package publish

// The publisher against a real database and a directory store. Needs
// JETS_TEST_DSN and is skipped otherwise (jets/sessionpurge/purgetest). Run with
// -count=1: the tests read jets_schema.json, which the test cache does not see.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/dbtest"
	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

const self = "spoke-one"

// selfAccount is the spoke's own AWS account, the first segment of its keys.
const selfAccount = "111111111111"

// forbidden is what the seeded rows carry and no batch may: a file key, an
// email, failure details, the input span, an anomaly's subject and expected
// basis, a member's date in a value, prose in a value, a hypothesis's cause and
// evidence, the ids whose digests are sent, a session id, and an alarm's reason.
var forbidden = []string{
	"secret-file.csv", "client=clientA", "leak@example.com", "123-45-6789", "987654", "876543",
	"member_ssn_col", "1999-04-03", "seven days late", "cause sentence", "anomaly|", "hyp-1", "inc-1",
	"sess-111", "Threshold crossed", "reason data",
}

// fakeCloudWatch answers DescribeAlarms with one metric alarm whose reason
// carries what may not be sent.
type fakeCloudWatch struct {
	asked [][]string
	state cwtypes.StateValue
	at    time.Time
}

func (f *fakeCloudWatch) DescribeAlarms(ctx context.Context, in *cloudwatch.DescribeAlarmsInput,
	opts ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	f.asked = append(f.asked, in.AlarmNames)
	return &cloudwatch.DescribeAlarmsOutput{MetricAlarms: []cwtypes.MetricAlarm{{
		AlarmName:             aws.String("CPUUtilizationAlarmTwo"),
		StateValue:            f.state,
		StateReason:           aws.String("Threshold crossed: 1 datapoint for leak@example.com"),
		StateReasonData:       aws.String(`{"reason data": "123-45-6789"}`),
		StateUpdatedTimestamp: aws.Time(f.at),
	}}}, nil
}

// newDB is a scratch database with the jetsapi tables and the agentic layer's.
func newDB(t *testing.T, name string) *pgxpool.Pool {
	t.Helper()
	pool := purgetest.DB(t, name)
	if err := audit.InstallSchema(context.Background(), pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

// seed writes source rows of every kind, each carrying something that may not
// be sent.
func seed(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.workspace_version (version, workspace_name, workspace_commit)
		VALUES ('v41', 'ws', 'not a sha'), ('v42', 'ws', 'abcdef1234567')`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.input_registry (key, client, org, object_type, file_key, source_period_key,
		  table_name, source_type, session_id, user_email)
		VALUES (1, 'clientA', 'orgB', 'Claims', 'client=clientA/object_type=Claims/secret-file.csv', 1,
		  'claims', 'file', 'sess-000', 'leak@example.com')`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_execution_status (key, pipeline_config_key, main_input_registry_key,
		  main_input_file_key, client, process_name, main_object_type, input_session_id, session_id, source_period_key,
		  status, failure_details, user_email, start_time, last_update, failure_class, failure_source,
		  workspace_version, main_input_records_count, input_span_days, input_core_span_days, dropped_records_count)
		VALUES
		  (10, 1, 1, 'client=clientA/object_type=Claims/secret-file.csv', 'clientA', 'ProcA', 'Claims', 'sess-000',
		   'sess-111', 1, 'failed', 'SSN 123-45-6789 in row 3', 'leak@example.com',
		   (now() AT TIME ZONE 'UTC') - interval '1 hour', (now() AT TIME ZONE 'UTC') - interval '10 minutes',
		   'States.TaskFailed', 'lambda_error_message', 'v42', 5, 987654, 876543, 0),
		  (11, 1, NULL, NULL, 'clientA', 'ProcA', 'Claims', 'sess-000',
		   'sess-112', 1, 'completed', NULL, 'leak@example.com',
		   (now() AT TIME ZONE 'UTC') - interval '1 hour', (now() AT TIME ZONE 'UTC') - interval '9 minutes',
		   '', '', '', 1234, 987654, 876543, NULL),
		  (12, 1, 1, 'client=clientA/object_type=Claims/secret-file.csv', 'clientA', 'ProcA', 'Claims', 'sess-000',
		   'sess-113', 1, 'completed', NULL, 'leak@example.com',
		   (now() AT TIME ZONE 'UTC') - interval '9 days', (now() AT TIME ZONE 'UTC') - interval '8 days',
		   '', '', '', 1234, 987654, 876543, NULL)`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.anomaly (anomaly_id, detected_at, anomaly_session_id, anomaly_subject_type,
		  anomaly_subject_ref, anomaly_signal_type, anomaly_observed_value, anomaly_expected_min, anomaly_expected_max,
		  anomaly_expected_basis, anomaly_deviation_magnitude, anomaly_confounders, anomaly_detector_ref)
		VALUES
		  ('anomaly|jetsapi.claims|sess-111|1', now() - interval '1 hour', 'sess-111', 'column', 'member_ssn_col',
		   'distribution', '0.25', '1999-04-03', '7', 'expected because leak@example.com said so', 3.5, '{}', 'det'),
		  ('anomaly|feed|sess-111|2', now() - interval '1 hour', 'sess-111', 'feed', 'member_ssn_col',
		   'freshness', '2026-12-01', 'seven days late', '12.5', 'basis', NULL, '{}', 'det'),
		  ('anomaly|old|sess-111|3', now() - interval '30 days', 'sess-111', 'feed', 'member_ssn_col',
		   'volume', '100', NULL, NULL, 'basis', NULL, '{}', 'det')`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.incident (incident_id, incident_session_id, incident_detected_at, incident_locus,
		  severity, status, incident_confounders, incident_model_version)
		VALUES ('inc-1', 'sess-111', now() - interval '30 minutes', 'job_failed', 'high', 'detected', '{}', 'm')`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.hypothesis (hypothesis_id, hypothesis_incident_ref, cause, cause_category,
		  confidence, rank, supporting_evidence, contradicting_evidence, hypothesis_locus, basis)
		VALUES ('hyp-1', 'inc-1', 'a cause sentence naming leak@example.com', 'parse_failure', 0.7, 1,
		  '[{"statement": "SSN 123-45-6789"}]', '[]', 'job_failed', '{}')`)
}

func newPublisher(t *testing.T, pool *pgxpool.Pool) (*Publisher, *transport.DirStore, *fakeCloudWatch) {
	t.Helper()
	t.Setenv(contract.NoACODataEnv, "")
	store, err := transport.NewDirStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cw := &fakeCloudWatch{state: cwtypes.StateValueAlarm, at: time.Now().Add(-time.Hour)}
	return &Publisher{
		DB: func() *pgxpool.Pool { return pool }, Store: store, StackID: self, Account: selfAccount,
		JetstoreVersion: "2026.12.20", WorkspaceName: "ws",
		Alarms: &CloudWatchAlarms{API: cw, Names: []string{"CPUUtilizationAlarmTwo", "autoServerFailedTwo"}},
	}, store, cw
}

// written reads every batch the store holds, in order, raw and decoded.
func written(t *testing.T, store *transport.DirStore) ([][]byte, []contract.Envelope) {
	t.Helper()
	ctx := context.Background()
	prefix, _ := transport.Prefix(transport.Address{Account: selfAccount, StackID: self}, transport.Telemetry)
	keys, _, err := store.List(ctx, prefix, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	var raws [][]byte
	var envs []contract.Envelope
	for _, k := range keys {
		raw, err := store.Get(ctx, k)
		if err != nil {
			t.Fatal(err)
		}
		b, err := contract.DecodeBatch(raw)
		if err != nil {
			t.Fatalf("%s does not decode: %v", k, err)
		}
		ok, _ := transport.ParseKey(k)
		if b.BatchID != ok.Name {
			t.Errorf("batch %s is at %s", b.BatchID, k)
		}
		raws = append(raws, raw)
		envs = append(envs, b.Envelopes...)
	}
	return raws, envs
}

func byKind(envs []contract.Envelope) map[contract.Kind][]contract.Envelope {
	out := map[contract.Kind][]contract.Envelope{}
	for _, e := range envs {
		out[e.Kind] = append(out[e.Kind], e)
	}
	return out
}

// Each kind is built from the seeded rows, and nothing the contract does not
// name reaches a batch: the assertions are on the batch's bytes.
func TestEachKindIsBuiltAndNothingElseIsSent(t *testing.T) {
	pool := newDB(t, "hub_publish_kinds")
	seed(t, pool)
	p, store, cw := newPublisher(t, pool)
	res, err := p.Cycle(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Batches) != 1 {
		t.Fatalf("%d batches, want 1: %+v", len(res.Batches), res)
	}
	raws, envs := written(t, store)
	for _, raw := range raws {
		for _, f := range forbidden {
			if bytes.Contains(raw, []byte(f)) {
				t.Errorf("the batch carries %q:\n%s", f, raw)
			}
		}
	}
	all := string(bytes.Join(raws, nil))
	kinds := byKind(envs)

	if fs := kinds[contract.KindFleetState]; len(fs) != 1 {
		t.Errorf("%d fleet_state, want 1", len(fs))
	} else {
		r := fs[0].Record.(*contract.FleetState)
		if r.JetstoreVersion != "2026.12.20" || r.WorkspaceName != "ws" || *r.WorkspaceVersion != "v42" ||
			*r.WorkspaceCommit != "abcdef1234567" || r.PublisherContractVersion != contract.ContractVersion {
			t.Errorf("fleet_state %+v", r)
		}
	}

	runs := map[int64]*contract.PipelineRun{}
	for _, e := range kinds[contract.KindPipelineRun] {
		r := e.Record.(*contract.PipelineRun)
		runs[r.RunKey] = r
	}
	if len(runs) != 2 || runs[10] == nil || runs[11] == nil {
		t.Fatalf("runs %v, want 10 and 11 (12 is older than the first window)", runs)
	}
	if r := runs[10]; *r.Org != "orgB" || r.Client != "clientA" || r.Status != "failed" || *r.FailureClass != "States.TaskFailed" ||
		*r.FailureSource != "lambda_error_message" || *r.WorkspaceVersion != "v42" || !r.MainInputRecordsCount.Suppressed() ||
		r.StartTime.Location() != time.UTC || time.Since(r.LastUpdate) > 11*time.Minute || time.Since(r.LastUpdate) < 9*time.Minute {
		t.Errorf("run 10: %+v (last_update read as UTC is %v ago)", r, time.Since(r.LastUpdate))
	}
	if r := runs[11]; r.Org != nil || r.FailureClass != nil || r.WorkspaceVersion != nil || r.DroppedRecordsCount != nil {
		t.Errorf("run 11 has %v %v %v %v, want nulls", r.Org, r.FailureClass, r.WorkspaceVersion, r.DroppedRecordsCount)
	} else if n, ok := r.MainInputRecordsCount.Value(); !ok || n != 1234 {
		t.Errorf("run 11's count is %v", r.MainInputRecordsCount)
	}

	if as := kinds[contract.KindAlarmState]; len(as) != 1 {
		t.Errorf("%d alarm_state, want 1", len(as))
	} else if r := as[0].Record.(*contract.AlarmState); r.AlarmName != "CPUUtilizationAlarmTwo" || r.State != "ALARM" {
		t.Errorf("alarm_state %+v", r)
	}
	if len(cw.asked) != 1 || !slices.Equal(cw.asked[0], []string{"CPUUtilizationAlarmTwo", "autoServerFailedTwo"}) {
		t.Errorf("DescribeAlarms was asked for %v, want the stack's names only", cw.asked)
	}

	dets := map[string]*contract.Detection{}
	for _, e := range kinds[contract.KindDetection] {
		r := e.Record.(*contract.Detection)
		dets[r.DetectionRef] = r
	}
	if len(dets) != 3 {
		t.Fatalf("%d detections, want 3 (the 30-day-old anomaly is past the horizon)", len(dets))
	}
	a1 := dets[contract.RefOf("anomaly|jetsapi.claims|sess-111|1")]
	a2 := dets[contract.RefOf("anomaly|feed|sess-111|2")]
	h1 := dets[contract.RefOf("hyp-1")]
	if a1 == nil || a2 == nil || h1 == nil {
		t.Fatalf("detections %v", dets)
	}
	if string(*a1.ObservedValue) != "0.25" || a1.ExpectedMin != nil || string(*a1.ExpectedMax) != contract.SuppressedMarker ||
		*a1.SignalType != "distribution" || *a1.SubjectType != "column" || a1.RunKey == nil || *a1.RunKey != 10 {
		t.Errorf("anomaly 1: %+v", a1)
	}
	if string(*a2.ObservedValue) != "2026-12-01" || a2.ExpectedMin != nil || string(*a2.ExpectedMax) != "12.5" {
		t.Errorf("anomaly 2: observed %v min %v max %v", a2.ObservedValue, a2.ExpectedMin, a2.ExpectedMax)
	}
	if h1.DetectionKind != contract.DetectionHypothesis || *h1.CauseCategory != "parse_failure" || *h1.Locus != "job_failed" ||
		*h1.Confidence != 0.7 || *h1.RunKey != 10 || h1.SignalType != nil {
		t.Errorf("hypothesis: %+v", h1)
	}
	for _, e := range envs {
		if e.Origin != self || e.Sender != self || len(e.Path) != 0 {
			t.Errorf("a %s envelope has origin %s, path %v, sender %s", e.Kind, e.Origin, e.Path, e.Sender)
		}
	}
	if !strings.Contains(all, `"1-10"`) {
		t.Error("no count was suppressed")
	}

	// The next cycle sends the heartbeat, and nothing already sent: the runs and
	// the detections are in the ledger, the alarm is unchanged.
	if _, err := p.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, envs = written(t, store)
	kinds = byKind(envs)
	if len(kinds[contract.KindFleetState]) != 2 || len(kinds[contract.KindPipelineRun]) != 2 ||
		len(kinds[contract.KindDetection]) != 3 || len(kinds[contract.KindAlarmState]) != 1 {
		t.Errorf("after two cycles: %d fleet_state, %d pipeline_run, %d detection, %d alarm_state; want 2, 2, 3, 1",
			len(kinds[contract.KindFleetState]), len(kinds[contract.KindPipelineRun]),
			len(kinds[contract.KindDetection]), len(kinds[contract.KindAlarmState]))
	}

	// A run that changes is sent again; an alarm that changes state is sent
	// again; an alarm unchanged for a day is sent again.
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_execution_status SET status = 'completed',
		last_update = (now() AT TIME ZONE 'UTC') - interval '3 minutes' WHERE key = 10`)
	cw.state, cw.at = cwtypes.StateValueOk, time.Now().Add(-5*time.Minute)
	if _, err := p.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	purgetest.Exec(t, pool, `UPDATE jetsapi.spoke_publish_ledger SET sent_at = now() - interval '25 hours' WHERE stream = 'alarm_state'`)
	if _, err := p.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, envs = written(t, store)
	kinds = byKind(envs)
	var states []string
	for _, e := range kinds[contract.KindAlarmState] {
		states = append(states, e.Record.(*contract.AlarmState).State)
	}
	if !slices.Equal(states, []string{"ALARM", "OK", "OK"}) {
		t.Errorf("the alarm was sent as %v, want ALARM, then OK when it changed, then OK a day later", states)
	}
	if n := len(kinds[contract.KindPipelineRun]); n != 3 {
		t.Errorf("%d pipeline_run after the run changed, want 3", n)
	}

	var stream, lastBatch string
	if err := pool.QueryRow(context.Background(), `SELECT stream, last_batch FROM jetsapi.spoke_publish_state
		WHERE stream = 'pipeline_run' AND watermark IS NOT NULL AND last_error_class IS NULL`).Scan(&stream, &lastBatch); err != nil {
		t.Errorf("no pipeline_run state: %v", err)
	}
}

// insertRun writes run key of the seed's shape, its last_update ago before db's
// clock: db is the pool, or an open transaction whose now() is its start.
func insertRun(t *testing.T, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, key int, ago string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), `INSERT INTO jetsapi.pipeline_execution_status (key, pipeline_config_key,
		  client, process_name, main_object_type, input_session_id, session_id, source_period_key, status, user_email,
		  start_time, last_update, main_input_records_count)
		VALUES ($1::int, 1, 'clientA', 'ProcA', 'Claims', 'sess-000', 'sess-'||$1::int::text, 1, 'completed', 'leak@example.com',
		  (now() AT TIME ZONE 'UTC') - interval '1 hour', (now() AT TIME ZONE 'UTC') - $2::interval, 1234)`, key, ago); err != nil {
		t.Fatal(err)
	}
}

// runsSent is the pipeline_run records in the store, by run key, in the order
// they were sent.
func runsSent(t *testing.T, store *transport.DirStore) map[int64][]*contract.PipelineRun {
	t.Helper()
	_, envs := written(t, store)
	out := map[int64][]*contract.PipelineRun{}
	for _, e := range byKind(envs)[contract.KindPipelineRun] {
		r := e.Record.(*contract.PipelineRun)
		out[r.RunKey] = append(out[r.RunKey], r)
	}
	return out
}

// A run whose status transaction began before a cycle and committed after it
// has a last_update that cycle had passed, and the next cycle sends it. A run
// sent and unchanged is not sent again; a run whose counts are written after
// its status, without a new last_update (UpdateRunInputSummary), is sent again
// with them; and the ledger keeps no run from before the look-back.
func TestARunCommittedLateIsSentByTheNextCycle(t *testing.T) {
	pool := newDB(t, "hub_publish_late")
	p, store, _ := newPublisher(t, pool)
	p.Alarms = nil
	ctx := context.Background()
	cycle := func() {
		t.Helper()
		if _, err := p.Cycle(ctx); err != nil {
			t.Fatal(err)
		}
	}
	insertRun(t, pool, 20, "1 minute")
	cycle()

	// Run 21's transaction began ten minutes ago and is still open.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	insertRun(t, tx, 21, "10 minutes")
	cycle()
	if sent := runsSent(t, store); len(sent) != 1 || len(sent[20]) != 1 {
		t.Fatalf("before run 21 committed: %v, want run 20 once", sent)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	cycle()
	cycle()
	sent := runsSent(t, store)
	if len(sent[21]) != 1 {
		t.Errorf("run 21, committed after the cycle that passed its last_update, was sent %d times, want once", len(sent[21]))
	}
	if len(sent[20]) != 1 {
		t.Errorf("run 20, unchanged, was sent %d times, want once", len(sent[20]))
	}

	// The counts written after the status, last_update unchanged.
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_execution_status SET main_input_records_count = 5000 WHERE key = 20`)
	cycle()
	sent = runsSent(t, store)
	if len(sent[20]) != 2 {
		t.Fatalf("run 20 was sent %d times after its count changed, want twice", len(sent[20]))
	}
	if n, ok := sent[20][1].MainInputRecordsCount.Value(); !ok || n != 5000 {
		t.Errorf("run 20 was sent again with count %v, want 5000", sent[20][1].MainInputRecordsCount)
	}

	// A ledger entry from before the look-back is pruned; the others stay.
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.spoke_publish_ledger (stream, item, fingerprint, item_at, sent_at)
		VALUES ('pipeline_run', '999', 'x', now() - interval '25 hours', now() - interval '25 hours')`)
	cycle()
	var items []string
	rows, err := pool.Query(ctx, `SELECT item FROM jetsapi.spoke_publish_ledger WHERE stream = 'pipeline_run' ORDER BY item`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var item string
		if err := rows.Scan(&item); err != nil {
			t.Fatal(err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(items, []string{"20", "21"}) {
		t.Errorf("the ledger holds runs %v, want 20 and 21 (999 is from before the look-back)", items)
	}
	if sent := runsSent(t, store); len(sent[20]) != 2 || len(sent[21]) != 1 || len(sent) != 2 {
		t.Errorf("after the last cycle: %v", sent)
	}
}

// Suppression is on unless the deployment turns it off: with JETS_HUB_NO_ACO_DATA
// unset a count of 5 is sent as the marker, and with it true as 5.
func TestSuppressionIsOnByDefault(t *testing.T) {
	for _, noAco := range []string{"", "true"} {
		pool := newDB(t, "hub_publish_suppress")
		seed(t, pool)
		p, store, _ := newPublisher(t, pool)
		t.Setenv(contract.NoACODataEnv, noAco)
		if _, err := p.Cycle(context.Background()); err != nil {
			t.Fatal(err)
		}
		raws, _ := written(t, store)
		all := string(bytes.Join(raws, nil))
		suppressed := strings.Contains(all, `"main_input_records_count":"1-10"`)
		sent := strings.Contains(all, `"main_input_records_count":5`)
		if want := noAco == ""; suppressed != want || sent == want {
			t.Errorf("%s=%q: suppressed %v, sent as 5 %v", contract.NoACODataEnv, noAco, suppressed, sent)
		}
	}
}

// failingStore refuses every put, with an error whose text quotes data.
type failingStore struct {
	transport.Store
	puts int
}

type apiError struct{}

func (apiError) Error() string     { return "AccessDenied: user leak@example.com may not write" }
func (apiError) ErrorCode() string { return "AccessDenied" }

func (f *failingStore) Put(ctx context.Context, key string, body []byte) error {
	f.puts++
	return fmt.Errorf("while writing: %w", apiError{})
}

// A put that fails advances no watermark and writes no ledger entry: the state
// records the error's class, not its text, and the next cycle sends it all.
func TestTheWatermarkDoesNotAdvanceWhenAPutFails(t *testing.T) {
	pool := newDB(t, "hub_publish_fail")
	seed(t, pool)
	p, store, _ := newPublisher(t, pool)
	failing := &failingStore{Store: store}
	p.Store = failing
	if _, err := p.Cycle(context.Background()); err == nil || ErrorClass(err) != "aws:AccessDenied" {
		t.Fatalf("the cycle returned %v (%s), want the put's error", err, ErrorClass(err))
	}
	if failing.puts != 1 {
		t.Errorf("%d puts, want 1", failing.puts)
	}
	ctx := context.Background()
	var watermarks, ledger, withClass, texts int
	if err := pool.QueryRow(ctx, `SELECT count(watermark), count(*) FILTER (WHERE last_error_class = 'aws:AccessDenied'),
		count(*) FILTER (WHERE row_to_json(s)::text LIKE '%leak@%') FROM jetsapi.spoke_publish_state s`).Scan(&watermarks, &withClass, &texts); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.spoke_publish_ledger`).Scan(&ledger); err != nil {
		t.Fatal(err)
	}
	if watermarks != 0 || ledger != 0 || withClass == 0 || texts != 0 {
		t.Errorf("after a failed put: %d watermarks, %d ledger rows, %d streams with the class, %d with the text; want 0, 0, >0, 0",
			watermarks, ledger, withClass, texts)
	}

	p.Store = store
	if _, err := p.Cycle(ctx); err != nil {
		t.Fatal(err)
	}
	_, envs := written(t, store)
	kinds := byKind(envs)
	if len(kinds[contract.KindPipelineRun]) != 2 || len(kinds[contract.KindDetection]) != 3 || len(kinds[contract.KindAlarmState]) != 1 {
		t.Errorf("the cycle after the failure sent %d runs, %d detections, %d alarms; want 2, 3, 1",
			len(kinds[contract.KindPipelineRun]), len(kinds[contract.KindDetection]), len(kinds[contract.KindAlarmState]))
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.spoke_publish_state WHERE last_error_class = 'aws:AccessDenied'`).Scan(&withClass); err != nil || withClass != 0 {
		t.Errorf("%d streams still carry the error after a cycle that sent (%v)", withClass, err)
	}
}

// On a hub that is also a spoke, the records its spokes sent are forwarded with
// their origin, this stack appended to their path, as sender, narrowed to the
// kinds the hop forwards; a suppressed count stays suppressed; a control kind is
// never forwarded.
func TestForwardingKeepsTheOriginAppendsThePathAndNarrows(t *testing.T) {
	pool := newDB(t, "hub_publish_forward")
	p, store, _ := newPublisher(t, pool)
	p.Alarms = nil
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.hub_pipeline_run (origin, path, sender, batch, received_at, run_key, client, org,
		  process_name, main_object_type, status, start_time, last_update, main_input_records_count, dropped_records_count)
		VALUES ('leaf-1', '{mid-1}', 'mid-1', 'spokes/mid-1/telemetry/x.json', now() - interval '10 minutes', 7, 'clientA', NULL,
		  'ProcA', 'Claims', 'failed', now() - interval '1 hour', now() - interval '20 minutes', '1-10', '77'),
		  ('spoke-b', '{}', 'spoke-b', 'spokes/spoke-b/telemetry/y.json', now() - interval '10 minutes', 8, 'clientB', 'orgC',
		  'ProcB', 'Claims', 'completed', now() - interval '1 hour', now() - interval '20 minutes', '1234', NULL),
		  ('spoke-c', '{spoke-one}', 'spoke-one', 'spokes/spoke-one/telemetry/z.json', now() - interval '10 minutes', 9, 'clientB', NULL,
		  'ProcB', 'Claims', 'completed', now() - interval '1 hour', now() - interval '20 minutes', NULL, NULL)`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.hub_alarm_state (origin, path, sender, batch, received_at, alarm_name, state, changed_at)
		VALUES ('spoke-b', '{}', 'spoke-b', 'spokes/spoke-b/telemetry/y.json', now() - interval '10 minutes', 'cpuB', 'ALARM', now())`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.hub_ack (origin, path, sender, batch, received_at, request_id, outcome, acked_at)
		VALUES ('spoke-b', '{}', 'spoke-b', 'spokes/spoke-b/acks/a.json', now() - interval '10 minutes',
		  '20261220T100000.000Z-0123456789ab', 'accepted', now())`)

	kinds, err := contract.ParseForwardKinds("pipeline_run")
	if err != nil {
		t.Fatal(err)
	}
	p.Forward = &kinds
	res, err := p.Cycle(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Dropped[forwardPrefix+"pipeline_run"] != 1 {
		t.Errorf("dropped %v, want the row already through this stack refused", res.Dropped)
	}
	_, envs := written(t, store)
	byOrigin := map[string]contract.Envelope{}
	for _, e := range envs {
		switch e.Kind {
		case contract.KindPipelineRun:
			byOrigin[e.Origin] = e
		case contract.KindFleetState:
		default:
			t.Errorf("a %s was forwarded, which the hop does not forward", e.Kind)
		}
	}
	leaf, b := byOrigin["leaf-1"], byOrigin["spoke-b"]
	if leaf.Record == nil || b.Record == nil || len(byOrigin) != 2 {
		t.Fatalf("forwarded %v", byOrigin)
	}
	if !slices.Equal(leaf.Path, []string{"mid-1", self}) || leaf.Sender != self || !slices.Equal(b.Path, []string{self}) || b.Sender != self {
		t.Errorf("paths %v %v, senders %s %s", leaf.Path, b.Path, leaf.Sender, b.Sender)
	}
	lr := leaf.Record.(*contract.PipelineRun)
	if lr.RunKey != 7 || !lr.MainInputRecordsCount.Suppressed() {
		t.Errorf("leaf's run %+v", lr)
	}
	if n, ok := lr.DroppedRecordsCount.Value(); !ok || n != 77 {
		t.Errorf("leaf's dropped count %v", lr.DroppedRecordsCount)
	}
	if n, ok := b.Record.(*contract.PipelineRun).MainInputRecordsCount.Value(); !ok || n != 1234 || *b.Record.(*contract.PipelineRun).Org != "orgC" {
		t.Errorf("spoke-b's run %+v", b.Record)
	}

	// Every telemetry kind forwarded: the alarm goes too, and the ack never.
	all, _ := contract.ParseForwardKinds("")
	p.Forward = &all
	purgetest.Exec(t, pool, `UPDATE jetsapi.spoke_publish_state SET watermark = NULL WHERE stream LIKE 'forward.%'`)
	if _, err := p.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, envs = written(t, store)
	got := byKind(envs)
	if len(got[contract.KindAlarmState]) != 1 || len(got[contract.KindAck]) != 0 {
		t.Errorf("forwarding every kind sent %d alarm_state and %d ack, want 1 and 0", len(got[contract.KindAlarmState]), len(got[contract.KindAck]))
	}
	if st := p.forwardStream(context.Background(), time.Now(), contract.KindAck, time.Now().Add(-time.Hour), time.Now(), time.Now()); len(st.envelopes) != 0 {
		t.Error("a control kind's stream carries envelopes")
	}
}

// A spoke's fleet state is one row of hub_fleet_state, which every ingestion
// rewrites. On a hub whose ingestion ran within windowLag before its publisher,
// a read up to the window's end never found the row: each ingestion moved it
// past the window being read, and the next window started after it, so the
// spoke's heartbeat never reached the parent. The row is forwarded by the first
// cycle that reads it, not again while it is unchanged, again each time it is
// stored again, and a row stored late, behind the last read but after the
// watermark, is forwarded by the next cycle.
func TestARowStoredAgainWithinTheLagIsForwardedEachTime(t *testing.T) {
	pool := newDB(t, "hub_publish_forward_rewritten")
	p, _, _ := newPublisher(t, pool)
	p.Alarms = nil
	all, _ := contract.ParseForwardKinds("")
	p.Forward = &all
	ctx := context.Background()
	store := func(origin, ago string) {
		purgetest.Exec(t, pool, `INSERT INTO jetsapi.hub_fleet_state (origin, path, sender, batch, received_at, jetstore_version,
			  workspace_name, workspace_version, workspace_commit, publisher_contract_version, observed_at)
			VALUES ($1, '{}', $1, 'spokes/leaf/telemetry/x.json', now() - $2::interval, '2026.12.20', 'ws', 'v42',
			  'abcdef1234567', 1, now() - $2::interval)
			ON CONFLICT ON CONSTRAINT hub_fleet_state_identity_unique DO UPDATE SET
			  received_at = EXCLUDED.received_at, observed_at = EXCLUDED.observed_at`, origin, ago)
	}
	forwarded := func(want int, when string) {
		t.Helper()
		res, err := p.Cycle(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Sent[forwardPrefix+"fleet_state"]; got != want {
			t.Errorf("%s: forwarded %d fleet states, want %d (sent %v)", when, got, want, res.Sent)
		}
	}

	// Stored 30 seconds before the cycle, inside windowLag.
	store("leaf-1", "30 seconds")
	forwarded(1, "stored inside the lag")
	forwarded(0, "unchanged, read again inside the lag")
	// Stored again, as the next ingestion does, still inside the lag.
	store("leaf-1", "20 seconds")
	forwarded(1, "stored again inside the lag")
	store("leaf-1", "10 seconds")
	forwarded(1, "stored a third time")
	// A store whose transaction began before the last read and committed after
	// it: behind the read, after the watermark.
	store("leaf-2", "90 seconds")
	forwarded(1, "a store that committed after the read it began before")

	// The ledger keeps only what the next read can reach.
	var stale int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.spoke_publish_ledger l
		JOIN jetsapi.spoke_publish_state s ON s.stream = l.stream
		WHERE l.stream = 'forward.fleet_state' AND l.item_at < s.watermark`).Scan(&stale); err != nil || stale != 0 {
		t.Errorf("%d ledger entries behind the watermark (%v)", stale, err)
	}
}

// A cycle another apiserver task is running is skipped.
func TestACycleIsSkippedWhileAnotherHoldsTheLock(t *testing.T) {
	pool := newDB(t, "hub_publish_lock")
	p, store, _ := newPublisher(t, pool)
	ctx := context.Background()
	other, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	if _, err := other.Exec(ctx, `SELECT pg_advisory_lock($1::int, $2::int)`, transport.LockClass, transport.LockPublish); err != nil {
		t.Fatal(err)
	}
	res, err := p.Cycle(ctx)
	if err != nil || !res.Skipped {
		t.Fatalf("the cycle returned %+v, %v; want skipped", res, err)
	}
	if raws, _ := written(t, store); len(raws) != 0 {
		t.Errorf("a skipped cycle wrote %d batches", len(raws))
	}
	if _, err := other.Exec(ctx, `SELECT pg_advisory_unlock($1::int, $2::int)`, transport.LockClass, transport.LockPublish); err != nil {
		t.Fatal(err)
	}
	if res, err := p.Cycle(ctx); err != nil || res.Skipped || len(res.Batches) != 1 {
		t.Errorf("after the lock was released: %+v, %v", res, err)
	}
}

// The agentic tables absent, alarms not configured: the cycle still sends the
// heartbeat, and records why the two streams sent nothing.
func TestMissingSourcesDoNotStopTheCycle(t *testing.T) {
	pool := purgetest.DB(t, "hub_publish_absent")
	p, store, _ := newPublisher(t, pool)
	p.Alarms = nil
	res, err := p.Cycle(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.StreamErrors[streamDetection] != ClassSourceAbsent || res.StreamErrors[streamAlarms] != ClassNotConfigured {
		t.Errorf("stream errors %v", res.StreamErrors)
	}
	if _, envs := written(t, store); len(envs) != 1 || envs[0].Kind != contract.KindFleetState {
		t.Errorf("sent %v, want the heartbeat alone", envs)
	}
}

// Many records are split into batches, each under transport.MaxObjectBytes,
// none lost.
func TestBatchesStayUnderTheObjectBound(t *testing.T) {
	p := &Publisher{StackID: self}
	now := time.Now().UTC()
	st := &stream{name: streamRuns}
	long := strings.Repeat("p", 120)
	for i := range 30000 {
		p.envelope(st, &contract.PipelineRun{RunKey: int64(i), Client: long, ProcessName: long, MainObjectType: long,
			Status: "completed", StartTime: now, LastUpdate: now, MainInputRecordsCount: contract.CountOf(5000)}, now)
	}
	batches, err := p.pack([]*stream{st}, contract.SuppressSmallCounts, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(batches) < 2 {
		t.Fatalf("%d batches, want several", len(batches))
	}
	n := 0
	for _, b := range batches {
		if len(b.data) > transport.MaxObjectBytes {
			t.Errorf("a batch of %d bytes", len(b.data))
		}
		n += b.counts[streamRuns]
	}
	if n != 30000 {
		t.Errorf("%d records in the batches, want 30000", n)
	}
}

// A run whose failure source this release does not know is not sent, and
// the stream's other runs and the heartbeat are: the contract refuses that
// envelope alone (pipeline_run.failure_source is an open enum, closed at its
// origin).
func TestAnUnknownFailureSourceDropsThatRunAlone(t *testing.T) {
	p := &Publisher{StackID: self}
	now := time.Now().UTC()
	fleet := &stream{name: streamFleet}
	p.envelope(fleet, &contract.FleetState{JetstoreVersion: "1", WorkspaceName: "ws", PublisherContractVersion: contract.ContractVersion,
		ObservedAt: now}, now)
	runs := &stream{name: streamRuns}
	for i, source := range []string{"job", "a_value_added_later", "none"} {
		p.envelope(runs, &contract.PipelineRun{RunKey: int64(i), Client: "c", ProcessName: "p", MainObjectType: "o",
			Status: "failed", FailureSource: &source, StartTime: now, LastUpdate: now}, now)
	}
	batches, err := p.pack([]*stream{fleet, runs}, contract.SuppressSmallCounts, now)
	if err != nil {
		t.Fatal(err)
	}
	if fleet.dropped != 0 || runs.dropped != 1 {
		t.Errorf("dropped %d heartbeat and %d runs, want 0 and 1", fleet.dropped, runs.dropped)
	}
	n := map[string]int{}
	for _, b := range batches {
		for k, c := range b.counts {
			n[k] += c
		}
	}
	if n[streamFleet] != 1 || n[streamRuns] != 2 {
		t.Errorf("sent %v, want the heartbeat and two runs", n)
	}
}

// With the settings unset, nothing starts; a spoke with no publish interval
// starts nothing either.
func TestNothingStartsWithTheSettingsUnset(t *testing.T) {
	for _, name := range append(transport.HubSettingNames(), transport.SpokeSettingNames()...) {
		t.Setenv(name, "")
	}
	if Start(context.Background(), nil) {
		t.Error("the publisher started with no setting")
	}
	t.Setenv(transport.EnvHubStackID, self)
	t.Setenv(transport.EnvHubBucket, "parent-hub-bucket")
	t.Setenv(transport.EnvHubPollIntervalMin, "5")
	if p, _, err := FromEnv(context.Background(), nil); p != nil || err != nil {
		t.Errorf("a spoke with no publish interval made %v, %v", p, err)
	}
	t.Setenv(transport.EnvHubPublishIntervalMin, "15")
	t.Setenv("AWS_REGION", "us-east-2")
	t.Setenv(transport.EnvHubAlarmNames, "a,b,,a")
	t.Setenv(transport.EnvHubSelfAccount, "")
	if p, _, err := FromEnv(context.Background(), nil); p != nil || err == nil {
		t.Errorf("a spoke with no %s made %v, %v; want an error", transport.EnvHubSelfAccount, p, err)
	}
	t.Setenv(transport.EnvHubSelfAccount, selfAccount)
	p, interval, err := FromEnv(context.Background(), nil)
	if err != nil || p == nil || interval != 15*time.Minute || p.Forward != nil || p.Account != selfAccount || p.StackID != self {
		t.Fatalf("FromEnv: %v, %v, %v", p, interval, err)
	}
	if cw, ok := p.Alarms.(*CloudWatchAlarms); !ok || !slices.Equal(cw.Names, []string{"a", "b"}) {
		t.Errorf("alarms %v", p.Alarms)
	}
}

// The server starts the publisher with one call, after the runbook executor.
// Source-level: what the apiserver does at start-up is decided by a run this
// test cannot make.
func TestTheServerStartsThePublisherAfterTheRunbookExecutor(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(purgetest.JetsDir(), "apiserver", "server.go"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	runbook := strings.Index(s, "runbookExec.Start(context.Background())")
	call := strings.Index(s, "publish.Start(context.Background(), runbookExec.Pool)")
	if runbook < 0 || call < runbook || strings.Count(s, "publish.Start(") != 1 {
		t.Errorf("server.go starts the runbook executor at %d and the publisher at %d", runbook, call)
	}
}

// A secret rotation replaces the apiserver's pool and closes the one it
// started with: the next cycle uses the new one.
func TestTheNextCycleUsesAReplacedPool(t *testing.T) {
	first := purgetest.DB(t, "hub_publish_replaced_pool")
	p, _, _ := newPublisher(t, first)
	current := first
	p.DB = func() *pgxpool.Pool { return current }
	if _, err := p.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	second, err := pgxpool.New(context.Background(), first.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	current = second
	first.Close()
	if _, err := p.Cycle(context.Background()); err != nil {
		t.Fatalf("the cycle after the pool was replaced: %v", err)
	}
}
