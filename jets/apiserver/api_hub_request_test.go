package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/artisoft-io/jetstore/jets/hub/control"
)

type fakeHubOps struct{ calls []string }

func (f *fakeHubOps) ListSpokes() map[string]any {
	f.calls = append(f.calls, "list_spokes")
	return map[string]any{"spokes": []any{}}
}
func (f *fakeHubOps) ListRequests(_ context.Context, limit int) (map[string]any, error) {
	b, _ := json.Marshal(limit)
	f.calls = append(f.calls, "list_requests "+string(b))
	return map[string]any{"requests": []any{}}, nil
}
func (f *fakeHubOps) Propose(_ context.Context, email, stackID, name string, params map[string]json.RawMessage) (map[string]any, error) {
	b, _ := json.Marshal(params)
	f.calls = append(f.calls, "propose "+email+" "+stackID+" "+name+" "+string(b))
	if stackID == "far" {
		return nil, &control.Error{Status: http.StatusBadRequest, Message: "not a direct spoke"}
	}
	return map[string]any{"request_id": "r"}, nil
}

func TestHubRequestDispatch(t *testing.T) {
	ctx := context.Background()
	// A stack that is not a hub answers 404 to every action.
	if _, code, err := hubRequestDispatch(ctx, nil, &HubRequestAction{Action: "list_spokes"}, "a@x"); code != http.StatusNotFound || err == nil {
		t.Fatalf("not a hub: %d %v", code, err)
	}
	f := &fakeHubOps{}
	for _, c := range []struct {
		a    HubRequestAction
		code int
	}{
		{HubRequestAction{Action: "list_spokes"}, 200},
		{HubRequestAction{Action: "list_requests", Limit: 20}, 200},
		{HubRequestAction{Action: "propose", StackID: "s", Runbook: "health",
			Parameters: map[string]json.RawMessage{"min": json.RawMessage("2")}}, 200},
		{HubRequestAction{Action: "propose", StackID: "far", Runbook: "health"}, 400},
		{HubRequestAction{Action: "propose", Runbook: "health"}, 400},
		{HubRequestAction{Action: "drop_table"}, 400},
	} {
		if _, code, _ := hubRequestDispatch(ctx, f, &c.a, "a@x"); code != c.code {
			t.Errorf("%+v: %d, want %d", c.a, code, c.code)
		}
	}
	want := []string{"list_spokes", "list_requests 20", `propose a@x s health {"min":2}`, "propose a@x far health null"}
	if len(f.calls) != len(want) {
		t.Fatalf("calls %q", f.calls)
	}
	for i := range want {
		if f.calls[i] != want[i] {
			t.Errorf("call %d %q, want %q", i, f.calls[i], want[i])
		}
	}
}
