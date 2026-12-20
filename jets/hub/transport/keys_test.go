package transport

import (
	"errors"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestValidateStackID(t *testing.T) {
	for _, ok := range []string{"a", "0", "spoke-1", "a-b-c", strings.Repeat("a", 40), "1abc"} {
		if err := ValidateStackID(ok); err != nil {
			t.Errorf("ValidateStackID(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-a", "A", "spoke_1", "spoke.1", "spoke/1", strings.Repeat("a", 41), " a", "a "} {
		if err := ValidateStackID(bad); err == nil {
			t.Errorf("ValidateStackID(%q) accepted it", bad)
		}
	}
}

// a1 is a spoke's address in the tests.
var a1 = Address{Account: "111111111111", StackID: "spoke-1"}

func TestTheKeyLayout(t *testing.T) {
	name := "20261220T153045.123Z-0123456789ab"
	for _, tc := range []struct {
		make func(Address, string) (string, error)
		want string
	}{
		{TelemetryKey, "spokes/111111111111/spoke-1/telemetry/" + name + ".json"},
		{RequestKey, "spokes/111111111111/spoke-1/requests/" + name + ".json"},
		{AckKey, "spokes/111111111111/spoke-1/acks/" + name + ".json"},
		{ResultKey, "spokes/111111111111/spoke-1/results/" + name + ".json"},
	} {
		got, err := tc.make(a1, name)
		if err != nil || got != tc.want {
			t.Errorf("got %q, %v; want %q", got, err, tc.want)
		}
		parsed, err := ParseKey(got)
		if err != nil || parsed.Address() != a1 || parsed.Name != name {
			t.Errorf("ParseKey(%q) gave %+v, %v", got, parsed, err)
		}
	}
	if p, err := Prefix(a1, Requests); err != nil || p != "spokes/111111111111/spoke-1/requests/" {
		t.Errorf("Prefix gave %q, %v", p, err)
	}
	if p, err := SpokePrefix(a1); err != nil || p != "spokes/111111111111/spoke-1/" {
		t.Errorf("SpokePrefix gave %q, %v", p, err)
	}
	if p, err := AccountPrefix("111111111111"); err != nil || p != "spokes/111111111111/" {
		t.Errorf("AccountPrefix gave %q, %v", p, err)
	}
	for _, bad := range []Address{{Account: "111111111111", StackID: "Spoke"}, {Account: "11111111111", StackID: "spoke-1"},
		{Account: "", StackID: "spoke-1"}, {Account: "spoke-1", StackID: "111111111111"}} {
		if _, err := TelemetryKey(bad, name); err == nil {
			t.Errorf("a key for the malformed address %+v was made", bad)
		}
	}
	if _, err := AccountPrefix("spoke-1"); err == nil {
		t.Error("an account prefix for a malformed account was made")
	}
	if _, err := TelemetryKey(a1, "x"); err == nil {
		t.Error("a key for a malformed name was made")
	}
	if _, err := Key(a1, Folder("other"), name); err == nil {
		t.Error("a key for an unknown folder was made")
	}
}

func TestParseKeyRefusesWhatTheLayoutDoesNotMake(t *testing.T) {
	name := "20261220T153045.123Z-0123456789ab"
	for _, bad := range []string{
		"",
		"spokes/",
		"other/111111111111/spoke-1/telemetry/" + name + ".json",
		"spokes/spoke-1/telemetry/" + name + ".json", // no account
		"spokes/11111111111/spoke-1/telemetry/" + name + ".json",
		"spokes/1111111111111/spoke-1/telemetry/" + name + ".json",
		"spokes/111111111111/spoke-1/telemetry/" + name,
		"spokes/111111111111/spoke-1/telemetry/" + name + ".txt",
		"spokes/111111111111/spoke-1/telemetry/sub/" + name + ".json",
		"spokes/111111111111/spoke-1/other/" + name + ".json",
		"spokes/111111111111/Spoke-1/telemetry/" + name + ".json",
		"spokes/111111111111/spoke-1/telemetry/20261320T153045.123Z-0123456789ab.json", // month 13
		"spokes/111111111111/spoke-1/telemetry/20261220T153045.123Z-0123456789AB.json",
		"spokes/111111111111/spoke-1/telemetry/john-smith.json",
	} {
		if _, err := ParseKey(bad); !errors.Is(err, ErrMalformedKey) {
			t.Errorf("ParseKey(%q) gave %v, want ErrMalformedKey", bad, err)
		}
	}
}

// Names sort as strings in the order of the times they were made at, to the
// millisecond, across a change of year, day and second.
func TestNamesSortByTime(t *testing.T) {
	base := time.Date(2026, 12, 31, 23, 59, 59, 998_000_000, time.UTC)
	var names, want []string
	for i := 0; i < 50; i++ {
		at := base.Add(time.Duration(i) * time.Millisecond * 7)
		n := NewName(at)
		want = append(want, n)
		names = append([]string{n}, names...)
		got, err := NameTime(n)
		if err != nil || !got.Equal(at.Truncate(time.Millisecond)) {
			t.Fatalf("NameTime(%q) gave %v, %v; want %v", n, got, err, at)
		}
	}
	sort.Strings(names)
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("sorted, name %d is %s, want %s", i, names[i], want[i])
		}
	}
	// A time in another zone is named in UTC.
	est := time.FixedZone("EST", -5*3600)
	if n := NewName(time.Date(2026, 12, 20, 10, 0, 0, 0, est)); !strings.HasPrefix(n, "20261220T150000.000Z-") {
		t.Errorf("NewName in EST gave %s, want 20261220T150000.000Z-...", n)
	}
	if a, b := NewBatchName(base), NewBatchName(base); a == b {
		t.Errorf("two names made in the same millisecond are equal: %s", a)
	}
	if err := ValidateName(NewRequestID(base)); err != nil {
		t.Errorf("a request_id is not a valid name: %v", err)
	}
}

func TestValidateListPrefix(t *testing.T) {
	for _, ok := range []string{"spokes/", "spokes/111111111111/", "spokes/111111111111/spoke-1/",
		"spokes/111111111111/spoke-1/telemetry/", "spokes/111111111111/spoke-1/results/"} {
		if err := ValidateListPrefix(ok); err != nil {
			t.Errorf("ValidateListPrefix(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"", "spokes", "spokes/spoke-1/", "spokes/111111111111", "spokes/111111111111/spoke-1",
		"spokes/111111111111/spoke-1/telemetry", "spokes/111111111111/spoke-1/x/", "spokes/111111111111/Spoke-1/",
		"spokes/111111111111/spoke-1/telemetry/a/", "spokes//", "spokes/111111111111//", "other/"} {
		if err := ValidateListPrefix(bad); err == nil {
			t.Errorf("ValidateListPrefix(%q) accepted it", bad)
		}
	}
}
