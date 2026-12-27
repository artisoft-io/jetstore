package feedsummary

import (
	"strconv"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/agentic/feedprofile"
	"github.com/artisoft-io/jetstore/jets/agentic/observe"
	"github.com/artisoft-io/jetstore/jets/agentic/triage"
)

func sp(s string) *string { return &s }

// found is one stored finding of a delivery.
func found(session, detector, observed string, min, max *string, magnitude *float64) observe.Anomaly {
	return observe.Anomaly{AnomalyId: detector + "/feed/" + session, SessionId: session, DetectorRef: detector + "@1",
		SignalType: observe.SignalVolume, ObservedValue: observed, ExpectedMin: min, ExpectedMax: max,
		DeviationMagnitude: magnitude}
}

func present(session, column, observed string) observe.Anomaly {
	a := found(session, feedprofile.FieldCompleteness, observed, sp("0.9500"), nil, nil)
	a.AnomalyId += "/" + column
	a.SignalType = observe.SignalRuleBreach
	return a
}

// severalDeliveries is the departure of departs, held by an incident standing
// for n deliveries with the findings given.
func severalDeliveries(t *testing.T, n int, findings ...observe.Anomaly) (*Input, string) {
	t.Helper()
	in := departs()
	in.Condition.Held, in.Condition.Total = n, n
	in.Condition.Ranges = rangesOf(findings, []string{"paid_amount", "member_id"})
	s, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	if c := CountUntrue(s.Text, in); c.Untrue() != 0 {
		t.Errorf("the counter finds untrue statements in the render:\n%s\n%s", c, s.Text)
	}
	return in, strings.Join(strings.Fields(s.Text), " ")
}

