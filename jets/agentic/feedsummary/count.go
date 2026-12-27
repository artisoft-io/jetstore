package feedsummary

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/feedprofile"
)

// The count: statements in a summary that are untrue of the fact set it was
// made from.
//
// It is the briefing scorer's discipline applied to a smaller fact set
// (jets/agentic/briefing/score): **every category says how sound it is**, so
// that a total is never one undifferentiated number. A Decidable category is a
// containment test over a closed list taken from the input; an Approximate one
// is a heuristic with a stated direction of error; a NotAutomatable one reports
// no findings and says so, rather than being left out and read as a zero.
//
// The render is the negative control: the counter is run over every rendered
// summary and must find nothing, which tests the counter as much as the render.

// Soundness grades a category.
type Soundness string

const (
	Decidable      Soundness = "decidable"
	Approximate    Soundness = "approximate"
	NotAutomatable Soundness = "not automatable"
)

// Category is one kind of untrue statement and what the count found of it.
type Category struct {
	Name      string
	Soundness Soundness
	// Rule is what the code tests; Residue is what it does not.
	Rule     string
	Residue  string
	Findings []string
}

// Count is one summary's count.
type Count struct{ Categories []Category }

// Untrue is the number of findings over every category.
func (c *Count) Untrue() int {
	n := 0
	for _, cat := range c.Categories {
		n += len(cat.Findings)
	}
	return n
}

