package feedsummary

// Every form a feed detector stores a measurement in, read from the detectors'
// source, and what the summary makes of it. The writers are in jets/agentic/
// observe and the reader is parseFinding here: a form added there and not here
// would be stored, and the summary would say it could not be read back.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/agentic/feedprofile"
	"github.com/artisoft-io/jetstore/jets/agentic/observe"
)

// measureFields are the fields of an anomaly parseFinding reads a measurement
// or a limit from.
var measureFields = []string{"ObservedValue", "ExpectedMin", "ExpectedMax"}

// writtenForms scans the feed detectors' source for every value assigned to a
// measure field, and returns each as "function field: form", the form being the
// string literals and the formatters the value is built from, followed through
// the function's own variables.
func writtenForms(t *testing.T, pattern string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(pattern)
	if err != nil || len(files) == 0 {
		t.Fatalf("no detector source at %s: %v", pattern, err)
	}
	out := map[string]bool{}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				name := fn.Name.Name
				if fn.Recv != nil {
					if id, ok := fn.Recv.List[0].Type.(*ast.Ident); ok {
						name = id.Name + "." + name
					}
				}
				formsOf(name, fn, out)
			}
		}
	}
	return out
}

func formsOf(name string, fn *ast.FuncDecl, out map[string]bool) {
	// Every value the function gives each of its variables.
	assigned := map[string][]ast.Expr{}
	give := func(names, values []ast.Expr) {
		for i, n := range names {
			if id, ok := n.(*ast.Ident); ok && len(names) == len(values) {
				assigned[id.Name] = append(assigned[id.Name], values[i])
			}
		}
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if a, ok := n.(*ast.AssignStmt); ok {
			give(a.Lhs, a.Rhs)
		}
		return true
	})
	form := func(x ast.Expr) string {
		parts, seen := map[string]bool{}, map[string]bool{}
		var walk func(ast.Node)
		walk = func(n ast.Node) {
			ast.Inspect(n, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if n.Kind == token.STRING {
						parts[n.Value] = true
					}
				case *ast.SelectorExpr:
					switch {
					case strings.HasPrefix(n.Sel.Name, "Format"), n.Sel.Name == "DateOnly", n.Sel.Name == "RFC3339":
						parts[n.Sel.Name] = true
					}
					walk(n.X)
					return false
				case *ast.Ident:
					if !seen[n.Name] {
						seen[n.Name] = true
						for _, v := range assigned[n.Name] {
							walk(v)
						}
					}
				}
				return true
			})
		}
		walk(x)
		return strings.Join(slices.Sorted(maps.Keys(parts)), " ")
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for i, l := range n.Lhs {
				if s, ok := l.(*ast.SelectorExpr); ok && slices.Contains(measureFields, s.Sel.Name) && len(n.Lhs) == len(n.Rhs) {
					out[name+" "+s.Sel.Name+": "+form(n.Rhs[i])] = true
				}
			}
		case *ast.KeyValueExpr:
			if k, ok := n.Key.(*ast.Ident); ok && slices.Contains(measureFields, k.Name) {
				out[name+" "+k.Name+": "+form(n.Value)] = true
			}
		}
		return true
	})
}