// Each measurement's range is over the deliveries that carry it, in the units
// and formats the findings are given in, and says so when all measured alike,
// when a finding is on some deliveries only, and when the limits moved.
func TestTheRangesAcrossACondition(t *testing.T) {
	_, flat := severalDeliveries(t, 3,
		found("1", feedprofile.DeliverySize, "1200", sp("40000"), sp("90000"), nil),
		found("2", feedprofile.DeliverySize, "1900", sp("30000"), sp("80000"), nil),
		found("3", feedprofile.DeliverySize, "1500", sp("40000"), sp("90000"), nil),
		present("1", "paid_amount", "0.1230"), present("2", "paid_amount", "0.1230"), present("3", "paid_amount", "0.1230"),
		present("2", "member_id", "0.4000"), present("3", "member_id", "0.5551"),
		found("1", feedprofile.DeliveryUnchanged, "equal", nil, nil, nil),
	)
	wantSaid(t, flat,
		"Across the three deliveries this incident stands for, from the findings each carries: "+
			"the size ranged from 1,200 to 1,900 bytes in each of the three deliveries, judged against limits that differ between them; "+
			"the share of rows carrying a value in the required field member_id ranged from 40.0% to 55.5% in two of the three deliveries; "+
			"the share of rows carrying a value in the required field paid_amount was 12.3% in each of the three deliveries; "+
			"the business keys were exactly those of the previous delivery in one of the three deliveries. "+
			"A delivery not counted for a check or a field, in any unit, carries no such finding: it was judged within the declaration, or not judged.",
		"The findings above are those of the delivery the incident is written on, followed by the range each "+
			"measurement took across the deliveries it stands for; each other delivery's are on its own session.")
	if n := strings.Count(flat, "limits that differ"); n != 1 {
		t.Errorf("%d ranges say their limits differ, want the size alone:\n%s", n, flat)
	}

	_, flat = severalDeliveries(t, 5,
		found("1", feedprofile.DeliveryBackdated, "2026-04-06", sp("2026-04-20"), nil, f64(2)),
		found("2", feedprofile.DeliveryBackdated, "2026-04-06", sp("2026-04-27"), nil, f64(3)),
		found("1", feedprofile.ServiceDateStale, "90 days", nil, sp("45 days"), nil),
		found("2", feedprofile.ServiceDateStale, "97 days", nil, sp("45 days"), nil),
		found("3", feedprofile.ServiceDateStale, "4 calendar months", nil, sp("45 days"), nil),
		found("4", feedprofile.ServiceDateStale, "more than 120 days", nil, sp("45 days"), nil),
		found("5", feedprofile.ServiceDateStale, "about 120 days", nil, sp("45 days"), nil),
		found("1", feedprofile.ServiceDateSpan, "400 days", nil, sp("62 days"), nil),
		found("2", feedprofile.ServiceDateSpan, "0.1000", nil, sp("0.0500"), nil),
		found("3", feedprofile.ServiceDateSpan, "0.2500", nil, sp("0.0500"), nil),
		found("4", feedprofile.DeliveryOverlap, "12 keys absent", nil, sp("0 keys absent"), nil),
		found("5", feedprofile.DeliveryOverlap, "1500 keys absent", nil, sp("0 keys absent"), nil),
	)
	wantSaid(t, flat,
		"the period delivered started on 6 April 2026 in two of the five deliveries;",
		"the period delivered ranged from two to three weeks behind the latest already delivered in two of the five deliveries;",
		"the newest date of service ranged from 90 to 97 days behind the arrival in two of the five deliveries;",
		"the newest date of service was 4 calendar months behind the arrival in one of the five deliveries;",
		"the newest date of service was more than 120 days behind the arrival in one of the five deliveries;",
		"the service_date_stale check fired, and what it measured could not be read back as a number, in one of the five deliveries;",
		"the dates of service spanned 400 days in one of the five deliveries;",
		"the share of dated rows outside the declared span ranged from 10.0% to 25.0% in two of the five deliveries;",
		"the previous delivery's distinct keys absent from the delivery ranged from 12 to 1,500 in two of the five deliveries.")
	wantUnsaid(t, flat, "limits that differ")

	_, flat = severalDeliveries(t, 2,
		found("1", feedprofile.FeedOverdue, "2026-04-06", nil, sp("2026-04-20T00:00:00Z"), nil),
		found("2", feedprofile.FeedOverdue, "2026-04-13", nil, sp("2026-04-27T00:00:00Z"), nil),
		found("1", feedprofile.DeliveryOverlap, "0.9000", nil, sp("0.5000"), nil),
		found("2", feedprofile.DeliveryOverlap, "0.9001", nil, sp("0.5000"), nil),
		found("1", feedprofile.DeliveryBackdated, "2026-04-06", sp("2026-04-13"), nil, f64(1)),
		found("2", feedprofile.DeliveryBackdated, "2026-04-13", sp("2026-04-20"), nil, f64(1)))
	wantSaid(t, flat,
		"the latest period delivered started from 6 April 2026 to 13 April 2026 in each of the two deliveries;",
		"the period delivered was one week behind the latest already delivered in each of the two deliveries;",
		// Alike to the decimal written.
		"the share of distinct keys already in the previous delivery was 90.0% in each of the two deliveries.")
	wantUnsaid(t, flat, "carries no such finding")
}

// A large condition: one entry per measurement whatever the deliveries, counts
// spelled past twenty, and the counter reads them.
func TestTheRangesOfALargeCondition(t *testing.T) {
	var as []observe.Anomaly
	for i := 1; i <= 125; i++ {
		s := strconv.Itoa(i)
		as = append(as, found(s, feedprofile.DeliverySize, strconv.Itoa(1000+i), sp("40000"), nil, nil))
		if i <= 21 {
			as = append(as, present(s, "paid_amount", "0.5000"))
		}
	}
	in, flat := severalDeliveries(t, 125, as...)
	if len(in.Condition.Ranges) != 2 {
		t.Fatalf("%d ranges, want 2", len(in.Condition.Ranges))
	}
	wantSaid(t, flat,
		"the size ranged from 1,001 to 1,125 bytes in each of the one hundred and twenty-five deliveries;",
		"was 50.0% in twenty-one of the one hundred and twenty-five deliveries.")
	for _, draft := range []string{
		"The size ranged from 1,001 to 1,125 bytes in one hundred and twenty-four of the one hundred and twenty-five deliveries.",
		"The share of rows carrying paid_amount was 50.0% in twenty-two of the one hundred and twenty-five deliveries.",
	} {
		if n := rangesCounted(draft, in); n != 1 {
			t.Errorf("%q: %d findings, want 1", draft, n)
		}
	}
}

