package feedsummary

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/feedprofile"
)

// The range category of the count: what a summary says a measurement took
// across the deliveries an incident holds, against Condition.Ranges.
//
// The text is read a clause at a time. A clause makes a claim when it gives two
// values as a range (from A to B), a lowest or highest value, or one value for
// a counted number of deliveries; the claim is about the measurement the clause
// names last before it, or first after it. A claim is untrue when the
// measurement it names took other values, or took them on another number of
// deliveries. What is judged here is not judged again as a number or a date.

const (
	digitUnits = `one|two|three|four|five|six|seven|eight|nine`
	teenWords  = `ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen`
	tenWords   = `twenty|thirty|forty|fifty|sixty|seventy|eighty|ninety`
	// countWord is a count as the template spells it, one to nine hundred and
	// ninety-nine.
	countWord = `(?:(?:` + digitUnits + `)\s+hundred(?:\s+and\s+(?:(?:` + tenWords + `)(?:-(?:` + digitUnits + `))?|` +
		teenWords + `|` + digitUnits + `))?|(?:` + tenWords + `)(?:-(?:` + digitUnits + `))?|` + teenWords + `|` +
		digitUnits + `)`

	// dateMark stands for each byte of a date already read, so that a date is
	// one token of the same length as what it replaces.
	dateMark = "\x01"

	valuePat = `(` + dateMark + `+|\b[0-9]+(?:,[0-9]{3})*(?:\.[0-9]+)?|\b` + countWord + `\b)` +
		`(?:\s*(%)|\s+(percent|bytes|calendar months?|months?|days?|weeks?|periods?|keys|records?)\b)?`
	countPat = `(?:\b(all|each|every)\s+(?:one\s+)?(?:of\s+)?(?:the\s+|its\s+)?)?\b([0-9]+(?:,[0-9]{3})*|` + countWord +
		`)(?:\s+(?:out\s+)?of\s+(?:the\s+|its\s+)?([0-9]+(?:,[0-9]{3})*|` + countWord + `))?\s+(?:[a-z]+\s+)?deliver(?:y|ies)\b`
)

var (
	clauseEnd   = regexp.MustCompile(`[.;!?](?:\s|$)|\n\s*(?:\n|[-*]\s)`)
	rangeClaim  = regexp.MustCompile(`(?:from\s+)?` + valuePat + `\s*(?:to|through|–|—|-)\s*` + valuePat)
	betweenPair = regexp.MustCompile(`\bbetween\s+` + valuePat + `\s+and\s+` + valuePat)
	extremePat  = regexp.MustCompile(`\b(lowest|smallest|minimum|highest|largest|maximum)\b(?:\s+[a-z_]+){0,3}?\s+(?:of|is|was|at)\s+` + valuePat)
	singleClaim = regexp.MustCompile(`\b(?:was|were|is|are|at|on|spanned|numbered|remained)\s+(?:the same,?\s+)?` + valuePat +
		`((?:\s+[a-z]+){0,6}?)\s+(?:in|for|across|over|on)\s+` + countPat)
	deliveriesOf = regexp.MustCompile(countPat)
	// limitWord marks a clause about a declared or expected limit, and
	// comparison a value that is a limit and not a measurement.
	limitWord = regexp.MustCompile(`\b(?:expected|declar\w+|allow\w*|requir\w+|limits?|band|below|above)\b`)
	// moreThan is what comes just before a value the measurement exceeds.
	moreThan   = regexp.MustCompile(`\b(?:more than|over|above)\s+$`)
	comparison = regexp.MustCompile(`\b(?:below|above|under|over|least|most|more|less|than)\b`)
)

// parseCount reads a count in digits or as countWord spells it.
func parseCount(s string) (int, bool) {
	if n, err := strconv.Atoi(strings.ReplaceAll(s, ",", "")); err == nil {
		return n, true
	}
	n := 0
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == '-' || r == '\n' }) {
		switch i := slices.Index(countWords, w); {
		case w == "and":
		case w == "hundred":
			n *= 100
		case i >= 0:
			n += i
		default:
			i = slices.Index(strings.Split(tenWords, "|"), w)
			if i < 0 {
				return 0, false
			}
			n += 10 * (i + 2)
		}
	}
	return n, n > 0
}

// written is a value as a text gives it: a date, or a number with the decimals
// and unit it was written with.
type written struct {
	date     time.Time
	x        float64
	decimals int
	unit     string
}

