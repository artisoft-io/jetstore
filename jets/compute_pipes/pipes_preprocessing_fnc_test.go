package compute_pipes

import (
	"bytes"
	"testing"
	"time"
)

// format_date has one behaviour since 2026-11-28: a value that is not a date writes
// an empty part of the key and is not an error. These rows pin it through the
// parser both callers use (the hash and map_reduce evaluators), including the
// values the date parser refuses since 2026-11-28.
func TestFormatDateUnparsableWritesAnEmptyPart(t *testing.T) {
	columns := &map[string]int{"name": 0, "dob": 1}
	pfnc, err := ParsePreprocessingExpressions([]string{"name", "format_date(dob)"}, true, columns)
	if err != nil {
		t.Fatalf("ParsePreprocessingExpressions: %v", err)
	}
	cases := []struct {
		dob  any
		want string
	}{
		{"6-14-2024", "NAME|20240614"},
		{"2024-06-14", "NAME|20240614"},
		{time.Date(2024, 6, 14, 10, 30, 0, 0, time.UTC), "NAME|20240614"},
		{"not a date", "NAME|"},
		{"2025-02-30", "NAME|"}, // an impossible day
		{"03/07/25", "NAME|"},   // a year below 1400
		{"", "NAME|"},
		{nil, "NAME|"},
	}
	for _, c := range cases {
		buf := &bytes.Buffer{}
		if err := makeAlternateKey(buf, &pfnc, "|", &[]any{"name", c.dob}); err != nil {
			t.Errorf("dob %v: an unparsable date must not be an error, got %v", c.dob, err)
			continue
		}
		if got := buf.String(); got != c.want {
			t.Errorf("dob %v: got %q, want %q", c.dob, got, c.want)
		}
	}
}
