package contract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
)

// SuppressedMarker stands for a count from 1 to 10 that small-count
// suppression withheld. A decoder accepts it wherever a count or a
// suppressible value may stand.
const SuppressedMarker = "1-10"

// smallCountMax is the largest count suppression withholds; 0 is never
// withheld.
const smallCountMax = 10

// Count is a count of records: a non-negative integer, or SuppressedMarker.
// It marshals as a JSON number, or as the marker string.
type Count struct {
	n          int64
	suppressed bool
}

// CountOf returns the count n. A negative n is refused at encoding.
func CountOf(n int64) *Count { return &Count{n: n} }

// Value returns the count, and false when it was suppressed.
func (c Count) Value() (int64, bool) { return c.n, !c.suppressed }

// Suppressed reports whether the count is SuppressedMarker.
func (c Count) Suppressed() bool { return c.suppressed }

func (c Count) MarshalJSON() ([]byte, error) {
	if c.suppressed {
		return json.Marshal(SuppressedMarker)
	}
	return []byte(strconv.FormatInt(c.n, 10)), nil
}

func (c *Count) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil || s != SuppressedMarker {
			return errors.New("a count is a number or the suppressed marker")
		}
		*c = Count{suppressed: true}
		return nil
	}
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil || n < 0 {
		return errors.New("a count is a non-negative integer")
	}
	*c = Count{n: n}
	return nil
}

// Value is a detection's observed or expected value: a decimal number, a date
// (2006-01-02), or SuppressedMarker. Nothing else is a Value, so a detector's
// prose ("0 records outside") cannot cross: ValueOf refuses it and the
// publisher sends null.
type Value string

var valuePattern = regexp.MustCompile(`^(-?[0-9]{1,18}(\.[0-9]{1,18})?|[0-9]{4}-[0-9]{2}-[0-9]{2})$`)

// ValueOf returns s as a Value, and false when s is not one.
func ValueOf(s string) (*Value, bool) {
	if !validValue(s) {
		return nil, false
	}
	v := Value(s)
	return &v, true
}

func validValue(s string) bool { return s == SuppressedMarker || valuePattern.MatchString(s) }

// RefOf is a detection's reference: the hex SHA-256 of the spoke's own
// anomaly_id or hypothesis_id. The hub can tell two detections apart and a
// person at the spoke can find the row, while the id's text, which embeds a
// table name and a session id, does not cross.
func RefOf(id string) string {
	h := sha256.Sum256([]byte(id))
	return hex.EncodeToString(h[:])
}

var refPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Parameters are a request's runbook parameters by name. Each value is a JSON
// string, number, boolean or null, or a list of those. They flow from a hub
// to a spoke: a hub user typed them, and nothing in them comes from a spoke.
type Parameters map[string]json.RawMessage

// ReleasedRows are a step's rows, sent only because the person who released
// the result chose to send them. It is the one field of the contract whose
// content is not reviewed field by field: what a query returns is the
// releaser's decision, made on the release screen, with the rows in front of
// them. Make one with ReleaseRows, and only from that decision.
type ReleasedRows struct {
	rows []map[string]any
}

// ReleaseRows wraps the rows the releaser chose to send. A value in a row must
// be a JSON scalar; encoding refuses anything else.
func ReleaseRows(rows []map[string]any) *ReleasedRows {
	return &ReleasedRows{rows: rows}
}

// Rows returns the rows.
func (r ReleasedRows) Rows() []map[string]any { return r.rows }

func (r ReleasedRows) MarshalJSON() ([]byte, error) {
	if r.rows == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(r.rows)
}

func (r *ReleasedRows) UnmarshalJSON(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var rows []map[string]any
	if err := d.Decode(&rows); err != nil {
		return errors.New("rows are a list of objects")
	}
	r.rows = rows
	return nil
}
