package ingest

// The ingestion against a real database and a directory store. The database
// tests need JETS_TEST_DSN and are skipped otherwise
// (jets/sessionpurge/purgetest); run them with -count=1.

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/dbtest"
	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

var t0 = time.Date(2026, 12, 20, 15, 30, 12, 123000000, time.UTC)

func ptr[T any](v T) *T { return &v }

// marker is a name put in the content of every refused batch: it must not
// reach jetsapi.hub_ingest_refusal, nor any other hub table.
const marker = "marker_content_7f3a"

type fixture struct {
	t       *testing.T
	pool    *pgxpool.Pool
	store   *transport.DirStore
	in      *Ingestor
	metrics map[string][]int
	now     time.Time
}

var spokeA = transport.Spoke{StackID: "spoke-a", Account: "111111111111", Group: "Line of business A"}
var spokeB = transport.Spoke{StackID: "spoke-b", Account: "222222222222"}
var spokeC = transport.Spoke{StackID: "spoke-c", Account: "333333333333"}

func newFixture(t *testing.T, name string, spokes ...transport.Spoke) *fixture {
	t.Helper()
	pool := purgetest.DB(t, name)
	store, err := transport.NewDirStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, pool: pool, store: store, metrics: map[string][]int{}, now: t0}
	f.configure(spokes...)
	return f
}

// configure makes the ingestor for these spokes, as a redeployment with a new
// JETS_HUB_SPOKES_JSON does.
func (f *fixture) configure(spokes ...transport.Spoke) {
	f.in = New(func() *pgxpool.Pool { return f.pool }, Config{Store: f.store, Spokes: spokes, SilentAfter: time.Hour, Self: "this-hub",
		PutMetric: func(name string, count int) error {
			f.metrics[name] = append(f.metrics[name], count)
			return nil
		}})
}

func (f *fixture) cycle() Report {
	f.t.Helper()
	rep, err := f.in.Cycle(context.Background())
	if err != nil {
		f.t.Fatalf("cycle: %v", err)
	}
	if !rep.Ran {
		f.t.Fatal("the cycle did not take its lock")
	}
	return rep
}

func (f *fixture) env(origin string, rec contract.Record) contract.Envelope {
	f.t.Helper()
	e, err := contract.NewEnvelope(origin, rec, f.now)
	if err != nil {
		f.t.Fatal(err)
	}
	return e
}

// through forwards e through each hub in turn, as a tree of hubs does.
func (f *fixture) through(e contract.Envelope, hubs ...string) contract.Envelope {
	f.t.Helper()
	for _, h := range hubs {
		var err error
		if e, err = contract.Forward(e, h, f.now); err != nil {
			f.t.Fatal(err)
		}
	}
	return e
}

// nextName is a batch name a second after the last.
func (f *fixture) nextName() string {
	f.now = f.now.Add(time.Second)
	return transport.NewBatchName(f.now)
}

// put writes a batch of envs under spoke's prefix, and returns its key.
func (f *fixture) put(spoke string, envs ...contract.Envelope) string {
	f.t.Helper()
	name := f.nextName()
	data, err := contract.EncodeBatch(contract.Batch{BatchID: name, Envelopes: envs}, contract.SuppressSmallCounts)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.putData(spoke, name, data)
}

// accounts are the test spokes' accounts, by stack_id.
var accounts = map[string]string{spokeA.StackID: spokeA.Account, spokeB.StackID: spokeB.Account, spokeC.StackID: spokeC.Account}

func (f *fixture) putData(spoke, name string, data []byte) string {
	f.t.Helper()
	key, err := transport.TelemetryKey(transport.Address{Account: accounts[spoke], StackID: spoke}, name)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.Put(context.Background(), key, data); err != nil {
		f.t.Fatal(err)
	}
	return key
}

// putAt writes a batch of envs at an address of the layout, the spoke's or
// not, and returns its key.
func (f *fixture) putAt(a transport.Address, envs ...contract.Envelope) string {
	f.t.Helper()
	name := f.nextName()
	data, err := contract.EncodeBatch(contract.Batch{BatchID: name, Envelopes: envs}, contract.SuppressSmallCounts)
	if err != nil {
		f.t.Fatal(err)
	}
	key, err := transport.TelemetryKey(a, name)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.Put(context.Background(), key, data); err != nil {
		f.t.Fatal(err)
	}
	return key
}