// storedForms is every shape a feed detector stores a finding in: the source
// forms it is written by, an example of it, and what the summary says of it, of
// one delivery and across two.
var storedForms = []struct {
	name     string
	written  []string
	detector string
	observed string
	min, max *string
	behind   *float64
	column   string
	says     string
	across   string
}{
	{"overdue", []string{"FeedOverdue.Detect ObservedValue: DateOnly Format", "FeedOverdue.Detect ExpectedMax: Format RFC3339"},
		feedprofile.FeedOverdue, "2026-04-06", nil, sp("2026-04-20T00:00:00Z"), f64(3.5), "",
		"No delivery has arrived since the one for the period starting 6 April 2026; under the declared cadence the next became overdue on 20 April 2026",
		"the latest period delivered started on 6 April 2026"},
	{"backdated", []string{`DeliveryBackdated.Detect ObservedValue: "2006-01-02" Format`, `DeliveryBackdated.Detect ExpectedMin: "2006-01-02" Format`},
		feedprofile.DeliveryBackdated, "2026-04-06", sp("2026-04-20"), nil, f64(2), "",
		"The delivery is for the period starting 6 April 2026, behind the latest period already delivered, which starts 20 April 2026: two weeks behind.",
		"the period delivered was two weeks behind"},
	{"size", []string{"DeliverySize.Detect ObservedValue: FormatInt", "DeliverySize.Detect ExpectedMin: FormatInt", "DeliverySize.Detect ExpectedMax: FormatInt"},
		feedprofile.DeliverySize, "1200", sp("40000"), sp("90000"), f64(0.97), "",
		"The delivery is 1,200 bytes, below the expected minimum of 40,000 bytes.", "the size was 1,200 bytes"},
	{"stale, in days", []string{`claimSetStale ObservedValue: "%d %s" "calendar months" "days"`, `claimSetStale ExpectedMax: "%d days"`},
		feedprofile.ServiceDateStale, "90 days", nil, sp("45 days"), f64(1), "",
		"The newest date of service is 90 days behind the delivery's arrival; the declaration allows at most 45 days.",
		"the newest date of service was 90 days behind the arrival"},
	{"stale, in calendar months", []string{`claimSetStale ObservedValue: "%d %s" "calendar months" "days"`, `claimSetStale ExpectedMax: "%d days"`},
		feedprofile.ServiceDateStale, "4 calendar months", nil, sp("45 days"), nil, "",
		"The newest date of service is 4 calendar months behind the delivery's arrival, counted in calendar months",
		"the newest date of service was 4 calendar months behind the arrival"},
	{"stale, every dated record dropped", []string{`claimSetStaleAllDropped ObservedValue: "more than %d days"`,
		`claimSetStaleAllDropped ExpectedMax: "%d days"`},
		feedprofile.ServiceDateStale, "more than 120 days", nil, sp("45 days"), nil, "",
		"The newest date of service is more than 120 days behind the delivery's arrival: the run that read the delivery " +
			"dropped every record with a date of service as older than that; the declaration allows at most 45 days.",
		"the newest date of service was more than 120 days behind the arrival"},
	{"span, in days", []string{`claimSetSpan ObservedValue: "%d days"`, `claimSetSpan ExpectedMax: "%d days"`},
		feedprofile.ServiceDateSpan, "400 days", nil, sp("62 days"), f64(5), "",
		"The dates of service span 400 days, newest less oldest; the declaration allows at most 62 days.",
		"the dates of service spanned 400 days"},
	{"span, a share", []string{"claimSetSpan ObservedValue: FormatFloat", "claimSetSpan ExpectedMax: FormatFloat",
		"claimSetSpanDropsAnomaly ObservedValue: FormatFloat", "claimSetSpanDropsAnomaly ExpectedMax: FormatFloat"},
		feedprofile.ServiceDateSpan, "0.1091", nil, sp("0.0500"), f64(1), "",
		"10.9% of the delivery's rows with a date of service are dated further before its newest date of service than the declared span; the declaration allows at most 5.0%.",
		"the share of dated rows outside the declared span was 10.9%"},
	{"span, records dropped", []string{`claimSetSpanDropsAnomaly ObservedValue: "%d records outside"`,
		`claimSetSpanDropsAnomaly ExpectedMax: "0 records outside"`},
		feedprofile.ServiceDateSpan, "1250 records outside", nil, sp("0 records outside"), nil, "",
		"The run that read the delivery dropped 1,250 records dated outside the declared span of dates of service; the declaration allows none.",
		"the records dropped as dated outside the declared span numbered 1,250"},
	{"completeness", []string{"claimSetCompleteness ObservedValue: FormatFloat", "claimSetCompleteness ExpectedMin: FormatFloat"},
		feedprofile.FieldCompleteness, "0.1230", sp("0.9500"), nil, f64(0.8), "paid_amount",
		"The required field paid_amount carries a value in 12.3% of the delivery's rows; the declaration requires at least 95.0%.",
		"the share of rows carrying a value in the required field paid_amount was 12.3%"},
	{"overlap, keys absent", []string{`claimSetOverlap ObservedValue: "%d keys absent"`, `claimSetOverlap ExpectedMax: "0 keys absent"`},
		feedprofile.DeliveryOverlap, "1500 keys absent", nil, sp("0 keys absent"), f64(0.1), "",
		"1,500 of the previous delivery's distinct keys are absent from this one",
		"the previous delivery's distinct keys absent from the delivery numbered 1,500"},
	{"overlap, a share", []string{"claimSetOverlap ObservedValue: FormatFloat", "claimSetOverlap ExpectedMax: FormatFloat"},
		feedprofile.DeliveryOverlap, "0.9000", nil, sp("0.0500"), f64(17), "",
		"90.0% of the delivery's distinct keys were already in the previous delivery; the declaration allows at most 5.0%.",
		"the share of distinct keys already in the previous delivery was 90.0%"},
	{"unchanged", []string{`claimSetUnchanged ObservedValue: "equal"`}, feedprofile.DeliveryUnchanged, "equal", nil, nil, nil, "",
		"The delivery carries exactly the same business keys as the previous one.",
		"the business keys were exactly those of the previous delivery"},
}

