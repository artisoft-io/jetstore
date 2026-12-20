package control

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
)

// newValue stands for a value a newer release added to an open enum's
// vocabulary: a well-formed token this release does not know.
const newValue = "a_value_added_later"

// rewrite replaces old with new in the object at key, as a newer release's
// encoder would have written it. The store refuses a second put at a key, so
// the file is written in place.
func (f *fixture) rewrite(key, old, new string) {
	f.t.Helper()
	data, err := f.store.Get(f.ctx, key)
	if err != nil {
		f.t.Fatal(err)
	}
	changed := bytes.ReplaceAll(data, []byte(old), []byte(new))
	if bytes.Equal(changed, data) {
		f.t.Fatalf("%s holds no %s", key, old)
	}
	path := filepath.Join(f.store.Store.(*transport.DirStore).Root, filepath.FromSlash(key))
	if err := os.WriteFile(path, changed, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// A spoke reads a request of a kind a newer hub added, and refuses it as a
// kind it does not support, not as a request it cannot read.
func TestASpokeRefusesARequestKindAddedLaterAsUnsupported(t *testing.T) {
	f := newFixture(t)
	id := transport.NewRequestID(time.Now())
	env, _ := contract.NewEnvelope(tSpoke, &contract.Request{RequestID: id, RequestKind: contract.RequestReportVersions,
		Parameters: contract.Parameters{}, RequestedByRole: "designated_admin", RequestedAt: time.Now()}, time.Now())
	body, err := contract.EncodeEnvelope(env, contract.SuppressSmallCounts)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := transport.RequestKey(tAddr, id)
	if err = f.store.Put(f.ctx, key, body); err != nil {
		t.Fatal(err)
	}
	f.rewrite(key, `"request_kind":"`+contract.RequestReportVersions+`"`, `"request_kind":"`+newValue+`"`)
	f.cycle()
	if got, want := refusalOf(f.ack(id)), "refused:"+contract.AckRefusedUnsupportedKind; got != want {
		t.Errorf("a request of a kind added later: %s, want %s", got, want)
	}
}

// A hub reads an ack whose refusal class, and a result whose statuses, a
// newer spoke added: it stores them as sent, and moves its requests as it
// would for any refusal and any result.
func TestAHubReadsAckAndResultValuesAddedLater(t *testing.T) {
	f := newFixture(t)
	statusOf := func(id string) string {
		var s string
		if err := f.pool.QueryRow(f.ctx, `SELECT status FROM jetsapi.hub_request WHERE request_id = $1`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	id, run := f.completedRun()
	refused := f.propose("unlisted", nil)
	f.cycle()
	if _, err := f.exec.Release(f.ctx, tKE, run, datatable.ReleaseOptions{}); err != nil {
		t.Fatal(err)
	}
	f.cycle()
	ackKey, _ := transport.AckKey(tAddr, refused)
	f.rewrite(ackKey, `"refusal_class":"`+contract.AckRefusedNotPermitted+`"`, `"refusal_class":"`+newValue+`"`)
	resultKey, _ := transport.ResultKey(tAddr, id)
	f.rewrite(resultKey, `"status":"completed"`, `"status":"`+newValue+`"`)

	if err := f.hub.Cycle(f.ctx); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.hub_ingest_refusal`); n != 0 {
		t.Errorf("%d objects refused", n)
	}
	if statusOf(id) != StatusCompleted || statusOf(refused) != StatusRefused {
		t.Errorf("the requests are %s and %s, want completed and refused", statusOf(id), statusOf(refused))
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.hub_ack WHERE request_id = $1 AND refusal_class = $2`, refused, newValue); n != 1 {
		t.Errorf("the ack's refusal class is not stored as sent (%d rows)", n)
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.hub_runbook_result WHERE request_id = $1 AND status = $2
		AND steps::text LIKE '%' || $2 || '%'`, id, newValue); n != 1 {
		t.Errorf("the result's statuses are not stored as sent (%d rows)", n)
	}
}