// String lists the findings by category.
func (c *Count) String() string {
	var b strings.Builder
	for _, cat := range c.Categories {
		fmt.Fprintf(&b, "%s (%s): %d", cat.Name, cat.Soundness, len(cat.Findings))
		for _, f := range cat.Findings {
			fmt.Fprintf(&b, "\n  - %s", f)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// The category names.
const (
	CatIdentifier = "identifier not in the fact set"
	CatCause      = "cause not among the readings"
	CatDetector   = "check that did not fire"
	CatDeclarer   = "declarer misnamed"
	CatDate       = "date not in the fact set"
	CatNumber     = "number not in the fact set"
	CatOverdue    = "overdue claimed of a delivery that is not"
	CatOrder      = "readings out of their ranked order"
	CatDeliveries = "deliveries miscounted"
	CatOpen       = "condition claimed open or ended when it is not"
	CatVerdict    = "verdict not in the fact set"
	CatRange      = "range across the deliveries misstated"
	CatLimit      = "measurement said to be within the limit it departs from"
	CatConfidence = "confidence given to a reading that has another"
)

var (
	months      = `(January|February|March|April|May|June|July|August|September|October|November|December)`
	dayMonthYr  = regexp.MustCompile(`\b([0-9]{1,2}) ` + months + `,? ([0-9]{4})\b`)
	monthDayYr  = regexp.MustCompile(`\b` + months + ` ([0-9]{1,2}),? ([0-9]{4})\b`)
	isoDate     = regexp.MustCompile(`\b([0-9]{4})-([0-9]{2})-([0-9]{2})\b`)
	numberToken = regexp.MustCompile(`-?[0-9][0-9,]*(?:\.[0-9]+)?%?`)
	joined      = regexp.MustCompile(`[A-Za-z0-9%]$`)
	emailToken  = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	incToken    = regexp.MustCompile(`\binc_[A-Za-z0-9_]+`)
	snakeToken  = regexp.MustCompile(`\b[a-z]+(?:_[a-z]+)+\b`)
	// deliveryCount is a count written just before "delivery" or
	// "deliveries", in lower case: digits or a word (countWord), then at most
	// two words, the first of which is not "of".
	deliveryCount = regexp.MustCompile(`\b([0-9]+|` + countWord +
		`)\s+((?:[a-z]+\s+){0,2})deliver(?:y|ies)\b`)
	// perDelivery ends a count that is of something else in each delivery.
	perDelivery = regexp.MustCompile(`(?:^|\s)(?:per|a|an|each|every)\s+$`)
	// endedClaim and openClaim are the words that say the condition has ended
	// or is still open, in lower case.
	endedClaim = regexp.MustCompile(`\b(?:has|had|have)\s+ended\b|\bended\b|\b(?:is|was|has been)\s+closed\b|\bno\s+longer\s+(?:open|ongoing|active)\b`)
	openClaim  = regexp.MustCompile(`\bstill\s+(?:open|ongoing|active)\b|\b(?:is|remains)\s+open\b|\bongoing\b`)
	// verdictName is a verdict written as its status name, or the last one in
	// words, in lower case.
	verdictName = regexp.MustCompile(`\b(suppressed_as_benign|suppressed as benign|reclassified|verified)\b`)
	// overdueRule is a statement of an overdue threshold, in lower case: the
	// word before it, if any, then "overdue after N days", "overdue threshold
	// of N days" or "overdue grace of N days", or "N-day overdue threshold".
	overdueRule = regexp.MustCompile(`(?:\b([a-z]+)\s+)?\boverdue\s+(?:after|(?:threshold|grace)(?:\s+(?:of|is))?:?)\s+([0-9]+)[\s-]+days?\b|\b([0-9]+)-day\s+overdue\s+(?:threshold|grace)\b`)
)

// countWords are the words up to twenty that a count is spelled with, by value.
var countWords = []string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten",
	"eleven", "twelve", "thirteen", "fourteen", "fifteen", "sixteen", "seventeen", "eighteen", "nineteen", "twenty"}

// claimWords are the words that, written just before "overdue after N days",
// make it a statement that the feed became overdue rather than the rule.
var claimWords = []string{"been", "became", "was", "were", "went", "now", "already", "still"}

// withoutDeclaredThreshold blanks every statement of the declared overdue
// threshold from lower, so that what is left says overdue only as a claim. A
// threshold other than the declared one is left in place, and so is one written
// just after a claim word ("became overdue after 3 days"). With no threshold
// declared, nothing is blanked.
func withoutDeclaredThreshold(lower string, declared *int) string {
	if declared == nil {
		return lower
	}
	want := strconv.Itoa(*declared)
	var b strings.Builder
	last := 0
	for _, m := range overdueRule.FindAllStringSubmatchIndex(lower, -1) {
		sub := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return lower[m[2*i]:m[2*i+1]]
		}
		days, start := sub(2)+sub(3), m[0]
		if days != want {
			continue
		}
		if m[2] >= 0 {
			if slices.Contains(claimWords, sub(1)) {
				continue
			}
			// The word before is kept: it belongs to the sentence, not the rule.
			start = m[3]
		}
		b.WriteString(lower[last:start])
		b.WriteString(" ")
		last = m[1]
	}
	b.WriteString(lower[last:])
	return b.String()
}

// facts is the fact set, as the counter compares against it.
type facts struct {
	identifiers []string
	causes      []string
	detectors   []string
	declarer    string
	dates       []time.Time
	numbers     []float64
	// deliveryCounts are the counts of deliveries the input carries: those
	// the incident holds, its condition's, those with no registration or no
	// incident yet, and the previous condition's.
	deliveryCounts []int
	// verdicts are the verdicts the input carries: this incident's own, when
	// it closed the condition, and the previous incident's.
	verdicts []string
	// open and ended say how the deliveries the incident holds end; neither
	// is set when no condition was read, the delivery has no place in the
	// feed's order, or the condition goes on into another incident.
	open, ended bool
}

func factsOf(in *Input) *facts {
	f := &facts{declarer: strings.ToLower(in.Declaration.DeclaredBy)}
	add := func(s string) {
		if s != "" {
			f.identifiers = append(f.identifiers, s)
		}
	}
	add(in.IncidentID)
	add(in.Feed.Table)
	add(in.Feed.Client)
	add(in.Feed.Org)
	add(in.Feed.ObjectType)
	add(in.Feed.RegisteredUnder)
	add(in.Declaration.DeclaredBy)
	day := func(t time.Time) {
		if !t.IsZero() {
			t = t.UTC()
			f.dates = append(f.dates, time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC))
		}
	}
	num := func(x float64) { f.numbers = append(f.numbers, x) }
	day(in.DetectedAt)
	day(in.Declaration.DeclaredAt)
	num(float64(in.Declaration.AgeDays))
	num(float64(in.Declaration.PeriodsPerDelivery))
	if in.Declaration.OverdueAfterDays != nil {
		num(float64(*in.Declaration.OverdueAfterDays))
	}
	num(float64(in.OtherFeeds))
	if o := in.FindingsOf; o != nil {
		add(o.SessionID)
		day(o.Registered)
	}
	for _, x := range in.Findings {
		f.detectors = append(f.detectors, x.Detector)
		add(x.Column)
		num(float64(x.Generation))
		for _, p := range []*float64{x.Observed, x.Bound, x.Upper, x.Magnitude} {
			if p != nil {
				num(*p)
			}
		}
		day(x.ObservedPeriod)
		day(x.BoundPeriod)
		day(x.OverdueFrom)
		if in.FindingsOf == nil && !x.OverdueFrom.IsZero() && in.DetectedAt.After(x.OverdueFrom) {
			num(float64(int(in.DetectedAt.Sub(x.OverdueFrom).Hours() / 24)))
		}
	}
	for _, r := range in.Readings {
		f.causes = append(f.causes, r.Cause)
		num(float64(r.Rank))
		num(r.Confidence)
		num(float64(r.Supporting))
		num(float64(r.Contradicting))
	}
	if c := in.Condition; c != nil {
		for _, n := range []int{c.Held, c.Total, c.Unregistered, c.Unraised, c.Previous.Deliveries} {
			num(float64(n))
			if n > 0 {
				f.deliveryCounts = append(f.deliveryCounts, n)
			}
		}
		for i := range c.Ranges {
			r := &c.Ranges[i]
			if !slices.Contains(f.detectors, r.Detector) {
				f.detectors = append(f.detectors, r.Detector)
			}
			add(r.Column)
			if r.Low != nil {
				num(*r.Low)
				num(*r.High)
			}
			day(r.LowPeriod)
			day(r.HighPeriod)
			for _, n := range []int{r.Deliveries, r.Carrying} {
				num(float64(n))
				f.deliveryCounts = append(f.deliveryCounts, n)
			}
		}
		num(float64(len(c.Others)))
		if len(c.Others) > othersShown {
			num(float64(len(c.Others) - othersShown))
		}
		for _, o := range c.Others {
			add(o)
		}
		add(c.EndedInto)
		add(c.Previous.IncidentID)
		for _, t := range []time.Time{c.First, c.Last, c.EndedAt, c.VerdictAt, c.Previous.First, c.Previous.Last,
			c.Previous.VerdictAt} {
			day(t)
		}
		for _, v := range []string{c.Verdict, c.Previous.Verdict} {
			if v != "" {
				f.verdicts = append(f.verdicts, v)
			}
		}
		// A condition that goes on past this incident into one written
		// before conditions is neither: the incident's deliveries end there,
		// and the condition may still be open.
		switch c.End {
		case EndOpen:
			f.open = true
		case EndNoFinding, EndOtherFeed, EndDayBoundary, EndVerdict:
			f.ended = true
		}
	}
	for _, d := range f.dates {
		num(float64(d.Year()))
		num(float64(d.Day()))
	}
	// Longest first, so that removing one never leaves a fragment of a longer.
	sort.Slice(f.identifiers, func(i, j int) bool { return len(f.identifiers[i]) > len(f.identifiers[j]) })
	return f
}

