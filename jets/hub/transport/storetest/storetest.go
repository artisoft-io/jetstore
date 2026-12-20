// Package storetest holds the tests every transport.Store passes: the
// directory store's, the S3 store's against a stand-in for S3, and any other's.
package storetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
)

// Run runs the Store tests, each against a new, empty store from newStore.
func Run(t *testing.T, newStore func(t *testing.T) transport.Store) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 20, 15, 30, 45, 123_000_000, time.UTC)
	// Two spokes in one account cannot be, but the listing of a prefix is tested
	// against a key that shares its account, its stack_id's start, or neither.
	addr := func(stackID string) transport.Address {
		return transport.Address{Account: "111111111111", StackID: stackID}
	}
	key := func(t *testing.T, stackID string, f transport.Folder, at time.Time) string {
		t.Helper()
		k, err := transport.Key(addr(stackID), f, transport.NewName(at))
		if err != nil {
			t.Fatal(err)
		}
		return k
	}

	t.Run("put then get", func(t *testing.T) {
		s := newStore(t)
		k := key(t, "spoke-a", transport.Telemetry, t0)
		if err := s.Put(ctx, k, []byte(`{"a":1}`)); err != nil {
			t.Fatalf("Put: %v", err)
		}
		got, err := s.Get(ctx, k)
		if err != nil || !bytes.Equal(got, []byte(`{"a":1}`)) {
			t.Fatalf("Get gave %q, %v; want the body put", got, err)
		}
	})

	t.Run("put refuses to overwrite and keeps the first object", func(t *testing.T) {
		s := newStore(t)
		k := key(t, "spoke-a", transport.Acks, t0)
		if err := s.Put(ctx, k, []byte(`{"first":true}`)); err != nil {
			t.Fatalf("Put: %v", err)
		}
		if err := s.Put(ctx, k, []byte(`{"second":true}`)); !errors.Is(err, transport.ErrExists) {
			t.Fatalf("a second Put gave %v, want ErrExists", err)
		}
		if got, _ := s.Get(ctx, k); !bytes.Equal(got, []byte(`{"first":true}`)) {
			t.Errorf("after the refused Put the object is %q, want the first", got)
		}
	})

	t.Run("get of a missing key is ErrNotFound", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.Get(ctx, key(t, "spoke-a", transport.Requests, t0)); !errors.Is(err, transport.ErrNotFound) {
			t.Fatalf("Get gave %v, want ErrNotFound", err)
		}
	})

	t.Run("malformed keys and prefixes are refused before the bucket", func(t *testing.T) {
		s := newStore(t)
		for _, bad := range []string{"", "spokes/111111111111/spoke-a/telemetry/x.json",
			"spokes/111111111111/Spoke/telemetry/" + transport.NewName(t0) + ".json",
			"spokes/spoke-a/telemetry/" + transport.NewName(t0) + ".json",
			"spokes/111111111111/spoke-a/other/" + transport.NewName(t0) + ".json",
			"spokes/111111111111/spoke-a/telemetry/../" + transport.NewName(t0) + ".json"} {
			if err := s.Put(ctx, bad, []byte("{}")); err == nil {
				t.Errorf("Put(%q) succeeded, want a refusal", bad)
			}
			if _, err := s.Get(ctx, bad); err == nil || errors.Is(err, transport.ErrNotFound) {
				t.Errorf("Get(%q) gave %v, want a refusal of the key", bad, err)
			}
		}
		for _, bad := range []string{"", "spokes", "other/", "spokes/spoke-a/", "spokes/111111111111/spoke-a",
			"spokes/111111111111/spoke-a/other/", "spokes/111111111111/spoke-a/telemetry/x/"} {
			if _, _, err := s.List(ctx, bad, "", 0); err == nil {
				t.Errorf("List(%q) succeeded, want a refusal", bad)
			}
		}
		p, _ := transport.Prefix(addr("spoke-a"), transport.Telemetry)
		if _, _, err := s.List(ctx, p, "spokes/111111111111/spoke-b/telemetry/x", 0); err == nil {
			t.Error("List after a key outside the prefix succeeded, want a refusal")
		}
		if _, _, err := s.List(ctx, p, "", transport.MaxListLimit+1); err == nil {
			t.Error("List over the limit succeeded, want a refusal")
		}
	})

	t.Run("an object over the bound is refused", func(t *testing.T) {
		s := newStore(t)
		big := make([]byte, transport.MaxObjectBytes+1)
		if err := s.Put(ctx, key(t, "spoke-a", transport.Telemetry, t0), big); !errors.Is(err, transport.ErrTooLarge) {
			t.Fatalf("Put of %d bytes gave %v, want ErrTooLarge", len(big), err)
		}
	})

	t.Run("list is in time order, after a key, paginated, and within its prefix", func(t *testing.T) {
		s := newStore(t)
		var want []string
		// Put out of order, so the order listed is the store's and not the puts'.
		for _, i := range []int{3, 0, 4, 1, 2} {
			k := key(t, "spoke-a", transport.Telemetry, t0.Add(time.Duration(i)*time.Second))
			if err := s.Put(ctx, k, []byte(fmt.Sprintf(`{"i":%d}`, i))); err != nil {
				t.Fatal(err)
			}
			want = append(want, k)
		}
		// Others that the listing must not return.
		other, _ := transport.TelemetryKey(transport.Address{Account: "222222222222", StackID: "spoke-a"}, transport.NewName(t0))
		for _, k := range []string{key(t, "spoke-a", transport.Acks, t0), key(t, "spoke-ab", transport.Telemetry, t0),
			key(t, "spoke-b", transport.Telemetry, t0), other} {
			if err := s.Put(ctx, k, []byte("{}")); err != nil {
				t.Fatal(err)
			}
		}
		sorted := []string{want[1], want[3], want[4], want[0], want[2]}
		p, _ := transport.Prefix(addr("spoke-a"), transport.Telemetry)

		got, more, err := s.List(ctx, p, "", 0)
		if err != nil || more || fmt.Sprint(got) != fmt.Sprint(sorted) {
			t.Fatalf("List gave %v, %v, %v; want %v, false", got, more, err, sorted)
		}
		var pages []string
		after := ""
		for n := 0; n < 10; n++ {
			page, more, err := s.List(ctx, p, after, 2)
			if err != nil {
				t.Fatal(err)
			}
			if len(page) > 2 {
				t.Fatalf("a page of limit 2 has %d keys", len(page))
			}
			pages = append(pages, page...)
			if !more {
				break
			}
			after = page[len(page)-1]
		}
		if fmt.Sprint(pages) != fmt.Sprint(sorted) {
			t.Errorf("paging by 2 gave %v, want %v", pages, sorted)
		}
		got, more, err = s.List(ctx, p, sorted[2], 0)
		if err != nil || more || fmt.Sprint(got) != fmt.Sprint(sorted[3:]) {
			t.Errorf("List after %s gave %v, %v, %v; want %v", sorted[2], got, more, err, sorted[3:])
		}
		got, _, err = s.List(ctx, p, sorted[4], 0)
		if err != nil || len(got) != 0 {
			t.Errorf("List after the last key gave %v, %v; want nothing", got, err)
		}
		sp, _ := transport.SpokePrefix(addr("spoke-a"))
		got, _, _ = s.List(ctx, sp, "", 0)
		if len(got) != 6 {
			t.Errorf("List of the spoke's prefix gave %d keys %v, want 6 (five batches and an ack)", len(got), got)
		}
		ap, _ := transport.AccountPrefix("111111111111")
		got, _, _ = s.List(ctx, ap, "", 0)
		if len(got) != 8 {
			t.Errorf("List of the account's prefix gave %d keys %v, want 8 (the spoke's six and two other stacks')", len(got), got)
		}
	})

	t.Run("list of an empty prefix is empty", func(t *testing.T) {
		s := newStore(t)
		p, _ := transport.Prefix(addr("spoke-a"), transport.Requests)
		got, more, err := s.List(ctx, p, "", 0)
		if err != nil || more || len(got) != 0 {
			t.Fatalf("List gave %v, %v, %v; want nothing", got, more, err)
		}
	})
}