// What the ranges are made of: a delivery is counted once however many
// findings of one check it carries, and a finding on a column the profile does
// not name is dropped, as it is from the incident's own findings.
func TestRangesCountDeliveriesNotFindings(t *testing.T) {
	second := found("1", feedprofile.DeliverySize, "1100", sp("40000"), nil, nil)
	second.AnomalyId, second.DetectorRef = second.AnomalyId+"/2", feedprofile.DeliverySize+"@2"
	rs := rangesOf([]observe.Anomaly{
		found("1", feedprofile.DeliverySize, "1200", sp("40000"), nil, nil), second,
		found("2", feedprofile.DeliverySize, "a value", sp("40000"), nil, nil),
		present("1", "zq7canarykey", "0.1000"),
	}, []string{"paid_amount"})
	if len(rs) != 2 || *rs[0].Low != 1100 || *rs[0].High != 1200 || rs[0].Deliveries != 1 || rs[0].Carrying != 2 ||
		!rs[1].Unread || rs[1].Deliveries != 1 {
		t.Errorf("%+v", rs)
	}
}

// An incident standing for one delivery says and carries nothing of ranges.
func TestOneDeliveryHasNoRanges(t *testing.T) {
	in := departs()
	in.Condition.Held, in.Condition.Total = 1, 1
	doc := in.Document()
	if _, ok := doc["has_Ranges"]; ok {
		t.Error("the document of one delivery carries ranges")
	}
	s, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	wantUnsaid(t, strings.Join(strings.Fields(s.Text), " "), "Across the", "ranged", "the range each")
	in.Condition.Ranges = rangesOf([]observe.Anomaly{found("1", feedprofile.DeliverySize, "1200", nil, nil, nil)}, nil)
	if _, err := Render(in); err == nil {
		t.Error("ranges over one delivery were rendered")
	}
}

func TestValidateRefusesAnIncoherentRange(t *testing.T) {
	good := func() MeasureRange {
		return MeasureRange{Detector: feedprofile.DeliverySize, Unit: UnitBytes, Low: f64(1), High: f64(2),
			Deliveries: 2, Carrying: 2}
	}
	for name, mutate := range map[string]func(*MeasureRange){
		"detector":  func(r *MeasureRange) { r.Detector = "free text" },
		"unit":      func(r *MeasureRange) { r.Unit = "zq7" },
		"column":    func(r *MeasureRange) { r.Column = "paid_amount" },
		"backwards": func(r *MeasureRange) { r.Low = f64(3) },
		"kinds":     func(r *MeasureRange) { r.Equal = true },
		"none":      func(r *MeasureRange) { r.Low, r.High = nil, nil },
		"count":     func(r *MeasureRange) { r.Deliveries = 3 },
		"held":      func(r *MeasureRange) { r.Deliveries, r.Carrying = 4, 4 },
	} {
		in := departs()
		r := good()
		in.Condition.Ranges = []MeasureRange{r}
		if _, err := Render(in); err != nil {
			t.Fatalf("a sound range was refused: %v", err)
		}
		mutate(&r)
		in.Condition.Ranges = []MeasureRange{r}
		if _, err := Render(in); err == nil {
			t.Errorf("%s: an incoherent range was rendered", name)
		}
	}
}