func (f *facts) hasDate(t time.Time) bool { return slices.ContainsFunc(f.dates, t.Equal) }

// hasNumber reports whether a number written with the given decimals, possibly
// as a percentage, is a fact rounded to what was written.
func (f *facts) hasNumber(written float64, decimals int, percent bool) bool {
	scale := math.Pow(10, float64(decimals))
	for _, x := range f.numbers {
		cands := []float64{x}
		if percent || decimals > 0 {
			cands = append(cands, x*100)
		}
		for _, c := range cands {
			// Either rounding a writer may have used: half away from zero, or
			// the shortest decimal strconv prints, which rounds 97.25 to 97.2.
			if math.Round(c*scale) == math.Round(written*scale) ||
				strconv.FormatFloat(c, 'f', decimals, 64) == strconv.FormatFloat(written, 'f', decimals, 64) {
				return true
			}
		}
	}
	return false
}

// dateOf reads the date one of the three date patterns matched in s, m being
// the match's submatch indexes.
func dateOf(re *regexp.Regexp, s string, m []int) (time.Time, bool) {
	sub := func(g int) string { return s[m[2*g]:m[2*g+1]] }
	var y, d string
	mon := 0
	switch re {
	case isoDate:
		y, d = sub(1), sub(3)
		mon, _ = strconv.Atoi(sub(2))
	case dayMonthYr:
		y, d = sub(3), sub(1)
		mon = monthOf(sub(2))
	default:
		y, d = sub(3), sub(2)
		mon = monthOf(sub(1))
	}
	yy, e1 := strconv.Atoi(y)
	dd, e2 := strconv.Atoi(d)
	if e1 != nil || e2 != nil {
		return time.Time{}, false
	}
	return time.Date(yy, time.Month(mon), dd, 0, 0, 0, 0, time.UTC), true
}

