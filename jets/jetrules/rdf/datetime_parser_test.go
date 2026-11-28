package rdf

import (
	"fmt"
	"testing"
	"time"
)

// This file contains test cases for parsing dates

func TestParseDate1(t *testing.T) {
	dt, err := ParseDate("2019-03-07")
	if err != nil {
		t.Error("date not valid:", err)
	}
	if dt.Year() != 2019 {
		t.Error("invalid year:", dt.Year())
	}
	if dt.Month() != 3 {
		t.Error("invalid month:", dt.Month())
	}
	if dt.Day() != 7 {
		t.Error("invalid day:", dt.Day())
	}
}

func TestParseDate2(t *testing.T) {
	_, err := ParseDate("2019-33-77")
	if err == nil {
		t.Error("Expected that date IS not valid")
	}
}

func TestParseDate3(t *testing.T) {
	dt, err := ParseDate("D20020324-01")
	if err != nil {
		t.Error("date not valid:", err)
	}
	if dt.Year() != 2002 {
		t.Error("invalid year:", dt.Year())
	}
	if dt.Month() != 3 {
		t.Error("invalid month:", dt.Month())
	}
	if dt.Day() != 24 {
		t.Error("invalid day:", dt.Day())
	}
}

func TestParseDate31(t *testing.T) {
	dt, err := ParseDate("20170111")
	if err != nil {
		t.Error("date not valid:", err)
	}
	if dt.Year() != 2017 {
		t.Error("invalid year:", dt.Year())
	}
	if dt.Month() != 1 {
		t.Error("invalid month:", dt.Month())
	}
	if dt.Day() != 11 {
		t.Error("invalid day:", dt.Day())
	}
}

func TestParseDate32(t *testing.T) {
	dt, err := ParseDate("01/11/2017")
	if err != nil {
		t.Error("date not valid:", err)
	}
	if dt.Year() != 2017 {
		t.Error("invalid year:", dt.Year())
	}
	if dt.Month() != 1 {
		t.Error("invalid month:", dt.Month())
	}
	if dt.Day() != 11 {
		t.Error("invalid day:", dt.Day())
	}
}

func TestParseDate33(t *testing.T) {
	dt, err := ParseDate("2017/01/11/2017")
	if err != nil {
		t.Error("date not valid:", err)
	}
	if dt.Year() != 2017 {
		t.Error("invalid year:", dt.Year())
	}
	if dt.Month() != 1 {
		t.Error("invalid month:", dt.Month())
	}
	if dt.Day() != 11 {
		t.Error("invalid day:", dt.Day())
	}
}

func TestParseDate4(t *testing.T) {
	_, err := ParseDate("D20024364-01")
	if err == nil {
		t.Error("Expected that date IS not valid")
	}
}

func TestParseDate5(t *testing.T) {
	_, err := ParseDateStrict("D20020324-01")
	if err == nil {
		t.Error("Expected that date IS not valid")
	}
}

func TestParseDate51(t *testing.T) {
	_, err := ParseDateStrict("2017/01/11/2017")
	if err == nil {
		t.Error("Expected that date IS not valid")
	}
}

func TestParseDate52(t *testing.T) {
	dt, err := ParseDateStrict("01/11/2017")
	if err != nil {
		t.Error("date not valid:", err)
	}
	if dt.Year() != 2017 {
		t.Error("invalid year:", dt.Year())
	}
	if dt.Month() != 1 {
		t.Error("invalid month:", dt.Month())
	}
	if dt.Day() != 11 {
		t.Error("invalid day:", dt.Day())
	}
}

func TestParseDate53(t *testing.T) {
	dt, err := ParseDateStrict("20170111")
	if err != nil {
		t.Error("date not valid:", err)
	}
	if dt.Year() != 2017 {
		t.Error("invalid year:", dt.Year())
	}
	if dt.Month() != 1 {
		t.Error("invalid month:", dt.Month())
	}
	if dt.Day() != 11 {
		t.Error("invalid day:", dt.Day())
	}
}

func TestParseDate54(t *testing.T) {
	dt, err := ParseDateStrict("2017-01-11")
	if err != nil {
		t.Error("date not valid:", err)
	}
	if dt.Year() != 2017 {
		t.Error("invalid year:", dt.Year())
	}
	if dt.Month() != 1 {
		t.Error("invalid month:", dt.Month())
	}
	if dt.Day() != 11 {
		t.Error("invalid day:", dt.Day())
	}
}

