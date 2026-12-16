package pipelinehold

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
)

// fakeStore is a parameter store of one map.
type fakeStore struct {
	params map[string]string
	getErr error
}

func (f *fakeStore) GetParameter(_ context.Context, in *ssm.GetParameterInput, _ ...func(*ssm.Options)) (*ssm.GetParameterOutput, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	v, ok := f.params[*in.Name]
	if !ok {
		return nil, &types.ParameterNotFound{Message: aws.String("not found")}
	}
	return &ssm.GetParameterOutput{Parameter: &types.Parameter{Name: in.Name, Value: aws.String(v)}}, nil
}

func (f *fakeStore) PutParameter(_ context.Context, in *ssm.PutParameterInput, _ ...func(*ssm.Options)) (*ssm.PutParameterOutput, error) {
	f.params[*in.Name] = *in.Value
	return &ssm.PutParameterOutput{}, nil
}

func (f *fakeStore) DeleteParameter(_ context.Context, in *ssm.DeleteParameterInput, _ ...func(*ssm.Options)) (*ssm.DeleteParameterOutput, error) {
	if _, ok := f.params[*in.Name]; !ok {
		return nil, &types.ParameterNotFound{Message: aws.String("not found")}
	}
	delete(f.params, *in.Name)
	return &ssm.DeleteParameterOutput{}, nil
}

func useFake(t *testing.T, name string) *fakeStore {
	t.Helper()
	f := &fakeStore{params: map[string]string{}}
	t.Setenv(EnvParameter, name)
	storeMu.Lock()
	theStore = f
	storeMu.Unlock()
	t.Cleanup(func() {
		storeMu.Lock()
		theStore = nil
		storeMu.Unlock()
	})
	return f
}

func TestNotConfiguredIsNeverHeld(t *testing.T) {
	t.Setenv(EnvParameter, "")
	if Available() {
		t.Fatal("available with no parameter named")
	}
	if h, err := Get(context.Background()); err != nil || h.Held {
		t.Fatalf("Get: %+v, %v", h, err)
	}
	if IsHeld(context.Background()) {
		t.Fatal("held with no parameter named")
	}
	if _, err := Set(context.Background(), "a@b", ""); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Set: %v", err)
	}
	if err := Clear(context.Background()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Clear: %v", err)
	}
}

func TestSetGetClear(t *testing.T) {
	f := useFake(t, "/jetstore/pipelineHold")
	ctx := context.Background()
	if IsHeld(ctx) {
		t.Fatal("held before Set")
	}
	h, err := Set(ctx, "admin@x", "database upgrade")
	if err != nil || !h.Held || h.HeldBy != "admin@x" || h.Reason != "database upgrade" || h.Since == "" {
		t.Fatalf("Set: %+v, %v", h, err)
	}
	got, err := Get(ctx)
	if err != nil || got != h {
		t.Fatalf("Get after Set: %+v (want %+v), %v", got, h, err)
	}
	if !IsHeld(ctx) {
		t.Fatal("not held after Set")
	}
	if err := Clear(ctx); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if IsHeld(ctx) || len(f.params) != 0 {
		t.Fatalf("held after Clear: %v", f.params)
	}
	// Clearing twice is not an error.
	if err := Clear(ctx); err != nil {
		t.Fatalf("second Clear: %v", err)
	}
}

// A value written by hand, not the JSON Set writes, still holds.
func TestValueNotJSONStillHolds(t *testing.T) {
	f := useFake(t, "/jetstore/pipelineHold")
	f.params["/jetstore/pipelineHold"] = "on"
	h, err := Get(context.Background())
	if err != nil || !h.Held || h.Reason != "on" {
		t.Fatalf("Get: %+v, %v", h, err)
	}
}

// The script writes the JSON Set writes; this is the form its value takes.
func TestScriptValueReads(t *testing.T) {
	f := useFake(t, "/jetstore/pipelineHoldQA")
	f.params["/jetstore/pipelineHoldQA"] = `{"held_by":"upgrade_db_platform.sh (arn:aws:iam::1:user/x)","since":"2026-12-11T23:09:00Z","reason":"Aurora platform upgrade"}`
	h, err := Get(context.Background())
	if err != nil || !h.Held || h.Reason != "Aurora platform upgrade" || h.Since != "2026-12-11T23:09:00Z" {
		t.Fatalf("Get: %+v, %v", h, err)
	}
}

// A failed read is an error from Get and not held from IsHeld.
func TestReadFailureIsNotHeld(t *testing.T) {
	f := useFake(t, "/jetstore/pipelineHold")
	f.params["/jetstore/pipelineHold"] = "{}"
	f.getErr = errors.New("AccessDeniedException")
	if _, err := Get(context.Background()); err == nil {
		t.Fatal("Get: no error")
	}
	if IsHeld(context.Background()) {
		t.Fatal("held on a failed read")
	}
}