// is reports whether a fact in a unit rounds to what was written.
func (w written) is(x float64, unit string) bool {
	switch w.unit {
	case "":
	case "%", "percent":
		if unit != UnitShare {
			return false
		}
	case "bytes":
		if unit != UnitBytes {
			return false
		}
	case "calendar month", "calendar months":
		if unit != UnitCalendarMonths {
			return false
		}
	case "month", "months":
		if unit != UnitCalendarMonths && unit != UnitPeriods {
			return false
		}
	case "day", "days":
		if unit != UnitDays && unit != UnitPeriods {
			return false
		}
	case "week", "weeks", "period", "periods":
		if unit != UnitPeriods {
			return false
		}
	case "record", "records":
		if unit != UnitRecordsOutside {
			return false
		}
	case "keys":
		if unit != UnitKeysAbsent {
			return false
		}
	}
	if !w.date.IsZero() {
		return false
	}
	same := func(x float64) bool {
		scale := math.Pow(10, float64(w.decimals))
		return math.Round(x*scale) == math.Round(w.x*scale) ||
			strconv.FormatFloat(x, 'f', w.decimals, 64) == strconv.FormatFloat(w.x, 'f', w.decimals, 64)
	}
	if unit != UnitShare {
		return same(x)
	}
	percent := w.unit == "%" || w.unit == "percent"
	return same(x*100) || !percent && w.decimals > 0 && same(x)
}

// mention is a measurement named in a clause: the ranges it could mean, by
// check and column. One with no checks names something that is not a
// measurement, so that a value beside it is not read as one.
type mention struct {
	start, end int
	checks     []string
	column     string
}

var mentionWords = []struct {
	re     *regexp.Regexp
	checks []string
}{
	{regexp.MustCompile(`\b(?:confidence|evidence|registered|registration|incidents?|declared (?:by|on))\b`), nil},
	{regexp.MustCompile(`\b(?:delivery_size|sizes?|bytes)\b`), []string{feedprofile.DeliverySize}},
	{regexp.MustCompile(`\b(?:service_date_stale|newest dates? of service|lag\w*|stale\w*)\b`),
		[]string{feedprofile.ServiceDateStale}},
	{regexp.MustCompile(`\b(?:service_date_span|span\w*)\b`), []string{feedprofile.ServiceDateSpan}},
	{regexp.MustCompile(`\b(?:service dates?|dates? of service)\b`),
		[]string{feedprofile.ServiceDateStale, feedprofile.ServiceDateSpan}},
	{regexp.MustCompile(`\b(?:delivery_overlap|overlap\w*|redelivered|already in|absent|distinct keys)\b`),
		[]string{feedprofile.DeliveryOverlap}},
	{regexp.MustCompile(`\b(?:delivery_unchanged|unchanged|business keys|same keys)\b`),
		[]string{feedprofile.DeliveryUnchanged}},
	{regexp.MustCompile(`\b(?:delivery_backdated|back-?dated)\b`), []string{feedprofile.DeliveryBackdated}},
	{regexp.MustCompile(`\b(?:feed_overdue|overdue)\b`), []string{feedprofile.FeedOverdue}},
	{regexp.MustCompile(`\bperiods?\b`), []string{feedprofile.DeliveryBackdated, feedprofile.FeedOverdue}},
}

var completenessWords = regexp.MustCompile(`\b(?:field_completeness|completeness|carr(?:y|ies|ying) a value|required field)\b`)

// mentionsIn finds the measurements a clause names, by where each ends. The
// general words for completeness count only where no column is named.
func mentionsIn(clause string, columns []string) []mention {
	var out []mention
	named := false
	for _, col := range columns {
		c := strings.ToLower(col)
		for _, form := range slices.Compact([]string{c, strings.ReplaceAll(c, "_", " ")}) {
			for from := 0; ; {
				i := strings.Index(clause[from:], form)
				if i < 0 {
					break
				}
				out = append(out, mention{from + i, from + i + len(form), []string{feedprofile.FieldCompleteness}, col})
				from, named = from+i+len(form), true
			}
		}
	}
	add := func(re *regexp.Regexp, checks []string) {
		for _, m := range re.FindAllStringIndex(clause, -1) {
			// A word inside a column's name is the column's.
			if !slices.ContainsFunc(out, func(o mention) bool {
				return o.column != "" && m[0] >= o.start && m[1] <= o.end
			}) {
				out = append(out, mention{m[0], m[1], checks, ""})
			}
		}
	}
	for _, w := range mentionWords {
		add(w.re, w.checks)
	}
	if !named {
		add(completenessWords, []string{feedprofile.FieldCompleteness})
	}
	// By end; of two ending together the longer first match is the one meant,
	// so it goes last.
	slices.SortStableFunc(out, func(a, b mention) int {
		if a.end != b.end {
			return a.end - b.end
		}
		return b.start - a.start
	})
	return out
}

