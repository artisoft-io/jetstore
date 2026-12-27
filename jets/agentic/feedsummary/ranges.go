package feedsummary

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/feedprofile"
	"github.com/artisoft-io/jetstore/jets/agentic/observe"
	"github.com/artisoft-io/jetstore/jets/agentic/triage"
)

// MeasureRange is what one measurement took across the deliveries an incident
// holds: its lowest and highest value over the deliveries whose finding carries
// it. It is made from the findings already stored on those deliveries, so a
// delivery with no finding of the check contributes nothing, and is counted as
// not carrying one: a check stores only what fired.
//
// One check has more than one range when it measured in more than one unit (a
// lag in days on some deliveries, in calendar months on others), since the two
// cannot be compared, or gave what its measurement exceeds on some and the
// measurement on others, and completeness has one per required field.
type MeasureRange struct {
	// Detector and Column name the measurement, as on Finding.
	Detector string
	Column   string
	// Low and High are the lowest and highest quantity observed, in Unit; nil
	// when the range is of a period, or of no quantity.
	Low, High *float64
	Unit      string
	// MoreThan reports that Low and High are what the measurements exceed, as
	// on Finding.
	MoreThan bool
	// LowPeriod and HighPeriod are the earliest and latest start of a period
	// observed; zero otherwise.
	LowPeriod, HighPeriod time.Time
	// Equal counts deliveries whose key set equals their predecessor's, which
	// is a finding with no quantity; Unread counts those whose finding's
	// measurement could not be read back.
	Equal  bool
	Unread bool
	// Deliveries is how many deliveries this range is over, and Carrying how
	// many carry a finding of the check (and column) in any unit, read or not.
	Deliveries int
	Carrying   int
	// LimitsDiffer reports that the limits the quantities were judged against
	// are not the same on every one of the deliveries, as when an expected
	// size follows the feed's recent deliveries.
	LimitsDiffer bool
}

// period reports whether the range is of the start of a period.
func (r *MeasureRange) period() bool { return !r.LowPeriod.IsZero() }

func (r *MeasureRange) validate(held int) error {
	if !slices.Contains(feedprofile.Detectors, r.Detector) {
		return fmt.Errorf("the detector of a range, %q, is not a feed detector", r.Detector)
	}
	if !slices.Contains(units, r.Unit) {
		return fmt.Errorf("the unit of a range of %s is not in the vocabulary", r.Detector)
	}
	if (r.Column != "") != (r.Detector == feedprofile.FieldCompleteness) {
		return fmt.Errorf("a column is carried by a completeness range and by nothing else")
	}
	kinds := 0
	for _, k := range []bool{r.Low != nil && r.High != nil, r.period() && !r.HighPeriod.IsZero(), r.Equal, r.Unread} {
		if k {
			kinds++
		}
	}
	if kinds != 1 {
		return fmt.Errorf("a range of %s is of %d kinds, not one", r.Detector, kinds)
	}
	if r.Low != nil && *r.Low > *r.High || r.LowPeriod.After(r.HighPeriod) {
		return fmt.Errorf("a range of %s runs backwards", r.Detector)
	}
	if r.Deliveries < 1 || r.Deliveries > r.Carrying || r.Carrying > held {
		return fmt.Errorf("a range of %s is over %d of %d deliveries carrying it, of %d held", r.Detector,
			r.Deliveries, r.Carrying, held)
	}
	return nil
}

// heldFindingsSQL reads the measurements of findings by their identifiers: the
// observed value, its limits and the magnitude, and not the prose basis.
const heldFindingsSQL = `SELECT anomaly_id, anomaly_session_id, anomaly_signal_type, anomaly_observed_value,
       anomaly_expected_min, anomaly_expected_max, anomaly_deviation_magnitude, anomaly_detector_ref
  FROM jetsapi.anomaly WHERE anomaly_id = ANY($1) ORDER BY anomaly_id`

