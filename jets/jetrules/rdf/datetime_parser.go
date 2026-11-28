package rdf

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var dateRe, dateStrictRe *regexp.Regexp
var datetimeRe *regexp.Regexp

func init() {
	dateRe = regexp.MustCompile(`(\d{1,4})-?\/?(JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|OCT|NOV|DEC|\d{1,2})-?\/?(\d{1,4})`)
	dateStrictRe = regexp.MustCompile(`^(\d{1,4})-?\/?(JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|OCT|NOV|DEC|\d{1,2})-?\/?(\d{1,4})$`)
	// A time follows the date after a T (20170101T000000, 2017-01-01T12:34) or a space
	// (2017-01-01 12:34:00), and is optional. Until 2026-11-28 the separator was
	// [T-]?\s?, optional, so digits after the date were read as a time: 20250301-20250331
	// (a range) was 20:25:03 and D20020324-01 was 01:00. The capture groups are
	// unchanged. Same expression as date_time_regex in jets/rdf/rdf_date_time.cc.
	datetimeRe = regexp.MustCompile(`(\d{1,4})-?\/?(JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|OCT|NOV|DEC|\d{1,2})-?\/?(\d{1,4})(?:(?:T\s?|\s)(\d{1,2})[:.]?(\d{1,2})?[:.]?(\d{1,2})?[.,]?(\d+)?\s?([+-])?(\d{1,2})?[:.]?(\d{1,2})?)?`)
}

// The years a date may have: the range of the C++ engine's boost::gregorian dates.
const (
	minDateYear = 1400
	maxDateYear = 9999
)

// digitsDate reads a value made only of digits. An all-digit value is a date
// only as YYYYMMDD, eight digits; any other length (an identifier, a compact
// datetime such as 20250307103000) is refused rather than read in part, which
// the regular expression would do from its greedy day token. digits is false
// when the value has a character that is not a digit, and the caller then
// parses it as before. The scan stops at the first such character, so a date
// written with separators pays a few byte comparisons, and an eight-digit date
// is read without the regular expression.
func digitsDate(s string) (y, m, d int, digits bool, err error) {
	if len(s) == 0 {
		return 0, 0, 0, false, nil
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, 0, 0, false, nil
		}
	}
	if len(s) != 8 {
		return 0, 0, 0, true, fmt.Errorf("ParseDate: an all-digit date must have 8 digits (YYYYMMDD): %s", s)
	}
	num := func(from, to int) int {
		v := 0
		for i := from; i < to; i++ {
			v = v*10 + int(s[i]-'0')
		}
		return v
	}
	y, m, d = num(0, 4), num(4, 6), num(6, 8)
	return y, m, d, true, validateYMD(y, m, d)
}

func ParseDateComponents(date string) (int, int, int, error) {
	if y, m, d, digits, err := digitsDate(date); digits {
		if err != nil {
			return 0, 0, 0, err
		}
		return y, m, d, nil
	}
	ntok := dateRe.FindStringSubmatch(strings.ToUpper(date))
	if len(ntok) < 4 {
		return 0, 0, 0, fmt.Errorf("ParseDate: Argument is not a date: %s", date)
	}
	token1 := ntok[1]
	token2 := ntok[2]
	token3 := ntok[3]
	y, m, d, err := getDateComponents(token1, token2, token3)
	if err != nil {
		return 0, 0, 0, err
	}
	return y, m, d, validateYMD(y, m, d)
}

func ParseDateStrictComponents(date string) (int, int, int, error) {
	if y, m, d, digits, err := digitsDate(date); digits {
		if err != nil {
			return 0, 0, 0, err
		}
		return y, m, d, nil
	}
	ntok := dateStrictRe.FindStringSubmatch(strings.ToUpper(date))
	if len(ntok) < 4 {
		return 0, 0, 0, fmt.Errorf("ParseDate: Argument is not a date: %s", date)
	}
	token1 := ntok[1]
	token2 := ntok[2]
	token3 := ntok[3]
	y, m, d, err := getDateComponents(token1, token2, token3)
	if err != nil {
		return 0, 0, 0, err
	}
	return y, m, d, validateYMD(y, m, d)
}