// putFile writes a file at a key the store's Put would refuse, as a writer
// granted the prefix could.
func (f *fixture) putFile(key string, data []byte) {
	f.t.Helper()
	p := filepath.Join(f.store.Root, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) count(table, where string, args ...any) int {
	f.t.Helper()
	var n int
	q := "SELECT count(*) FROM jetsapi." + table
	if where != "" {
		q += " WHERE " + where
	}
	if err := f.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (f *fixture) exec(stmt string, args ...any) {
	f.t.Helper()
	purgetest.Exec(f.t, f.pool, stmt, args...)
}

func run(key int64, status string) *contract.PipelineRun {
	return &contract.PipelineRun{RunKey: key, Client: "client_a", Org: ptr("org_b"), ProcessName: "Sample Process",
		MainObjectType: "SampleObject", Status: status, StartTime: t0, LastUpdate: t0.Add(time.Minute),
		MainInputRecordsCount: contract.CountOf(1200), DroppedRecordsCount: contract.CountOf(3)}
}

func alarm(name, state string) *contract.AlarmState {
	return &contract.AlarmState{AlarmName: name, State: state, ChangedAt: t0}
}

func fleetState() *contract.FleetState {
	return &contract.FleetState{JetstoreVersion: "1767225600", WorkspaceName: "jets_ws",
		PublisherContractVersion: contract.ContractVersion, ObservedAt: t0}
}

func detection(id string) *contract.Detection {
	v, _ := contract.ValueOf("1200")
	return &contract.Detection{DetectionKind: contract.DetectionAnomaly, DetectionRef: contract.RefOf(id),
		RunKey: ptr(int64(42)), SignalType: ptr("volume"), SubjectType: ptr("run"), ObservedValue: v, DetectedAt: t0}
}

// A valid batch lands in each kind's table with its bookkeeping, and a later
// batch about the same subjects updates their rows in place.
func TestValidBatchLandsInEachTable(t *testing.T) {
	f := newFixture(t, "hub_ingest_valid", spokeA)
	key1 := f.put("spoke-a", f.env("spoke-a", fleetState()), f.env("spoke-a", run(42, "running")),
		f.env("spoke-a", alarm("jetstore-errors", "OK")), f.env("spoke-a", detection("detect.volume/42")))
	rep := f.cycle()
	if rep.Stored != 1 || rep.Envelopes != 4 || rep.Refused != 0 {
		t.Fatalf("first cycle %+v, want 1 batch of 4 stored", rep)
	}
	for _, k := range contract.TelemetryKinds() {
		if n := f.count(contract.TableName(k), "origin = 'spoke-a' AND sender = 'spoke-a' AND path = '{}' AND batch = $1", key1); n != 1 {
			t.Errorf("%s holds %d rows of the batch, want 1", contract.TableName(k), n)
		}
	}
	if n := f.count("hub_pipeline_run", "run_key = 42 AND status = 'running' AND main_input_records_count = '1200' AND dropped_records_count = '1-10'"); n != 1 {
		t.Errorf("hub_pipeline_run does not hold the run as sent, suppressed count included (%d rows)", n)
	}
	var runRowKey int64
	if err := f.pool.QueryRow(context.Background(), `SELECT key FROM jetsapi.hub_pipeline_run`).Scan(&runRowKey); err != nil {
		t.Fatal(err)
	}

	key2 := f.put("spoke-a", f.env("spoke-a", run(42, "completed")), f.env("spoke-a", alarm("jetstore-errors", "ALARM")))
	f.cycle()
	if n := f.count("hub_pipeline_run", ""); n != 1 {
		t.Errorf("hub_pipeline_run holds %d rows after an update of its one run, want 1", n)
	}
	if n := f.count("hub_pipeline_run", "key = $1 AND status = 'completed' AND batch = $2", runRowKey, key2); n != 1 {
		t.Error("the run was not updated in place")
	}
	if n := f.count("hub_alarm_state", "state = 'ALARM' AND batch = $1", key2); n != 1 || f.count("hub_alarm_state", "") != 1 {
		t.Error("the alarm was not updated in place")
	}
	if n := f.count("hub_fleet_state", "batch = $1", key1); n != 1 {
		t.Error("a kind the second batch did not carry changed")
	}
	if n := f.count("hub_spoke", "stack_id = 'spoke-a' AND last_batch = $1 AND last_seen_at IS NOT NULL AND first_seen_at IS NOT NULL AND parent IS NULL AND account = '111111111111' AND group_name = 'Line of business A'", key2); n != 1 {
		t.Error("the spoke's registry row is not up to date")
	}
	if n := f.count("hub_ingest_refusal", ""); n != 0 {
		t.Errorf("%d refusals of valid batches", n)
	}
}

// A batch from a spoke on a newer release, carrying a failure source this
// release does not know, is stored whole: pipeline_run.failure_source is an
// open enum, which a hub reads as any token, so the batch, its heartbeat
// included, is not refused for it.
func TestANewFailureSourceFromANewerSpokeIsStored(t *testing.T) {
	f := newFixture(t, "hub_ingest_new_source", spokeA)
	r := run(42, "failed")
	r.FailureSource = ptr("job")
	name := f.nextName()
	data, err := contract.EncodeBatch(contract.Batch{BatchID: name, Envelopes: []contract.Envelope{
		f.env("spoke-a", fleetState()), f.env("spoke-a", r), f.env("spoke-a", alarm("jetstore-errors", "OK"))}},
		contract.SuppressSmallCounts)
	if err != nil {
		t.Fatal(err)
	}
	// What a newer release's encoder writes: the same batch, with a value its
	// vocabulary has and this one's does not.
	newer := bytes.Replace(data, []byte(`"failure_source":"job"`), []byte(`"failure_source":"a_value_added_later"`), 1)
	if bytes.Equal(newer, data) {
		t.Fatal("the batch carries no failure_source to replace")
	}
	key := f.putData("spoke-a", name, newer)
	rep := f.cycle()
	if rep.Stored != 1 || rep.Envelopes != 3 || rep.Refused != 0 {
		t.Fatalf("cycle %+v, want 1 batch of 3 stored", rep)
	}
	if n := f.count("hub_pipeline_run", "run_key = 42 AND failure_source = 'a_value_added_later' AND batch = $1", key); n != 1 {
		t.Errorf("hub_pipeline_run holds %d rows of the run with its new failure source, want 1", n)
	}
	if n := f.count("hub_ingest_refusal", ""); n != 0 {
		t.Errorf("%d refusals", n)
	}
}

// A batch from a spoke on a newer release, carrying detection values this
// release does not know, is stored whole: a detection's signal, subject,
// cause and locus are open enums.
func TestNewDetectionValuesFromANewerSpokeAreStored(t *testing.T) {
	f := newFixture(t, "hub_ingest_new_detection_values", spokeA)
	hyp := &contract.Detection{DetectionKind: contract.DetectionHypothesis, DetectionRef: contract.RefOf("rca/42"),
		RunKey: ptr(int64(42)), CauseCategory: ptr("parse_failure"), Locus: ptr("worker_failed"), Confidence: ptr(0.8),
		DetectedAt: t0}
	name := f.nextName()
	data, err := contract.EncodeBatch(contract.Batch{BatchID: name, Envelopes: []contract.Envelope{
		f.env("spoke-a", fleetState()), f.env("spoke-a", detection("detect.volume/42")), f.env("spoke-a", hyp)}},
		contract.SuppressSmallCounts)
	if err != nil {
		t.Fatal(err)
	}
	for field, value := range map[string]string{"signal_type": "volume", "subject_type": "run",
		"cause_category": "parse_failure", "locus": "worker_failed"} {
		old := `"` + field + `":"` + value + `"`
		newer := bytes.Replace(data, []byte(old), []byte(`"`+field+`":"a_value_added_later"`), 1)
		if bytes.Equal(newer, data) {
			t.Fatalf("the batch carries no %s", old)
		}
		data = newer
	}
	key := f.putData("spoke-a", name, data)
	rep := f.cycle()
	if rep.Stored != 1 || rep.Envelopes != 3 || rep.Refused != 0 {
		t.Fatalf("cycle %+v, want 1 batch of 3 stored", rep)
	}
	if n := f.count("hub_detection", "batch = $1 AND (signal_type = 'a_value_added_later' AND subject_type = 'a_value_added_later' OR cause_category = 'a_value_added_later' AND locus = 'a_value_added_later')", key); n != 2 {
		t.Errorf("hub_detection holds %d detections with their new values, want 2", n)
	}
}

// Each refused object lands in hub_ingest_refusal by its key, the spoke and a
// class, and nothing of its content reaches the hub's tables.
// A secret rotation replaces the apiserver's pool and closes the one it
// started with: the next cycle uses the new one.
func TestTheNextCycleUsesAReplacedPool(t *testing.T) {
	f := newFixture(t, "hub_ingest_replaced_pool", spokeA)
	f.cycle()
	old := f.pool
	pool, err := pgxpool.New(context.Background(), old.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f.pool = pool
	old.Close()
	f.cycle()
}

func TestRefusals(t *testing.T) {
	for _, c := range []struct {
		what  string
		class string
		// put writes the object and returns its key.
		put func(f *fixture) string
	}{
		{"a batch whose sender is not the spoke", ClassWrongSender, func(f *fixture) string {
			return f.put("spoke-a", f.env("spoke-b", runOf(marker)))
		}},
		{"an envelope whose origin is another direct spoke", ClassOriginNotDescendant, func(f *fixture) string {
			return f.put("spoke-a", f.through(f.env("spoke-b", runOf(marker)), "spoke-a"))
		}},
		{"an envelope whose origin is this hub", ClassOriginNotDescendant, func(f *fixture) string {
			return f.put("spoke-a", f.through(f.env("this-hub", runOf(marker)), "spoke-a"))
		}},
		{"an envelope through another direct spoke", ClassOriginNotDescendant, func(f *fixture) string {
			return f.put("spoke-a", f.through(f.env("leaf", runOf(marker)), "spoke-b", "spoke-a"))
		}},
		{"a malformed key", ClassMalformedKey, func(f *fixture) string {
			key := "spokes/111111111111/spoke-a/telemetry/" + marker + ".json"
			f.putFile(key, []byte(`{"batch_id": "`+marker+`"}`))
			return key
		}},
		{"a key below the folder", ClassMalformedKey, func(f *fixture) string {
			key := "spokes/111111111111/spoke-a/telemetry/x/" + transport.NewBatchName(t0) + ".json"
			f.putFile(key, []byte(`{}`))
			return key
		}},
		{"an undecodable batch", string(contract.RefusedMalformed), func(f *fixture) string {
			return f.putData("spoke-a", f.nextName(), []byte(`{"batch_id": "`+marker+`", "envelopes": [`))
		}},
		{"an unknown field", string(contract.RefusedUnknownField), func(f *fixture) string {
			name := f.nextName()
			data := withField(f, name, `"note": "`+marker+`"`)
			return f.putData("spoke-a", name, data)
		}},
		// The bucket policy lets spoke-a's account write anywhere under
		// spokes/<its account>/: what it writes beside its own prefix is refused
		// and not read, whether it names another spoke, a stack the hub does not
		// list, or no stack, and whether it sorts before or after its prefix.
		{"a batch under the spoke's account naming another spoke", ClassAccountMismatch, func(f *fixture) string {
			return f.putAt(transport.Address{Account: spokeA.Account, StackID: "spoke-b"}, f.env("spoke-b", runOf(marker)))
		}},
		{"a batch under the spoke's account naming a stack before it", ClassAccountMismatch, func(f *fixture) string {
			return f.putAt(transport.Address{Account: spokeA.Account, StackID: "aaa"}, f.env("aaa", runOf(marker)))
		}},
		{"a batch under the spoke's account naming its stack with a suffix", ClassAccountMismatch, func(f *fixture) string {
			return f.putAt(transport.Address{Account: spokeA.Account, StackID: "spoke-a-2"}, f.env("spoke-a-2", runOf(marker)))
		}},
		{"an object under the spoke's account naming no stack", ClassAccountMismatch, func(f *fixture) string {
			key := "spokes/111111111111/" + transport.NewBatchName(t0) + ".json"
			f.putFile(key, []byte(`{"batch_id": "`+marker+`"}`))
			return key
		}},
		{"a batch whose id is not its name", ClassBatchIDMismatch, func(f *fixture) string {
			data, err := contract.EncodeBatch(contract.NewBatch(t0, []contract.Envelope{f.env("spoke-a", runOf(marker))}),
				contract.SuppressSmallCounts)
			if err != nil {
				f.t.Fatal(err)
			}
			return f.putData("spoke-a", f.nextName(), data)
		}},
	} {
		t.Run(c.what, func(t *testing.T) {
			f := newFixture(t, "hub_ingest_refusal", spokeA, spokeB)
			key := c.put(f)
			rep := f.cycle()
			if rep.Refused != 1 || rep.Stored != 0 {
				t.Fatalf("cycle %+v, want one refusal and nothing stored", rep)
			}
			if n := f.count("hub_ingest_refusal", "batch = $1 AND sender = 'spoke-a' AND refusal_class = $2 AND refused_at IS NOT NULL", key, c.class); n != 1 {
				var got []string
				rows, _ := f.pool.Query(context.Background(), `SELECT refusal_class FROM jetsapi.hub_ingest_refusal`)
				for rows.Next() {
					var s string
					_ = rows.Scan(&s)
					got = append(got, s)
				}
				t.Fatalf("no refusal of %s with class %s; refusals: %v", key, c.class, got)
			}
			// Nothing of the content: the refusal's columns are the key, the
			// spoke, the time and the class, and only a malformed key carries the
			// marker, because it is the key.
			var row string
			if err := f.pool.QueryRow(context.Background(),
				`SELECT row_to_json(r)::text FROM jetsapi.hub_ingest_refusal r`).Scan(&row); err != nil {
				t.Fatal(err)
			}
			if strings.Count(row, marker) != strings.Count(key, marker) {
				t.Errorf("the refusal %s holds the batch's content", row)
			}
			for _, k := range contract.TelemetryKinds() {
				if n := f.count(contract.TableName(k), ""); n != 0 {
					t.Errorf("%s holds %d rows from a refused batch", contract.TableName(k), n)
				}
			}
			if n := f.count("hub_spoke", "parent IS NOT NULL"); n != 0 {
				t.Errorf("a refused batch registered %d stacks", n)
			}

			// A second cycle refuses nothing again, and a valid batch after it
			// is stored.
			if rep := f.cycle(); rep.Refused != 0 {
				t.Errorf("the second cycle refused %d objects again", rep.Refused)
			}
			if n := f.count("hub_ingest_refusal", ""); n != 1 {
				t.Errorf("%d refusals after two cycles, want 1", n)
			}
			f.put("spoke-a", f.env("spoke-a", run(1, "completed")))
			if rep := f.cycle(); rep.Stored != 1 {
				t.Errorf("a valid batch after the refused object: %+v", rep)
			}
		})
	}
}

func runOf(client string) *contract.PipelineRun {
	r := run(7, "failed")
	r.Client = client
	return r
}

// withField is a valid batch named name with one more member in its first
// envelope's record.
func withField(f *fixture, name, member string) []byte {
	f.t.Helper()
	data, err := contract.EncodeBatch(contract.Batch{BatchID: name,
		Envelopes: []contract.Envelope{f.env("spoke-a", run(7, "failed"))}}, contract.SuppressSmallCounts)
	if err != nil {
		f.t.Fatal(err)
	}
	s := strings.Replace(string(data), `"record":{`, `"record":{`+member+`,`, 1)
	if s == string(data) {
		f.t.Fatal("no record to add a field to")
	}
	return []byte(s)
}

// A stack below a spoke is registered with its parent the first time it is
// seen, each hub on its path too; another spoke cannot then claim it.
func TestDescendantGetsItsParent(t *testing.T) {
	f := newFixture(t, "hub_ingest_descendant", spokeA, spokeB)
	f.put("spoke-a", f.env("spoke-a", fleetState()),
		f.through(f.env("leaf", run(5, "completed")), "mid", "spoke-a"),
		f.through(f.env("mid", fleetState()), "spoke-a"))
	if rep := f.cycle(); rep.Stored != 1 || rep.Refused != 0 {
		t.Fatalf("cycle %+v", rep)
	}
	for stack, parent := range map[string]string{"leaf": "mid", "mid": "spoke-a"} {
		if n := f.count("hub_spoke", "stack_id = $1 AND parent = $2 AND account IS NULL AND last_seen_at IS NOT NULL", stack, parent); n != 1 {
			t.Errorf("%s is not registered below %s", stack, parent)
		}
	}
	if n := f.count("hub_pipeline_run", "origin = 'leaf' AND path = '{mid,spoke-a}' AND sender = 'spoke-a'"); n != 1 {
		t.Error("the descendant's run is not stored with its origin and path")
	}

	// spoke-b claiming leaf, or mid, is refused.
	key := f.put("spoke-b", f.through(f.env("leaf", run(6, "completed")), "spoke-b"))
	if rep := f.cycle(); rep.Refused != 1 {
		t.Fatalf("a second parent for leaf: %+v", rep)
	}
	if n := f.count("hub_ingest_refusal", "batch = $1 AND refusal_class = $2", key, ClassOriginNotDescendant); n != 1 {
		t.Error("the claim on another spoke's stack was not refused as origin_not_descendant")
	}
	if n := f.count("hub_spoke", "stack_id = 'leaf' AND parent = 'mid'"); n != 1 {
		t.Error("the refused claim changed leaf's parent")
	}
}

// The three metrics: the silent stacks of the fleet, the runs that failed this
// cycle, and the alarms firing.
func TestMetricCounts(t *testing.T) {
	f := newFixture(t, "hub_ingest_metrics", spokeA, spokeB, spokeC)
	f.put("spoke-a", f.env("spoke-a", run(1, "failed")), f.env("spoke-a", run(2, "completed")),
		f.env("spoke-a", alarm("errors", "ALARM")), f.env("spoke-a", alarm("latency", "OK")),
		f.through(f.env("leaf", run(1, "failed")), "spoke-a"),
		f.through(f.env("leaf", alarm("errors", "ALARM")), "spoke-a"))
	f.put("spoke-b", f.env("spoke-b", run(1, "running")))
	// spoke-c never sends: it is silent once JETS_HUB_SILENT_AFTER_MIN has
	// passed since the seed listed it, and not before.
	want := func(what string, silent, failed, firing int) {
		t.Helper()
		rep := f.cycle()
		got := []int{rep.SilentSpokes, rep.FailedRuns, rep.FiringAlarms}
		if !slices.Equal(got, []int{silent, failed, firing}) {
			t.Errorf("%s: silent, failed, firing = %v, want %v", what, got, []int{silent, failed, firing})
		}
		for i, m := range Metrics() {
			if v := f.metrics[m]; len(v) == 0 || v[len(v)-1] != got[i] {
				t.Errorf("%s: metric %s written as %v, want %d last", what, m, v, got[i])
			}
		}
	}
	want("first cycle", 0, 2, 2)
	if n := f.count("hub_spoke", "stack_id = 'spoke-c' AND last_seen_at IS NULL AND first_seen_at IS NULL AND registered_at > now() - interval '1 minute'"); n != 1 {
		t.Error("the seed did not record when it listed spoke-c")
	}
	f.exec(`UPDATE jetsapi.hub_spoke SET registered_at = now() - interval '2 hours' WHERE stack_id = 'spoke-c'`)
	want("no new batch, spoke-c listed two hours ago", 1, 0, 2)
	f.cycle()
	if n := f.count("hub_spoke", "stack_id = 'spoke-c' AND registered_at < now() - interval '1 hour'"); n != 1 {
		t.Error("a later seed moved spoke-c's registered_at")
	}

	// A run sent again as failed is not a new failure; one that turns failed is.
	f.put("spoke-a", f.env("spoke-a", run(1, "failed")), f.env("spoke-a", run(2, "failed")))
	f.put("spoke-b", f.env("spoke-b", run(1, "failed")), f.env("spoke-b", alarm("errors", "ALARM")))
	want("two runs turn failed", 1, 2, 3)

	// Silence: spoke-b and leaf last seen two hours ago.
	f.exec(`UPDATE jetsapi.hub_spoke SET last_seen_at = now() - interval '2 hours' WHERE stack_id IN ('spoke-b', 'leaf')`)
	want("two more silent", 3, 0, 3)

	// spoke-a removed: it, the stack below it and their alarms leave the fleet,
	// and their rows stay.
	f.configure(spokeB, spokeC)
	want("spoke-a removed", 2, 0, 1)
	if n := f.count("hub_spoke", "stack_id = 'spoke-a' AND removed_at IS NOT NULL AND account = '111111111111'"); n != 1 {
		t.Error("the removed spoke's row is not kept and marked removed")
	}
	if n := f.count("hub_alarm_state", "origin IN ('spoke-a', 'leaf')"); n != 3 {
		t.Errorf("the removed spoke's records were not kept (%d alarms)", n)
	}
	f.configure(spokeA, spokeB, spokeC)
	want("spoke-a listed again", 3, 0, 3)
	if n := f.count("hub_spoke", "removed_at IS NOT NULL"); n != 0 {
		t.Error("a spoke listed again is still marked removed")
	}
}

// A cycle run twice stores a batch once, and a cycle that finds the lock held
// does nothing.
func TestCycleTwiceIngestsOnce(t *testing.T) {
	f := newFixture(t, "hub_ingest_twice", spokeA)
	f.put("spoke-a", f.env("spoke-a", run(1, "failed")))
	if rep := f.cycle(); rep.Stored != 1 || rep.FailedRuns != 1 {
		t.Fatalf("first cycle %+v", rep)
	}
	var received time.Time
	if err := f.pool.QueryRow(context.Background(), `SELECT received_at FROM jetsapi.hub_pipeline_run`).Scan(&received); err != nil {
		t.Fatal(err)
	}
	if rep := f.cycle(); rep.Stored != 0 || rep.FailedRuns != 0 {
		t.Errorf("second cycle %+v, want nothing stored", rep)
	}
	if n := f.count("hub_pipeline_run", "received_at = $1", received); n != 1 {
		t.Error("the second cycle stored the batch again")
	}

	// Another task holds the lock.
	ctx := context.Background()
	conn, err := f.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1::int, $2::int)`, transport.LockClass, transport.LockIngest); err != nil {
		t.Fatal(err)
	}
	f.put("spoke-a", f.env("spoke-a", run(2, "failed")))
	written := len(f.metrics[MetricFailedRuns])
	rep, err := f.in.Cycle(ctx)
	if err != nil || rep.Ran {
		t.Errorf("a cycle with the lock held elsewhere: %+v, %v; want not run", rep, err)
	}
	if len(f.metrics[MetricFailedRuns]) != written || f.count("hub_pipeline_run", "") != 1 {
		t.Error("a cycle without the lock stored or wrote something")
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock($1::int, $2::int)`, transport.LockClass, transport.LockIngest); err != nil {
		t.Fatal(err)
	}
	if rep := f.cycle(); rep.Stored != 1 {
		t.Errorf("after the lock is released: %+v", rep)
	}
}

// A batch the database refuses with a data exception or an integrity
// violation is recorded and passed, rather than retried for ever, and none of
// it is stored. Here a constraint added to a table under the ingestion forces
// the violation.
func TestStoreRefusedIsRecorded(t *testing.T) {
	f := newFixture(t, "hub_ingest_store_refused", spokeA)
	f.exec(`ALTER TABLE jetsapi.hub_alarm_state ADD CONSTRAINT no_alarm CHECK (state <> 'ALARM')`)
	key := f.put("spoke-a", f.env("spoke-a", alarm("errors", "ALARM")), f.env("spoke-a", run(1, "completed")))
	if rep := f.cycle(); rep.Refused != 1 || rep.Stored != 0 {
		t.Fatalf("cycle %+v", rep)
	}
	if n := f.count("hub_ingest_refusal", "batch = $1 AND refusal_class = $2", key, ClassStoreRefused); n != 1 {
		t.Error("the batch the database refused is not recorded")
	}
	if n := f.count("hub_pipeline_run", ""); n != 0 {
		t.Error("half of the refused batch was stored")
	}
}

// With JETS_HUB_ENABLED unset nothing starts: no bucket is opened and no loop
// runs. Set, with its bucket, the ingestion starts once.
func TestStartIsOffByDefault(t *testing.T) {
	opened, started := 0, 0
	savedStore, savedLoop := newStore, startLoop
	t.Cleanup(func() { newStore, startLoop = savedStore, savedLoop })
	newStore = func(ctx context.Context, bucket string) (transport.Store, error) {
		opened++
		return transport.NewDirStore(t.TempDir())
	}
	startLoop = func(ctx context.Context, in *Ingestor, every time.Duration) {
		started++
		if every != transport.DefaultIngestInterval {
			t.Errorf("the loop runs every %v, want %v", every, transport.DefaultIngestInterval)
		}
	}
	for _, name := range append(transport.HubSettingNames(), transport.SpokeSettingNames()...) {
		t.Setenv(name, "")
	}
	t.Setenv(transport.EnvHubSelfBucket, "")
	if Start(context.Background(), nil) || opened != 0 || started != 0 {
		t.Fatalf("with every hub setting unset, Start started (opened %d, started %d)", opened, started)
	}
	t.Setenv(transport.EnvHubEnabled, "false")
	if Start(context.Background(), nil) || opened != 0 || started != 0 {
		t.Fatal("with JETS_HUB_ENABLED=false, Start started")
	}
	t.Setenv(transport.EnvHubEnabled, "true")
	t.Setenv(transport.EnvHubSpokesJSON, `[{"stack_id": "spoke-a", "account": "111111111111"}]`)
	if Start(context.Background(), nil) || opened != 0 || started != 0 {
		t.Fatal("a hub with no JETS_HUB_SELF_BUCKET started")
	}
	t.Setenv(transport.EnvHubSelfBucket, "hub-bucket")
	if !Start(context.Background(), nil) || opened != 1 || started != 1 {
		t.Fatalf("a hub did not start (opened %d, started %d)", opened, started)
	}
}

// The ingestion writes each of the hub's metrics under the name its alarms
// watch: transport's, with the stack's suffix (JETS_HUB_METRIC_SUFFIX), which
// Start reads. The alarms read the same names (TestHubAlarmsWatchTheIngestionsMetrics,
// cdk/jetstore_one/stack/build_hub_test.go).
func TestMetricsAreWrittenUnderTheStacksNames(t *testing.T) {
	if !slices.Equal(Metrics(), transport.HubMetrics()) || MetricNamespace != transport.HubMetricNamespace {
		t.Errorf("the ingestion's metrics are %v in %s, transport's %v in %s", Metrics(), MetricNamespace,
			transport.HubMetrics(), transport.HubMetricNamespace)
	}
	for _, suffix := range []string{"", "Two"} {
		f := newFixture(t, "hub_ingest_metric_names", spokeA)
		f.in.cfg.MetricSuffix = suffix
		f.cycle()
		var got []string
		for name := range f.metrics {
			got = append(got, name)
		}
		slices.Sort(got)
		var want []string
		for _, m := range transport.HubMetrics() {
			want = append(want, m+suffix)
		}
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("suffix %q: the cycle wrote %v, want %v", suffix, got, want)
		}
	}

	// Start gives the ingestor the suffix the CDK sets.
	var started *Ingestor
	restore := startLoop
	startLoop = func(_ context.Context, in *Ingestor, _ time.Duration) { started = in }
	defer func() { startLoop = restore }()
	restoreStore := newStore
	newStore = func(context.Context, string) (transport.Store, error) { return transport.NewDirStore(t.TempDir()) }
	defer func() { newStore = restoreStore }()
	t.Setenv(transport.EnvHubEnabled, "true")
	t.Setenv(transport.EnvHubSpokesJSON, `[{"stack_id": "spoke-a", "account": "111111111111"}]`)
	t.Setenv(transport.EnvHubSelfBucket, "hub-bucket")
	t.Setenv(transport.EnvHubMetricSuffix, "Two")
	if !Start(context.Background(), nil) || started == nil || started.cfg.MetricSuffix != "Two" {
		t.Errorf("Start did not give the ingestor JETS_HUB_METRIC_SUFFIX: %+v", started)
	}
}

// The ingestion's own classes are not the contract's, and none names content.
func TestIngestClassesAreDistinct(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range contract.RefusalClasses() {
		seen[string(c)] = true
	}
	for _, c := range IngestClasses() {
		if seen[c] {
			t.Errorf("class %s is twice", c)
		}
		seen[c] = true
	}
}