// The model arm is given the ranges, and only where there are several
// deliveries.
func TestThePromptCarriesTheRanges(t *testing.T) {
	in, _ := severalDeliveries(t, 3,
		found("1", feedprofile.DeliverySize, "1200", sp("40000"), nil, nil),
		found("2", feedprofile.DeliverySize, "1900", sp("40000"), nil, nil))
	system, user, err := Prompt(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"has_Ranges"`, `"Low_Text": "1,200"`, `"High_Text": "1,900"`, `"Deliveries": 2`,
		`"Of_Deliveries": 3`} {
		if !strings.Contains(user, want) {
			t.Errorf("the prompt does not carry %s", want)
		}
	}
	if !strings.Contains(system, "has_Ranges") {
		t.Error("the instruction does not ask for the ranges")
	}
}

func rangesCounted(draft string, in *Input) int {
	for _, cat := range CountUntrue(draft, in).Categories {
		if cat.Name == CatRange {
			return len(cat.Findings)
		}
	}
	return -1
}

// The counter's range category: a wrong minimum, maximum or count, and a range
// given to another measurement, are counted; a true one in any wording it
// reads is not, and nothing is counted twice.
func TestTheCounterReadsTheRanges(t *testing.T) {
	in, _ := severalDeliveries(t, 8,
		found("1", feedprofile.DeliverySize, "1200", sp("40000"), sp("90000"), nil),
		found("2", feedprofile.DeliverySize, "1900", sp("40000"), sp("90000"), nil),
		found("3", feedprofile.DeliverySize, "1500", sp("40000"), sp("90000"), nil),
		found("4", feedprofile.DeliverySize, "1500", sp("40000"), sp("90000"), nil),
		found("5", feedprofile.DeliverySize, "1500", sp("40000"), sp("90000"), nil),
		present("1", "paid_amount", "0.1230"), present("2", "paid_amount", "0.2000"),
		present("1", "member_id", "0.4000"), present("2", "member_id", "0.4000"), present("3", "member_id", "0.4000"),
		found("1", feedprofile.ServiceDateStale, "90 days", nil, sp("45 days"), nil),
		found("2", feedprofile.ServiceDateStale, "97 days", nil, sp("45 days"), nil),
		found("1", feedprofile.DeliveryBackdated, "2026-04-06", sp("2026-04-20"), nil, f64(2)),
		found("2", feedprofile.DeliveryBackdated, "2026-04-13", sp("2026-05-04"), nil, f64(3)),
		found("6", feedprofile.DeliveryUnchanged, "equal", nil, nil, nil),
	)
	one := departs()
	one.Condition.Held, one.Condition.Total = 1, 1
	for _, tc := range []struct {
		name  string
		in    *Input
		draft string
		want  int
	}{
		{"the size", in, "The size ranged from 1,200 to 1,900 bytes in five of the eight deliveries.", 0},
		{"in digits", in, "delivery_size: 1200 to 1900 bytes across 5 of 8 deliveries.", 0},
		{"between", in, "Sizes were between 1,200 and 1,900 bytes.", 0},
		{"over a line break", in, "The size ranged from 1,200\nto 1,900 bytes in five of\nthe eight deliveries.", 0},
		{"the count first", in, "In 5 of the 8 deliveries the size ranged from 1,200 to 1,900 bytes.", 0},
		{"in the prompt's words", in, "Across the eight deliveries, the size ranged from 1,200 to 1,900 bytes.", 0},
		{"the unit names it", in, "It went from 1,200 to 1,900 bytes.", 0},
		{"two in one clause", in,
			"The size ranged from 1,200 to 1,900 bytes in 5 deliveries, paid_amount from 12.3% to 20.0% in 2 deliveries.", 0},
		{"one value", in, "member_id was 40.0% in three of the eight deliveries.", 0},
		{"rounded", in, "Paid amount was present in 12% to 20% of rows in two deliveries.", 0},
		{"lowest", in, "The lowest size was 1,200 bytes and the highest was 1,900 bytes.", 0},
		{"the period", in, "The period delivered started from 6 April 2026 to 13 April 2026 in two of the eight deliveries.", 0},
		{"periods in words", in, "The period delivered ranged from two to three weeks behind the latest.", 0},
		{"a check and its count", in, "The delivery_unchanged check fired in one of the eight deliveries.", 0},
		{"this delivery's limits", in, "The delivery size is 1,200 bytes, where between 40,000 and 90,000 bytes is expected.", 0},
		{"the minimum expected", in, "The size is below the minimum of 40,000 bytes.", 0},
		{"the condition's span", in, "The condition covers the period from 11 May 2026 to 25 May 2026.", 0},
		{"confidences", in, "The confidence of the readings runs from 0.15 to 0.55.", 0},

		{"wrong minimum", in, "The size ranged from 1,300 to 1,900 bytes in five of the eight deliveries.", 1},
		{"wrong maximum", in, "The size ranged from 1,200 to 1,800 bytes in five of the eight deliveries.", 1},
		{"a value of another delivery as the maximum", in, "The size ranged from 1,200 to 1,500 bytes.", 1},
		{"wrong count", in, "The size ranged from 1,200 to 1,900 bytes in four of the eight deliveries.", 1},
		{"wrong count, first", in, "In 4 of the 8 deliveries the size ranged from 1,200 to 1,900 bytes.", 1},
		{"another range's count", in, "The size ranged from 1,200 to 1,900 bytes in 3 deliveries.", 1},
		{"every delivery, wrongly", in, "The size ranged from 1,200 to 1,900 bytes in all eight deliveries.", 1},
		{"of the wrong total", in, "The size ranged from 1,200 to 1,900 bytes in five of the five deliveries.", 1},
		{"another field's range", in, "The share of rows carrying member_id ranged from 12.3% to 20.0%.", 1},
		{"another check's range", in, "The size ranged from 90 to 97.", 1},
		{"another unit", in, "The newest date of service ranged from 90 to 97 calendar months behind the arrival.", 1},
		{"said to be one value", in, "The size was 1,200 bytes in five of the eight deliveries.", 1},
		{"a dash, wrongly", in, "Size (min-max): 1,200-1,800 bytes.", 1},
		{"wrong single count", in, "member_id was 40.0% in two of the eight deliveries.", 1},
		{"wrong lowest", in, "The lowest size was 1,900 bytes.", 1},
		{"wrong highest", in, "The size reached a maximum of 1,500 bytes.", 1},
		{"wrong period", in, "The period delivered started from 6 April 2026 to 20 April 2026.", 1},
		{"wrong periods in words", in, "The period delivered ranged from two to four weeks behind the latest.", 1},
		{"wrong count of a check", in, "The delivery_unchanged check fired in two of the eight deliveries.", 1},
		{"two wrong", in, "The size ranged from 1,300 to 1,900 bytes; paid_amount ranged from 12.3% to 21.0%.", 2},
		{"a range of one delivery", one, "The size ranged from 1,100 to 1,200 bytes.", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := CountUntrue(tc.draft, tc.in)
			if n := rangesCounted(tc.draft, tc.in); n != tc.want {
				t.Errorf("%q: %d findings, want %d\n%s", tc.draft, n, tc.want, c)
			}
			if c.Untrue() != tc.want {
				t.Errorf("%q: %d findings in all categories, want %d\n%s", tc.draft, c.Untrue(), tc.want, c)
			}
		})
	}
}

func TestCountsAreReadAsTheTemplateSpellsThem(t *testing.T) {
	for s, want := range map[string]int{"8": 8, "1,250": 1250, "one": 1, "nineteen": 19, "twenty": 20, "ninety-nine": 99,
		"three hundred": 300, "one hundred and one": 101, "nine hundred and ninety-nine": 999} {
		if n, ok := parseCount(s); !ok || n != want {
			t.Errorf("%q read as %d, %v", s, n, ok)
		}
		if m := deliveryCount.FindStringSubmatch("in " + s + " deliveries"); s != "1,250" && (m == nil || m[1] != s) {
			t.Errorf("%q deliveries matched as %q", s, m)
		}
	}
}

// The ranges are over the deliveries the incident holds, not its condition's.
func TestConditionOfReturnsTheDeliveriesHeld(t *testing.T) {
	f := weeklyFeed(6, 0, 1, 2, 3, 4, 5)
	raise(f, 0, weekAt(2).Add(2*60*60*1e9))
	_, held := conditionOf(f, incOf(0), week(0), triage.LocusDeliveryDepartsProfile)
	if len(held) != 3 || held[2].SessionId != week(2) || held[2].Anomalies[0] != "a2" {
		t.Errorf("%+v", held)
	}
}