// The forms the detectors write are the ones storedForms lists, and the summary
// reads each: a form written and not listed fails here, with the line to add.
func TestEveryFormADetectorWritesIsRead(t *testing.T) {
	written := writtenForms(t, "../observe/feed_*.go")
	listed, detectors := map[string]bool{}, map[string]bool{}
	for _, f := range storedForms {
		detectors[f.detector] = true
		for _, w := range f.written {
			listed[w] = true
		}
	}
	for w := range written {
		if !listed[w] {
			t.Errorf("a feed detector writes a form no entry of storedForms covers, so the summary may not read it: %s", w)
		}
	}
	for w := range listed {
		if !written[w] {
			t.Errorf("storedForms lists a form no feed detector writes: %s", w)
		}
	}
	for _, d := range feedprofile.Detectors {
		if !detectors[d] {
			t.Errorf("storedForms has no form of %s", d)
		}
	}

	for _, f := range storedForms {
		t.Run(f.name, func(t *testing.T) {
			a := found("1", f.detector, f.observed, f.min, f.max, f.behind)
			if f.column != "" {
				a.AnomalyId += "/" + f.column
			}
			required := []string{"paid_amount", "member_id"}
			got, ok := parseFinding(a, required)
			if !ok {
				t.Fatal("not a finding")
			}
			in := departs()
			in.Findings, in.Condition = []Finding{got}, nil
			s, err := Render(in)
			if err != nil {
				t.Fatal(err)
			}
			flat := strings.Join(strings.Fields(s.Text), " ")
			wantSaid(t, flat, f.says)
			wantUnsaid(t, flat, "could not be read back")
			if c := CountUntrue(s.Text, in); c.Untrue() != 0 {
				t.Errorf("the counter finds untrue statements in the render:\n%s\n%s", c, s.Text)
			}

			b := a
			b.SessionId, b.AnomalyId = "2", strings.Replace(a.AnomalyId, "/1", "/2", 1)
			_, flat = severalDeliveries(t, 2, a, b)
			wantSaid(t, flat, f.across)
			wantUnsaid(t, flat, "could not be read back")
		})
	}
}

// The scan sees a form however it is assigned: a literal of an anomaly, a
// field, and a value held in a variable first.
func TestTheScanSeesAForm(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "feed_x.go"), []byte(`package x
func one() { s := fmt.Sprintf("%d widgets", n); a.ExpectedMax = &s }
func two() { return Anomaly{ObservedValue: "ten"} }
func three() { unit := "days"; if m { unit = "weeks" }; v := fmt.Sprintf("%d %s", n, unit); a.ObservedValue = v }
`), 0o600); err != nil {
		t.Fatal(err)
	}
	want := []string{`one ExpectedMax: "%d widgets"`, `three ObservedValue: "%d %s" "days" "weeks"`, `two ObservedValue: "ten"`}
	if got := slices.Sorted(maps.Keys(writtenForms(t, filepath.Join(dir, "feed_*.go")))); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// Across deliveries measured in different forms no figure is mixed with
// another's: a count of records is not a share nor a number of days, and a
// lower bound is not a measurement.
func TestTheRangesDoNotMixForms(t *testing.T) {
	span := func(session, observed, max string) observe.Anomaly {
		return found(session, feedprofile.ServiceDateSpan, observed, nil, sp(max), nil)
	}
	stale := func(session, observed string) observe.Anomaly {
		return found(session, feedprofile.ServiceDateStale, observed, nil, sp("45 days"), nil)
	}
	in, flat := severalDeliveries(t, 7,
		span("1", "400 days", "62 days"), span("2", "6 records outside", "0 records outside"),
		span("3", "9 records outside", "0 records outside"), span("4", "0.2500", "0.0500"),
		stale("1", "90 days"), stale("2", "200 days"), stale("3", "more than 60 days"), stale("4", "more than 120 days"),
		stale("5", "3 calendar months"))
	wantSaid(t, flat,
		"the newest date of service ranged from 90 to 200 days behind the arrival in two of the seven deliveries;",
		"the newest date of service ranged from more than 60 to more than 120 days behind the arrival in two of the seven deliveries;",
		"the newest date of service was 3 calendar months behind the arrival in one of the seven deliveries;",
		"the dates of service spanned 400 days in one of the seven deliveries;",
		"the share of dated rows outside the declared span was 25.0% in one of the seven deliveries;",
		"the records dropped as dated outside the declared span ranged from 6 to 9 in two of the seven deliveries.")
	for draft, want := range map[string]int{
		"The records outside the declared span ranged from 6 to 9 records in two of the seven deliveries.":          0,
		"The records outside the declared span ranged from 6 to 8 records in two of the seven deliveries.":          1,
		"The dates of service spanned from 6 to 9 days in two of the seven deliveries.":                             1,
		"The newest date of service ranged from more than 60 to more than 120 days in two of the seven deliveries.": 0,
		"The newest date of service was 120 days behind the arrival in one of the seven deliveries.":                1,
		"The newest date of service ranged from 60 to 120 days behind the arrival.":                                 1,
	} {
		if n := rangesCounted(draft, in); n != want {
			t.Errorf("%q: %d findings, want %d", draft, n, want)
		}
	}
}

// One record is written as one.
func TestOneRecordOutsideTheSpan(t *testing.T) {
	in := departs()
	f, _ := parseFinding(found("1", feedprofile.ServiceDateSpan, "1 records outside", nil,
		sp("0 records outside"), nil), nil)
	in.Findings = []Finding{f}
	s, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	wantSaid(t, strings.Join(strings.Fields(s.Text), " "), "dropped 1 record dated outside")
}