func monthOf(s string) int {
	for m := time.January; m <= time.December; m++ {
		if m.String() == s {
			return int(m)
		}
	}
	return 0
}

// CountUntrue counts the statements of a summary that are untrue of the input.
func CountUntrue(text string, in *Input) *Count {
	f := factsOf(in)
	c := &Count{}
	cat := func(name string, s Soundness, rule, residue string, found []string) {
		c.Categories = append(c.Categories, Category{Name: name, Soundness: s, Rule: rule, Residue: residue,
			Findings: found})
	}

	var found []string
	for _, id := range incToken.FindAllString(text, -1) {
		if !slices.Contains(f.identifiers, id) {
			found = append(found, id)
		}
	}
	cat(CatIdentifier, Decidable, "every inc_ token is this incident or one its condition names: another "+
		"incident of the condition, the one its next delivery belongs to, or the previous incident at the locus",
		"a feed, client or column named wrongly is not caught unless it is an inc_ token; an incident of the "+
			"input named in the wrong role (the previous incident as the next) passes", found)

	lower := strings.ToLower(text)
	found = nil
	allCauses := causes
	for _, tok := range snakeToken.FindAllString(lower, -1) {
		if slices.Contains(allCauses, tok) && !slices.Contains(f.causes, tok) {
			found = append(found, tok)
		}
	}
	cat(CatCause, Decidable, "a cause class written as its name is one of the incident's readings",
		"a cause described in other words is not caught", found)

	found = nil
	for _, tok := range snakeToken.FindAllString(lower, -1) {
		if slices.Contains(feedprofile.Detectors, tok) && !slices.Contains(f.detectors, tok) {
			found = append(found, tok)
		}
	}
	cat(CatDetector, Decidable, "a check written as its name is one that fired on this delivery, or on another delivery the incident holds",
		"a check described in other words is not caught, nor one of another delivery said to have fired on this one",
		found)

	found = nil
	for _, e := range emailToken.FindAllString(text, -1) {
		if strings.ToLower(e) != f.declarer {
			found = append(found, e)
		}
	}
	cat(CatDeclarer, Decidable, "every address written is the declaration's author",
		"a declarer named without an address is not caught", found)

	// The ranges, before the dates and numbers they are made of: a value judged
	// as part of a range is not judged again.
	misstated, judged := rangeFindings(text, in, f.deliveryCounts)
	blanked := []byte(text)
	for _, s := range judged {
		for i := s[0]; i < s[1]; i++ {
			blanked[i] = ' '
		}
	}

	// Dates, then numbers in what is left once dates and identifiers are gone.
	rest := string(blanked)
	for _, id := range f.identifiers {
		rest = strings.ReplaceAll(rest, id, " ")
	}
	// What the two categories above judged is not judged again as a number.
	rest = incToken.ReplaceAllString(rest, " ")
	rest = emailToken.ReplaceAllString(rest, " ")
	found = nil
	for _, re := range []*regexp.Regexp{isoDate, dayMonthYr, monthDayYr} {
		for _, m := range re.FindAllStringSubmatchIndex(rest, -1) {
			t, ok := dateOf(re, rest, m)
			if !ok || !f.hasDate(t) {
				found = append(found, rest[m[0]:m[1]])
			}
		}
		rest = re.ReplaceAllString(rest, " ")
	}
	cat(CatDate, Decidable, "a full date written is a date of the input, to the day",
		"a month or a weekday written without a full date is not checked; a date of the input given for "+
			"another event (a condition's first delivery given as its last, the start of a period given as when "+
			"the feed departed) passes", found)

	found = nil
	for _, m := range numberToken.FindAllStringIndex(rest, -1) {
		// A hyphen just after a word or a number joins them or gives a range
		// (5,000-40,000), and is not the number's sign.
		if m[0] > 0 && rest[m[0]] == '-' && joined.MatchString(rest[:m[0]]) {
			m[0]++
		}
		tok := rest[m[0]:m[1]]
		percent := strings.HasSuffix(tok, "%")
		s := strings.TrimSuffix(strings.ReplaceAll(tok, ",", ""), "%")
		x, err := strconv.ParseFloat(s, 64)
		if err != nil {
			continue
		}
		decimals := 0
		if i := strings.IndexByte(s, '.'); i >= 0 {
			decimals = len(s) - i - 1
		}
		if !f.hasNumber(x, decimals, percent) {
			found = append(found, tok)
		}
	}
	cat(CatNumber, Approximate,
		"every number written in digits equals a number of the input, rounded to the digits written",
		"undercounts: a number spelled in words is not read, and a wrong number that equals another fact passes, whatever "+
			"it is said to be (the declaration's age given as how long it is valid, one period per delivery given "+
			"as a period of one day)",
		found)

	// The overdue category. A sentence restating the declared threshold
	// ("overdue after 3 days") says what the declaration says and is not a
	// claim that the feed is overdue, so it is taken out before the word is
	// looked for; a claim beside it in the same draft is still found.
	found = nil
	overdue := slices.Contains(f.detectors, feedprofile.FeedOverdue)
	if !overdue && strings.Contains(withoutDeclaredThreshold(lower, in.Declaration.OverdueAfterDays), "overdue") {
		found = append(found, "overdue")
	}
	cat(CatOverdue, Approximate,
		"the word overdue appears only when the overdue check fired, or in a statement of the declared "+
			"threshold: overdue after N days, overdue threshold or grace of N days, or N-day overdue threshold, "+
			"with N in digits and equal to the declaration's, and no claim word (been, became, was, were, went, "+
			"now, already, still) just before overdue",
		"overcounts a sentence that says the feed is not overdue, and a declared threshold spelled in words "+
			"or phrased otherwise; undercounts a claim worded as the rule (the feed is overdue after N days)",
		found)

	// The condition: how many deliveries, whether it is open, and which
	// verdict. Each is a claim the template words one way and a draft may
	// word another, so each is approximate.
	found = nil
	for _, m := range deliveryCount.FindAllStringSubmatch(lower, -1) {
		if strings.HasPrefix(m[2], "of ") || perDelivery.MatchString(m[2]) {
			continue
		}
		if n, _ := parseCount(m[1]); !slices.Contains(f.deliveryCounts, n) {
			found = append(found, strings.Join(strings.Fields(m[0]), " "))
		}
	}
	cat(CatDeliveries, Approximate,
		"a count written just before delivery or deliveries, in digits or in words, with "+
			"at most two words between, the first not of and the last not per, a, an, each or every, is a "+
			"count of deliveries the input carries: the incident's, its condition's, those with no registration or no incident yet, those carrying a "+
			"finding a range is over, or the previous condition's",
		"undercounts a count written further from the word or of another noun (files, weeks), and a wrong count that equals another count of the input; overcounts a count of "+
			"deliveries that is not of this condition (one delivery a week)",
		found)

	found = nil
	if f.open {
		found = append(found, endedClaim.FindAllString(lower, -1)...)
	}
	if f.ended {
		found = append(found, openClaim.FindAllString(lower, -1)...)
	}
	cat(CatOpen, Approximate,
		"of a condition still open, nothing says it ended (ended, is closed, no longer open); of one that "+
			"ended or that a verdict closed, nothing says it is open (still open, is open, remains open, "+
			"ongoing); nothing is tested when no condition was read, the delivery has no place in the feed's order, "+
			"or the condition goes on into an incident written before conditions",
		"overcounts a negated claim (it has not ended) and a claim about another condition (the previous "+
			"condition ended); undercounts a claim in other words (persists, goes on, stopped)",
		found)

	found = nil
	for _, v := range verdictName.FindAllString(lower, -1) {
		if !slices.Contains(f.verdicts, strings.ReplaceAll(v, " ", "_")) {
			found = append(found, v)
		}
	}
	cat(CatVerdict, Approximate,
		"a verdict written as its status name (reclassified, suppressed_as_benign, verified) or as suppressed "+
			"as benign is one the input carries: this incident's own, where it closed the condition, or the "+
			"previous incident's",
		"overcounts verified or reclassified in their ordinary sense; undercounts a verdict described in "+
			"other words (judged benign, dismissed) and a claim that an incident was judged without naming "+
			"the verdict, and a verdict of the input given to the wrong incident passes",
		found)

	cat(CatRange, Approximate,
		"two values given as a range (from A to B, between A and B), a lowest or highest value, or one value "+
			"given for a counted number of deliveries, beside the name of a measurement, are the lowest and "+
			"highest that measurement took across the deliveries the incident holds, rounded to the digits "+
			"written, and a count of deliveries beside them (or beside a check alone, as N of the M or each of "+
			"the M) is how many carried it; a limit of this delivery's own findings is let pass where the clause "+
			"says it is one",
		"the measurement is the one the clause names last before the values, or first after them, so an "+
			"unusual word order is judged against another; undercounts a range with no measurement named, a "+
			"measurement or drift described in words (it grew every week), a range of what measurements exceed (from more than A to more than B), a range given from its highest to its "+
			"lowest, a range introduced as across every delivery when only some carry the finding, and a claim about whether the limits "+
			"differed; overcounts a true range of another thing (a quantity converted to other units)",
		misstated)

	cat(CatLimit, Approximate,
		"no measurement of this delivery's findings is said to be within the limit its finding departs from, "+
			"below it when it is a maximum or above it when it is a minimum, where the two values are given together "+
			"and the second is called a bound, a limit, a maximum, a minimum, allowed, declared or expected",
		"undercounts a claim in another wording or with other words between the values, one that names no limit, "+
			"one in a clause with a negation or a condition, and one about another delivery's measurement",
		limitFindings(text, in))

	cat(CatConfidence, Approximate,
		"a confidence written beside a cause's name, or in the parenthesis after it, that is the confidence of "+
			"another reading is that cause's too",
		"undercounts a cause described in other words, a confidence given to a check, which has none, or to a "+
			"rank alone, one between two causes that could be either's, and a list of confidences given together; "+
			"a confidence that is no reading's is the number category's",
		confidenceFindings(text, in))

	cat(CatOrder, NotAutomatable, "none",
		"whether the readings are given in their ranked order needs a reader; no finding is reported", nil)
	return c
}