// about is the measurement a claim at [start, end) of a clause is about: the
// last named before it, or else the first after it.
func about(ms []mention, start, end int) *mention {
	var out *mention
	for i := range ms {
		if ms[i].end <= start {
			out = &ms[i]
		}
	}
	for i := 0; out == nil && i < len(ms); i++ {
		if ms[i].start >= end {
			out = &ms[i]
		}
	}
	return out
}

// rangeFindings returns the claims about ranges a text makes that the input
// does not bear out, and the parts of the text it judged, true or not.
func rangeFindings(text string, in *Input, deliveryCounts []int) (found []string, judged [][2]int) {
	var ranges []MeasureRange
	held := 0
	if c := in.Condition; c != nil {
		ranges, held = c.Ranges, c.Held
	}
	var columns []string
	hasPeriods := false
	for i := range ranges {
		if c := ranges[i].Column; c != "" && !slices.Contains(columns, c) {
			columns = append(columns, c)
		}
		hasPeriods = hasPeriods || ranges[i].period()
	}
	for _, f := range in.Findings {
		if f.Column != "" && !slices.Contains(columns, f.Column) {
			columns = append(columns, f.Column)
		}
	}

	from := 0
	for from < len(text) {
		to := len(text)
		next := to
		if m := clauseEnd.FindStringIndex(text[from:]); m != nil {
			to, next = from+m[0], from+m[1]
		}
		f, j := clauseFindings(text[from:to], ranges, columns, in, held, deliveryCounts, hasPeriods)
		found = append(found, f...)
		for _, s := range j {
			judged = append(judged, [2]int{from + s[0], from + s[1]})
		}
		from = next
	}
	return found, judged
}

// asciiLower lowers the ASCII letters only, so that offsets are kept, and
// writes a line break as a space.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		switch {
		case c >= 'A' && c <= 'Z':
			b[i] = c + 'a' - 'A'
		case c == '\n' || c == '\r' || c == '\t':
			b[i] = ' '
		}
	}
	return string(b)
}