// An all-digit value is a date only as YYYYMMDD: eight digits parse without the
// regular expression, any other length is refused rather than read in part.
func TestParseDateAllDigits(t *testing.T) {
	for _, tc := range []struct {
		in     string
		want   string // ParseDateComponents; "" means refused
		strict string // ParseDateStrictComponents
	}{
		{"20250307", "2025-03-07", "2025-03-07"},
		{"20240229", "2024-02-29", "2024-02-29"},
		{"20251307", "", ""},       // month 13
		{"20250300", "", ""},       // day 0
		{"03072025", "", ""},       // MMDDYYYY is not read: month 20
		{"20250307103000", "", ""}, // a compact datetime is not a date
		{"2025030007", "", ""},     // was read in part, as 2025-03-07
		{"202503007", "", ""},      // likewise
		{"202503071", "", ""},
		{"1234567890", "", ""},
		// Not all digits: unchanged, the regular expression reads them.
		{"2025-03-07", "2025-03-07", "2025-03-07"},
		{"20250307T103000", "2025-03-07", ""},
		{"D20020324-01", "2002-03-24", ""},
	} {
		show := func(y, m, d int, err error) string {
			if err != nil {
				return ""
			}
			return fmt.Sprintf("%04d-%02d-%02d", y, m, d)
		}
		if got := show(ParseDateComponents(tc.in)); got != tc.want {
			t.Errorf("ParseDateComponents(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got := show(ParseDateStrictComponents(tc.in)); got != tc.strict {
			t.Errorf("ParseDateStrictComponents(%q) = %q, want %q", tc.in, got, tc.strict)
		}
	}
}

func BenchmarkParseDateDigits(b *testing.B) {
	for b.Loop() {
		_, _ = ParseDate("20250307")
	}
}

func BenchmarkParseDateSeparated(b *testing.B) {
	for b.Loop() {
		_, _ = ParseDate("2025-03-07")
	}
}

// The rules of 2026-11-28, which the C++ engine applies too (RdfAstTest.DateRules and
// RdfAstTest.DatetimeRules in jets/rdf/rdf_ast_test.cc, with the same rows): a date has
// a year from 1400 to 9999 and a day its month has, leap years included; a day may come
// first when the month is named (DD-MON-YYYY); and a datetime's time follows a T or a
// space, so digits after a date are not read as a time.
func TestParseDateRules(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string // ParseDate; "" means refused
	}{
		// An impossible day is refused (JM-399): time.Date normalised it until then.
		{"2025-02-30", ""},
		{"02/29/2025", ""},
		{"20250230", ""},
		{"2025-04-31", ""},
		{"2100-02-29", ""}, // not a leap year
		{"02/29/2024", "2024-02-29"},
		{"2000-02-29", "2000-02-29"},
		{"2025-12-31", "2025-12-31"},
		// The year is 1400 to 9999 (JM-401), the range the C++ engine always had.
		{"03/07/25", ""},
		{"0025-01-20", ""},
		{"1399-12-31", ""},
		{"1-2025-03-07", ""}, // matched as 1-20-25, read as year 25 until then
		{"1400-01-01", "1400-01-01"},
		{"9999-12-31", "9999-12-31"},
		// A day before a month name (JM-400).
		{"07-MAR-2025", "2025-03-07"},
		{"07MAR2025", "2025-03-07"},
		{"7-Mar-2025", "2025-03-07"},
		{"07/mar/2025", "2025-03-07"},
		{"31-DEC-2024 23:59:59", "2024-12-31"},
		{"30-FEB-2025", ""},
		{"07-MAR-25", ""},
		// The year first with a month name, unchanged.
		{"2025-MAR-07", "2025-03-07"},
		{"2025MAR07", "2025-03-07"},
		// A month name first is not a form: MAR-07-2025 matches 07-20-25, year 25.
		{"MAR-07-2025", ""},
		// Unchanged: the match is not anchored, so a date in a datetime is a date.
		{"03/07/2025x", "2025-03-07"},
		{"2025-03-07 23:30:00-05:00", "2025-03-07"},
		{"20250301-20250331", "2025-03-01"},
		{"D20020324-01", "2002-03-24"},
	} {
		got := ""
		if d, err := ParseDate(tc.in); err == nil {
			got = d.Format("2006-01-02")
		}
		if got != tc.want {
			t.Errorf("ParseDate(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseDatetimeRules(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string // ParseDatetime in UTC, RFC 3339 with nanoseconds; "" means refused
	}{
		// A time follows a T or a space (JM-402): these were 20:25:03.31 and 01:00.
		{"20250301-20250331", "2025-03-01T00:00:00Z"},
		{"D20020324-01", "2002-03-24T00:00:00Z"},
		{"03/07/20251", "2025-03-07T00:00:00Z"},
		{"2017-01-01-12.34.56", "2017-01-01T00:00:00Z"},
		// The forms the C++ engine's tests accept, unchanged.
		{"20170101", "2017-01-01T00:00:00Z"},
		{"20170101T000000,150", "2017-01-01T00:00:00.15Z"},
		{"20170101T000000,000002", "2017-01-01T00:00:00.000002Z"},
		{"20170101T010100,000002+01:01", "2017-01-01T00:00:00.000002Z"},
		{"20170101T000000,000002-01:01", "2017-01-01T01:01:00.000002Z"},
		{"20120727T233718.000000-00:00  (time zone part optional and ignored)", "2012-07-27T23:37:18Z"},
		{"2012-07-27 23:37:18", "2012-07-27T23:37:18Z"},
		{"2017-01-01T12:34", "2017-01-01T12:34:00Z"},
		{"2017-01-01T 12:34", "2017-01-01T12:34:00Z"},
		{"2017-01-01 00:00:00", "2017-01-01T00:00:00Z"},
		{"2017-01-01 12:34", "2017-01-01T12:34:00Z"},
		{"2017-01-01 12:34:00+01:23", "2017-01-01T11:11:00Z"},
		{"2017-01-01 12:34:00 +01:23", "2017-01-01T11:11:00Z"},
		{"2017-01-01 12:34:00.123456+01:23", "2017-01-01T11:11:00.123456Z"},
		{"2017-01-01 11:11:00-01:23", "2017-01-01T12:34:00Z"},
		{"2017-01-01 12:34+01:23", "2017-01-01T11:11:00Z"},
		{"2017-01-01 11-01:34", "2017-01-01T12:34:00Z"},
		{"2017-01-01 11-01", "2017-01-01T12:00:00Z"},
		{"2017-01-01 00:00:00,1", "2017-01-01T00:00:00.1Z"},
		{"2017-01-01 00:00:00.12345678", "2017-01-01T00:00:00.12345678Z"},
		{"07/27/2012 12:59:33.1", "2012-07-27T12:59:33.1Z"},
		{"2006-01-02T15:04:05", "2006-01-02T15:04:05Z"},
		// The date rules apply to a datetime's date.
		{"07-MAR-2025 10:30", "2025-03-07T10:30:00Z"},
		{"2025-02-30 10:30", ""},
		{"03/07/25 10:30", ""},
		{"not a datetime", ""},
		// A time of day out of range is refused (JM-433): time.Date normalised it until
		// then, 25:00 to 01:00 the next day, 10:75 to 11:15 and 10:30:75 to 10:31:15.
		{"2025-03-07 25:00", ""},
		{"2025-03-07 24:00:00", ""},
		{"2025-03-07 10:75", ""},
		{"2025-03-07 10:30:75", ""},
		{"2025-03-07 23:59:60", ""}, // no leap second
		{"20250307T250000", ""},
		{"2025-03-07 99", ""},
		{"2025-03-07 23:59:59", "2025-03-07T23:59:59Z"},
		{"2025-03-07 00:00:00", "2025-03-07T00:00:00Z"},
		// So is an offset out of range; an offset may still move the time to another day.
		{"2025-03-07 10:30+01:75", ""},
		{"2025-03-07 10:30-25:00", ""},
		{"2025-03-07 23:30:00-05:00", "2025-03-08T04:30:00Z"},
		{"2025-03-07 01:00+02:00", "2025-03-06T23:00:00Z"},
	} {
		got := ""
		if d, err := ParseDatetime(tc.in); err == nil {
			got = d.UTC().Format(time.RFC3339Nano)
		}
		if got != tc.want {
			t.Errorf("ParseDatetime(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
