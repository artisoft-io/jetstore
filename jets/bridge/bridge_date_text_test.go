package bridge

import (
	"testing"
	"time"
)

// A date literal reads back as padded text, yyyy-mm-dd, as every other date a
// pipeline writes, so that a rule step's dates sort in date order as text. It
// was unpadded, 2022-5-2, until 2026-12-20. Read as a date it is a time.Time,
// unchanged.
func TestDateLiteralAsInterfaceIsPadded(t *testing.T) {
	js, err := LoadJetRules("", "test_data/bridge_test1.db", "")
	if err != nil {
		t.Fatalf("while loading workspace db: %v", err)
	}
	defer js.ReleaseJetRules()

	for _, c := range []struct{ literal, want string }{
		{"2022-05-02", "2022-05-02"},
		{"2022-12-31", "2022-12-31"},
		{"2022-10-09", "2022-10-09"},
	} {
		r, err := js.NewDateLiteral(c.literal)
		if err != nil {
			t.Fatalf("NewDateLiteral(%s): %v", c.literal, err)
		}
		for _, columnType := range []string{"", "text"} {
			if v, err := r.AsInterface(columnType); err != nil || v != c.want {
				t.Errorf("date %s AsInterface(%q) = %v, %v; want %s", c.literal, columnType, v, err, c.want)
			}
		}
		y, m, d, err := r.GetDateDetails()
		if err != nil {
			t.Fatalf("GetDateDetails(%s): %v", c.literal, err)
		}
		want := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
		if v, err := r.AsInterface("date"); err != nil || v != want {
			t.Errorf("date %s AsInterface(\"date\") = %v, %v; want %v", c.literal, v, err, want)
		}
	}
}