// getDateComponents reads the three tokens of a date. A first token of four digits is
// the year (YYYY-MM-DD, YYYY-MON-DD); otherwise the year is last, and the first token
// is the day when the second is a month name (DD-MON-YYYY, DDMONYYYY) and the month
// when it is not (MM-DD-YYYY). Until 2026-11-28 the first was always read as the
// month, so 07-MAR-2025 was never a date. Same rule as date_from_tokens in
// jets/rdf/rdf_date_time.cc.
func getDateComponents(token1, token2, token3 string) (int, int, int, error) {
	yearTok, monthTok, dayTok := token3, token1, token2
	switch {
	case len(token1) == 4:
		yearTok, monthTok, dayTok = token1, token2, token3
	case isMonthName(token2):
		yearTok, monthTok, dayTok = token3, token2, token1
	}
	y, err := strconv.Atoi(yearTok)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("ParseDate: error parsing the year %s: %v", yearTok, err)
	}
	m, err := month2Int(monthTok)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("ParseDate: error parsing the month %s: %v", monthTok, err)
	}
	d, err := strconv.Atoi(dayTok)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("ParseDate: error parsing the day %s: %v", dayTok, err)
	}
	return y, m, d, validateYMD(y, m, d)
}

// isMonthName reports whether a date token is a month's three-letter name rather than
// its number; the regular expressions give only those two forms.
func isMonthName(tok string) bool {
	return len(tok) == 3 && tok[0] >= 'A' && tok[0] <= 'Z'
}

