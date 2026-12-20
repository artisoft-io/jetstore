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

func TestTheKeyLayout(t *testing.T) {
	name := "20261220T153045.123Z-0123456789ab"
	for _, tc := range []struct {
		make func(string, string) (string, error)
		want string
	}{
		{TelemetryKey, "spokes/spoke-1/telemetry/" + name + ".json"},
		{RequestKey, "spokes/spoke-1/requests/" + name + ".json"},
		{AckKey, "spokes/spoke-1/acks/" + name + ".json"},
		{ResultKey, "spokes/spoke-1/results/" + name + ".json"},
	} {
		got, err := tc.make("spoke-1", name)
		if err != nil || got != tc.want {
			t.Errorf("got %q, %v; want %q", got, err, tc.want)
		}
		parsed, err := ParseKey(got)
		if err != nil || parsed.StackID != "spoke-1" || parsed.Name != name {
			t.Errorf("ParseKey(%q) gave %+v, %v", got, parsed, err)
		}
	}
	if p, err := Prefix("spoke-1", Requests); err != nil || p != "spokes/spoke-1/requests/" {
		t.Errorf("Prefix gave %q, %v", p, err)
	}
	if p, err := SpokePrefix("spoke-1"); err != nil || p != "spokes/spoke-1/" {
		t.Errorf("SpokePrefix gave %q, %v", p, err)
	}
	if _, err := TelemetryKey("Spoke", name); err == nil {
		t.Error("a key for a malformed stack_id was made")
	}
	if _, err := TelemetryKey("spoke-1", "x"); err == nil {
		t.Error("a key for a malformed name was made")
	}
	if _, err := Key("spoke-1", Folder("other"), name); err == nil {
		t.Error("a key for an unknown folder was made")
	}
}

func TestParseKeyRefusesWhatTheLayoutDoesNotMake(t *testing.T) {
	name := "20261220T153045.123Z-0123456789ab"
	for _, bad := range []string{
		"",
		"spokes/",
		"other/spoke-1/telemetry/" + name + ".json",
		"spokes/spoke-1/telemetry/" + name,
		"spokes/spoke-1/telemetry/" + name + ".txt",
		"spokes/spoke-1/telemetry/sub/" + name + ".json",
		"spokes/spoke-1/other/" + name + ".json",
		"spokes/Spoke-1/telemetry/" + name + ".json",
		"spokes/spoke-1/telemetry/20261320T153045.123Z-0123456789ab.json", // month 13
		"spokes/spoke-1/telemetry/20261220T153045.123Z-0123456789AB.json",
		"spokes/spoke-1/telemetry/john-smith.json",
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
	for _, ok := range []string{"spokes/", "spokes/spoke-1/", "spokes/spoke-1/telemetry/", "spokes/spoke-1/results/"} {
		if err := ValidateListPrefix(ok); err != nil {
			t.Errorf("ValidateListPrefix(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"", "spokes", "spokes/spoke-1", "spokes/spoke-1/telemetry", "spokes/spoke-1/x/",
		"spokes/spoke-1/telemetry/a/", "spokes//", "other/"} {
		if err := ValidateListPrefix(bad); err == nil {
			t.Errorf("ValidateListPrefix(%q) accepted it", bad)
		}
	}
}