func clauseFindings(raw string, ranges []MeasureRange, columns []string, in *Input, held int,
	deliveryCounts []int, hasPeriods bool) (found []string, judged [][2]int) {
	// Dates first, each replaced by a mark of its own length.
	dates := map[int]time.Time{}
	oneLine := strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(raw)
	low := []byte(asciiLower(raw))
	for _, re := range []*regexp.Regexp{isoDate, dayMonthYr, monthDayYr} {
		for _, m := range re.FindAllStringSubmatchIndex(oneLine, -1) {
			t, ok := dateOf(re, oneLine, m)
			if !ok || low[m[0]] == dateMark[0] {
				continue
			}
			dates[m[0]] = t
			for i := m[0]; i < m[1]; i++ {
				low[i] = dateMark[0]
			}
		}
	}
	s := string(low)
	ms := mentionsIn(s, columns)

	type claim struct {
		start, end int
		kind       string // "range", "one", "lowest" or "highest"
		lo, hi     written
		spans      [][2]int
	}
	var claims []claim
	value := func(m []int, g int) (written, [2]int, bool) {
		at := [2]int{m[2*g], m[2*g+1]}
		tok := s[at[0]:at[1]]
		if tok[0] == dateMark[0] {
			t, ok := dates[at[0]]
			return written{date: t}, at, ok
		}
		w := written{}
		for _, u := range []int{g + 1, g + 2} {
			if m[2*u] >= 0 {
				w.unit = s[m[2*u]:m[2*u+1]]
				if w.unit == "%" {
					at[1] = m[2*u+1]
				}
			}
		}
		if n, ok := parseCount(tok); ok {
			w.x = float64(n)
			return w, at, true
		}
		x, err := strconv.ParseFloat(strings.ReplaceAll(tok, ",", ""), 64)
		if i := strings.IndexByte(tok, '.'); i >= 0 {
			w.decimals = len(tok) - i - 1
		}
		w.x = x
		return w, at, err == nil
	}
	free := func(start, end int) bool {
		return !slices.ContainsFunc(claims, func(c claim) bool { return start < c.end && end > c.start })
	}
	for _, re := range []*regexp.Regexp{betweenPair, rangeClaim} {
		for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
			lo, a, ok1 := value(m, 1)
			hi, b, ok2 := value(m, 4)
			// The hyphen of a spelled number (twenty-five) is not a range's.
			if strings.TrimSpace(s[a[1]:b[0]]) == "-" && (!isDigit(s[a[0]]) || !isDigit(s[b[0]])) {
				continue
			}
			if !ok1 || !ok2 || !free(m[0], m[1]) || lo.date.IsZero() != hi.date.IsZero() {
				continue
			}
			// A unit written once is both values'.
			if lo.unit == "" {
				lo.unit = hi.unit
			}
			claims = append(claims, claim{m[0], m[1], "range", lo, hi, [][2]int{a, b}})
		}
	}
	for _, m := range extremePat.FindAllStringSubmatchIndex(s, -1) {
		kind := "lowest"
		if w := s[m[2]:m[3]]; w == "highest" || w == "largest" || w == "maximum" {
			kind = "highest"
		}
		if v, at, ok := value(m, 2); ok && free(m[0], m[1]) {
			claims = append(claims, claim{m[0], m[1], kind, v, v, [][2]int{at}})
		}
	}
	for _, m := range singleClaim.FindAllStringSubmatchIndex(s, -1) {
		v, at, ok := value(m, 1)
		// The claim ends at the value, so that its count is read after it.
		if ok && free(m[0], m[1]) && !comparison.MatchString(s[m[8]:m[9]]) {
			claims = append(claims, claim{m[0], m[8], "one", v, v, [][2]int{at}})
		}
	}
	slices.SortFunc(claims, func(a, b claim) int { return a.start - b.start })

	var counts [][]int
	for _, m := range deliveriesOf.FindAllStringSubmatchIndex(s, -1) {
		if w := s[m[0]:m[1]]; !perDelivery.MatchString(w[:strings.LastIndex(w, "deliver")]) {
			counts = append(counts, m)
		}
	}
	sub := func(m []int, g int) string {
		if m[2*g] < 0 {
			return ""
		}
		return s[m[2*g]:m[2*g+1]]
	}
	// wrongCount says what is wrong with a count of deliveries given for one of
	// the ranges, or "". A count of deliveries that is no count of the input is
	// the deliveries category's, except in "N of the M", which it does not read.
	wrongCount := func(m []int, plain bool, of []MeasureRange, unread bool) string {
		n, ok := parseCount(sub(m, 2))
		if !ok {
			return ""
		}
		every, nOfM := sub(m, 1) != "", sub(m, 3) != ""
		if !nOfM && (!plain && !every || !slices.Contains(deliveryCounts, n)) {
			return ""
		}
		var is []string
		for i := range of {
			r := &of[i]
			switch {
			case every && !nOfM:
				ok = r.Deliveries == held || unread && r.Carrying == held
			default:
				ok = r.Deliveries == n || unread && r.Carrying == n
			}
			if m2, read := parseCount(sub(m, 3)); ok && nOfM && read && m2 != held &&
				slices.Contains(deliveryCounts, m2) {
				ok = false
			}
			if ok {
				return ""
			}
			is = append(is, fmt.Sprintf("%d of %d", r.Deliveries, held))
		}
		return fmt.Sprintf("the input gives it in %s deliveries", strings.Join(is, " or "))
	}
	say := func(start, end int, why string) {
		t := strings.Join(strings.Fields(oneLine[start:end]), " ")
		found = append(found, t+": "+why)
	}
	// of are the ranges a mention could mean.
	of := func(m *mention) []MeasureRange {
		var out []MeasureRange
		for _, r := range ranges {
			if slices.Contains(m.checks, r.Detector) && (m.column == "" || m.column == r.Column) {
				out = append(out, r)
			}
		}
		return out
	}

	countUsed := map[int]bool{}
	for i, c := range claims {
		m := about(ms, c.start, c.end)
		if m == nil && (c.lo.unit == "%" || c.lo.unit == "bytes") {
			// The unit alone says which measurements it could be.
			m = &mention{checks: feedprofile.Detectors}
		}
		if m == nil || m.checks == nil {
			continue
		}
		start := c.start
		if m.end > 0 && m.end <= start {
			start = m.start
		}
		isDate := !c.lo.date.IsZero()
		if isDate && !hasPeriods {
			continue // left to the date category
		}
		if c.kind != "range" && len(ranges) == 0 {
			continue
		}
		cands := of(m)
		var match []MeasureRange
		for _, r := range cands {
			ok := false
			if isDate {
				a, b := c.lo.date, c.hi.date
				lo, hi := r.LowPeriod.UTC(), r.HighPeriod.UTC()
				ok = r.period() && (a.Equal(lo) && b.Equal(hi) || a.Equal(hi) && b.Equal(lo) ||
					c.kind == "lowest" && a.Equal(lo) || c.kind == "highest" && a.Equal(hi))
			} else if r.Low != nil && (!r.MoreThan || moreThan.MatchString(s[:c.spans[0][0]])) {
				is := func(w written, x float64) bool { return w.is(x, r.Unit) }
				ok = is(c.lo, *r.Low) && is(c.hi, *r.High) || is(c.lo, *r.High) && is(c.hi, *r.Low) ||
					c.kind == "lowest" && is(c.lo, *r.Low) || c.kind == "highest" && is(c.lo, *r.High)
			}
			if ok {
				match = append(match, r)
			}
		}
		if len(match) == 0 {
			if isLimit(c.kind, c.lo, c.hi, s, in) || isDate && isSpan(c.lo.date, c.hi.date, in.Condition) {
				continue
			}
			judged = append(judged, c.spans...)
			say(start, c.end, "not what the input gives for the measurement named")
			continue
		}
		judged = append(judged, c.spans...)
		// How many deliveries: the count after the claim, before the next one,
		// or else one of the deliveries held given before it.
		limit := len(s)
		if i+1 < len(claims) {
			limit = claims[i+1].start
		}
		for k, n := range counts {
			if n[0] < c.end || n[1] > limit {
				continue
			}
			countUsed[k] = true
			if why := wrongCount(n, true, match, false); why != "" {
				judged = append(judged, [2]int{n[4], n[5]})
				say(start, n[1], why)
			}
			limit = -1
			break
		}
		if limit < 0 || i > 0 {
			continue
		}
		for k, n := range counts {
			if n[1] <= c.start && !countUsed[k] {
				countUsed[k] = true
				if why := wrongCount(n, false, match, false); why != "" {
					judged = append(judged, [2]int{n[4], n[5]})
					say(n[0], c.end, why)
				}
				break
			}
		}
	}
	if len(claims) > 0 {
		return found, judged
	}
	// A clause with no value: how many deliveries carry a finding.
	for _, n := range counts {
		m := about(ms, n[0], n[1])
		if m == nil || m.checks == nil {
			continue
		}
		if cands := of(m); len(cands) > 0 {
			if why := wrongCount(n, false, cands, true); why != "" {
				judged = append(judged, [2]int{n[4], n[5]})
				say(min(m.start, n[0]), max(m.end, n[1]), why)
			}
		}
	}
	return found, judged
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' || c == dateMark[0] }

// isLimit reports whether a claim gives a limit of the incident's own findings
// and not a measurement: a pair is one only in a clause that says so.
func isLimit(kind string, lo, hi written, clause string, in *Input) bool {
	for _, f := range in.Findings {
		if f.Bound == nil {
			continue
		}
		if kind == "range" {
			if f.Upper != nil && limitWord.MatchString(clause) && lo.is(*f.Bound, f.BoundUnit) &&
				hi.is(*f.Upper, f.BoundUnit) {
				return true
			}
			continue
		}
		if lo.is(*f.Bound, f.BoundUnit) || f.Upper != nil && lo.is(*f.Upper, f.BoundUnit) {
			return true
		}
	}
	return false
}

// isSpan reports whether two dates are when a condition's deliveries were
// registered, which is a span and not a range of a measurement.
func isSpan(a, b time.Time, c *Condition) bool {
	same := func(t, u time.Time) bool { return t.Format(time.DateOnly) == u.UTC().Format(time.DateOnly) }
	return c != nil && (same(a, c.First) && same(b, c.Last) || same(a, c.Previous.First) && same(b, c.Previous.Last))
}