// daysIn is the number of days of month m of year y, February 29 in a leap year of the
// Gregorian calendar.
func daysIn(y, m int) int {
	switch m {
	case 2:
		if y%4 == 0 && (y%100 != 0 || y%400 == 0) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

// validateYMD accepts a date the engines hold: year 1400 to 9999, month 1 to 12, and a
// day the month has, leap years included. The C++ engine applies the same rule
// (valid_ymd in jets/rdf/rdf_date_time.cc). Until 2026-11-28 the year could be 0 to
// 9999 and the day up to 31 in any month, and time.Date then normalised what it was
// given: 2025-02-30 became 2025-03-02 and 03/07/25 the year 25, where the C++ engine
// had neither.
func validateYMD(y, m, d int) error {
	if y < minDateYear || y > maxDateYear {
		return fmt.Errorf("ParseDate: error, invalid year %d (want %d to %d)", y, minDateYear, maxDateYear)
	}
	if m < 1 || m > 12 {
		return fmt.Errorf("ParseDate: error, invalid month %d", m)
	}
	if d < 1 || d > daysIn(y, m) {
		return fmt.Errorf("ParseDate: error, invalid day %d of %04d-%02d", d, y, m)
	}
	return nil
}

// validateHMS accepts a time of day as it is written, before a time zone offset moves
// it: hour 0 to 23, minute and second 0 to 59. There is no leap second (:60): neither
// engine's time type holds one. The C++ engine applies the same rule (valid_hms in
// jets/rdf/rdf_date_time.cc). Until 2026-11-28 time.Date normalised what it was given,
// so 25:00 was 01:00 the next day and 10:75 was 11:15, as boost::posix_time did in the
// C++ engine.
func validateHMS(hr, min, sec int) error {
	if hr > 23 {
		return fmt.Errorf("error, invalid hour %d", hr)
	}
	if min > 59 {
		return fmt.Errorf("error, invalid minute %d", min)
	}
	if sec > 59 {
		return fmt.Errorf("error, invalid second %d", sec)
	}
	return nil
}

func ParseDate(date string) (*time.Time, error) {
	if len(date) < 8 {
		return nil, fmt.Errorf("ParseDate: Argument is not in a valid date format (min 8 char): %s", date)
	}
	y, m, d, err := ParseDateComponents(date)
	if err != nil {
		return nil, err
	}
	result := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	return &result, nil
}

// This version validate if the argument is only a date, no extra charaters before or after
func ParseDateStrict(date string) (*time.Time, error) {
	if len(date) < 8 {
		return nil, fmt.Errorf("ParseDate: Argument is not in a valid date format (min 8 char): %s", date)
	}
	y, m, d, err := ParseDateStrictComponents(date)
	if err != nil {
		return nil, err
	}
	result := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	return &result, nil
}

func ParseDatetime(datetime string) (*time.Time, error) {
	ntok := datetimeRe.FindStringSubmatch(strings.ToUpper(datetime))
	if len(ntok) < 4 {
		return nil, fmt.Errorf("ParseDatetime: Argument is not a datetime: %s", datetime)
	}
	// Get the date portion
	y, m, d, err := getDateComponents(ntok[1], ntok[2], ntok[3])
	if err != nil {
		return nil, fmt.Errorf("ParseDatetime: %v", err)
	}

	if len(ntok) < 5 || len(ntok[4]) == 0 {
		result := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
		return &result, nil
	}

	// Get the duration portion
	var hr, min, sec, frac int
	precision := 9 // time library precision in go is nanosecond
	if len(ntok) > 4 && len(ntok[4]) > 0 {
		if hr, err = strconv.Atoi(ntok[4]); err != nil {
			return nil, fmt.Errorf("ParseDatetime: error parsing the hours %s: %v", ntok[4], err)
		}
	}
	if len(ntok) > 5 && len(ntok[5]) > 0 {
		if min, err = strconv.Atoi(ntok[5]); err != nil {
			return nil, fmt.Errorf("ParseDatetime: error parsing the minutes %s: %v", ntok[5], err)
		}
	}
	if len(ntok) > 6 && len(ntok[6]) > 0 {
		if sec, err = strconv.Atoi(ntok[6]); err != nil {
			return nil, fmt.Errorf("ParseDatetime: error parsing the seconds %s: %v", ntok[6], err)
		}
	}
	if len(ntok) > 7 && len(ntok[7]) > 0 {
		fracStr := ntok[7]
		if len(fracStr) >= precision {
			// Drop excess digits
			fracStr = fracStr[0:precision]
		}
		if frac, err = strconv.Atoi(fracStr); err != nil {
			return nil, fmt.Errorf("ParseDatetime: error parsing the fraction %s: %v", fracStr, err)
		}
		if len(fracStr) < precision {
			// trailing zeros get dropped from the string,
			// "1:01:01.1" would yield .000001 instead of .100000
			// the power() compensates for the missing decimal
			// places
			frac *= int(math.Pow10(precision - len(fracStr)))
		}
	}
	if err = validateHMS(hr, min, sec); err != nil {
		return nil, fmt.Errorf("ParseDatetime: %v: %s", err, datetime)
	}
	// timezone
	if len(ntok) > 9 && len(ntok[9]) > 0 {
		var hr_offset, min_offset int
		sign := ntok[8]
		if hr_offset, err = strconv.Atoi(ntok[9]); err != nil {
			return nil, fmt.Errorf("ParseDatetime: error parsing the timezone hours %s: %v", ntok[9], err)
		}
		if len(ntok) > 10 && len(ntok[10]) > 0 {
			if min_offset, err = strconv.Atoi(ntok[10]); err != nil {
				return nil, fmt.Errorf("ParseDatetime: error parsing the timezone minutes %s: %v", ntok[10], err)
			}
		}
		if hr_offset > 23 || min_offset > 59 {
			return nil, fmt.Errorf("ParseDatetime: error, invalid time zone offset %02d:%02d: %s", hr_offset, min_offset, datetime)
		}
		if sign == "-" {
			hr += hr_offset
			min += min_offset
		} else {
			hr -= hr_offset
			min -= min_offset
		}
	}
	// That's it
	result := time.Date(y, time.Month(m), d, hr, min, sec, frac, time.UTC)
	return &result, nil
}

func month2Int(month string) (int, error) {
	if len(month) == 3 {
		if month == "JAN" {
			return 1, nil
		}
		if month == "FEB" {
			return 2, nil
		}
		if month == "MAR" {
			return 3, nil
		}
		if month == "APR" {
			return 4, nil
		}
		if month == "MAY" {
			return 5, nil
		}
		if month == "JUN" {
			return 6, nil
		}
		if month == "JUL" {
			return 7, nil
		}
		if month == "AUG" {
			return 8, nil
		}
		if month == "SEP" {
			return 9, nil
		}
		if month == "OCT" {
			return 10, nil
		}
		if month == "NOV" {
			return 11, nil
		}
		if month == "DEC" {
			return 12, nil
		}
		return 0, fmt.Errorf("error: %s is not a month", month)
	} else {
		return strconv.Atoi(month)
	}
}