// readHeldFindings reads the findings of the deliveries an incident holds. The
// identifiers are the condition's own, so which deliveries and which findings
// count is feedcondition's reading and not another one.
func readHeldFindings(ctx context.Context, db observe.DB, held []triage.ConditionMember) ([]observe.Anomaly, error) {
	var ids []string
	for i := range held {
		ids = append(ids, held[i].Anomalies...)
	}
	rows, err := db.Query(ctx, heldFindingsSQL, ids)
	if err != nil {
		return nil, fmt.Errorf("while reading the findings of a condition's deliveries: %w", err)
	}
	defer rows.Close()
	var out []observe.Anomaly
	for rows.Next() {
		var a observe.Anomaly
		if err := rows.Scan(&a.AnomalyId, &a.SessionId, &a.SignalType, &a.ObservedValue, &a.ExpectedMin,
			&a.ExpectedMax, &a.DeviationMagnitude, &a.DetectorRef); err != nil {
			return nil, fmt.Errorf("while scanning a finding of a condition's delivery: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// rangesOf reduces the findings of several deliveries to the range of each
// measurement. Each finding is parsed as the incident's own is (parseFinding),
// so a range and the finding beside it are read one way. The result is bounded
// by the checks, the units and the required fields, never by the deliveries.
func rangesOf(findings []observe.Anomaly, required []string) []MeasureRange {
	type check struct{ detector, column string }
	type key struct {
		check
		kind, unit string
	}
	type limits struct {
		bound, upper float64
		isMin        bool
	}
	type group struct {
		r        MeasureRange
		sessions map[string]bool
		limits   map[limits]bool
	}
	groups := map[key]*group{}
	carrying := map[check]map[string]bool{}
	read := map[check]map[string]bool{}
	mark := func(m map[check]map[string]bool, c check, session string) {
		if m[c] == nil {
			m[c] = map[string]bool{}
		}
		m[c][session] = true
	}
	at := func(k key, session string) *group {
		g := groups[k]
		if g == nil {
			g = &group{r: MeasureRange{Detector: k.detector, Column: k.column, Unit: k.unit},
				sessions: map[string]bool{}, limits: map[limits]bool{}}
			groups[k] = g
		}
		g.sessions[session] = true
		return g
	}
	for _, a := range findings {
		f, ok := parseFinding(a, required)
		if !ok {
			continue
		}
		c := check{f.Detector, f.Column}
		mark(carrying, c, a.SessionId)
		if f.Observed != nil {
			mark(read, c, a.SessionId)
			kind := "quantity"
			if f.ObservedMoreThan {
				kind = "more than"
			}
			g := at(key{c, kind, f.ObservedUnit}, a.SessionId)
			g.r.MoreThan = f.ObservedMoreThan
			x := *f.Observed
			if g.r.Low == nil || x < *g.r.Low {
				g.r.Low = &x
			}
			if g.r.High == nil || x > *g.r.High {
				g.r.High = &x
			}
			if f.Bound != nil {
				l := limits{bound: *f.Bound, isMin: f.BoundIsMin, upper: math.Inf(1)}
				if f.Upper != nil {
					l.upper = *f.Upper
				}
				g.limits[l] = true
			}
		}
		if t := f.ObservedPeriod; !t.IsZero() {
			mark(read, c, a.SessionId)
			g := at(key{c, "period", ""}, a.SessionId)
			if g.r.LowPeriod.IsZero() || t.Before(g.r.LowPeriod) {
				g.r.LowPeriod = t
			}
			if t.After(g.r.HighPeriod) {
				g.r.HighPeriod = t
			}
		}
		if f.Equal {
			mark(read, c, a.SessionId)
			at(key{c, "equal", ""}, a.SessionId).r.Equal = true
		}
	}
	for c, sessions := range carrying {
		for s := range sessions {
			if !read[c][s] {
				at(key{c, "unread", ""}, s).r.Unread = true
			}
		}
	}
	out := make([]MeasureRange, 0, len(groups))
	for k, g := range groups {
		g.r.Deliveries, g.r.Carrying = len(g.sessions), len(carrying[k.check])
		g.r.LimitsDiffer = len(g.limits) > 1
		out = append(out, g.r)
	}
	least := func(r *MeasureRange) int {
		if r.MoreThan {
			return 1
		}
		return 0
	}
	rank := func(r *MeasureRange) int {
		switch {
		case r.period():
			return 0
		case r.Unread:
			return len(units) + 1
		}
		return 1 + slices.Index(units, r.Unit)
	}
	slices.SortFunc(out, func(a, b MeasureRange) int {
		return cmp.Or(cmp.Compare(detectorOrder(a.Detector), detectorOrder(b.Detector)),
			cmp.Compare(a.Column, b.Column), cmp.Compare(rank(&a), rank(&b)),
			cmp.Compare(least(&a), least(&b)))
	})
	return out
}

// rangeNode is one range as the template reads it. Same is set when the lowest
// and highest value are written alike, so that a range is never given from a
// figure to itself; two shares that differ below the decimal the summary
// writes read as one figure.
func rangeNode(r *MeasureRange, held int, periodWord string) map[string]any {
	n := map[string]any{"Detector": r.Detector, "Deliveries": r.Deliveries, "Of_Deliveries": held}
	if r.Column != "" {
		n["Column"] = r.Column
	}
	flag(n, "Every_Delivery", r.Deliveries == held)
	flag(n, "Limits_Differ", r.LimitsDiffer)
	switch {
	case r.Unread:
		n["Measured"] = "unread"
	case r.Equal:
		n["Measured"] = "equal"
	case r.period():
		n["Measured"] = "period"
		setDate(n, "Low_Period", r.LowPeriod)
		setDate(n, "High_Period", r.HighPeriod)
		flag(n, "Same", n["Low_Period"] == n["High_Period"])
	default:
		n["Measured"] = "quantity"
		n["Unit"] = r.Unit
		flag(n, "More_Than", r.MoreThan)
		if r.Unit == UnitPeriods {
			n["Low"], n["High"] = int(math.Round(*r.Low)), int(math.Round(*r.High))
			if periodWord != "" {
				n["Period_Word"] = periodWord
			}
			flag(n, "Same", n["Low"] == n["High"])
			break
		}
		n["Low_Text"], n["High_Text"] = formatIn(*r.Low, r.Unit), formatIn(*r.High, r.Unit)
		flag(n, "Same", n["Low_Text"] == n["High_Text"])
	}
	return n
}
