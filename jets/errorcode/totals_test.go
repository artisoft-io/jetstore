package errorcode

import (
	"encoding/json"
	"maps"
	"testing"
)

// The fingerprint changes with what gives a message its code, and with nothing
// else.
func TestFingerprint(t *testing.T) {
	five := 5
	row := Entry{OperatorType: OperatorJetrules, MatchPrefix: "error a", Source: SourceRules}
	base := NewCatalogue([]Entry{row}).Fingerprint()
	other := Entry{OperatorType: OperatorJetrules, MatchPrefix: "error b", Source: SourceRules}
	with := func(change func(*Entry)) []Entry {
		r := row
		change(&r)
		return []Entry{r}
	}
	for name, rows := range map[string][]Entry{
		"threshold":     with(func(e *Entry) { e.ReportThreshold = &five }),
		"kind":          with(func(e *Entry) { e.Kind = KindDebug }),
		"default row":   {row, {OperatorType: DefaultOperator, ReportThreshold: &five}},
		"explicit code": with(func(e *Entry) { e.Code = "error a" }),
	} {
		if got := NewCatalogue(rows).Fingerprint(); got != base {
			t.Errorf("%s changes the fingerprint", name)
		}
	}
	for name, rows := range map[string][]Entry{
		"no row":   nil,
		"code":     with(func(e *Entry) { e.Code = "a" }),
		"prefix":   with(func(e *Entry) { e.MatchPrefix = "error aa" }),
		"operator": with(func(e *Entry) { e.OperatorType = OperatorMapRecord }),
		"one more": {row, other},
	} {
		if got := NewCatalogue(rows).Fingerprint(); got == base {
			t.Errorf("%s does not change the fingerprint", name)
		}
	}
	if NewCatalogue([]Entry{row, other}).Fingerprint() != NewCatalogue([]Entry{other, row}).Fingerprint() {
		t.Errorf("the order of the rows changes the fingerprint")
	}
}

// A run has totals only when every one of its workers has a complete count under
// the reader's catalogue: anything else is no total, never a smaller one.
func TestSumTotals(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	worker := func(errors *int64, doc string) WorkerTotals {
		return WorkerTotals{Completed: true, ErrorsCount: errors, CodeCounts: []byte(doc)}
	}
	good := worker(n(5), `{"catalogue":"f","errors":5,"codes":{"a":3,"b":2}}`)
	one := worker(n(1), `{"catalogue":"f","errors":1,"codes":{"a":1}}`)
	for name, workers := range map[string][]WorkerTotals{
		"two workers":           {good, one},
		"and one with no error": {good, one, worker(n(0), `{"errors":0}`)},
		"and one that reports no error, with no operator that would": {good, one, worker(nil, `{"errors":0}`)},
	} {
		if got, ok := SumTotals("f", workers); !ok || !maps.Equal(got, map[string]int64{"a": 4, "b": 2}) {
			t.Errorf("%s: %v, %v; want a 4 and b 2", name, got, ok)
		}
	}
	failed := good
	failed.Completed = false
	for name, w := range map[string]WorkerTotals{
		"a worker that did not complete": failed,
		"no counts":                      {Completed: true, ErrorsCount: n(5)},
		"no counts and no errors":        {Completed: true, ErrorsCount: n(0)},
		"partial":                        worker(n(5), `{"catalogue":"f","errors":5,"partial":true,"codes":{"a":5}}`),
		"partial with no error":          worker(n(0), `{"errors":0,"partial":true}`),
		"another catalogue":              worker(n(5), `{"catalogue":"g","errors":5,"codes":{"a":5}}`),
		"codes short of the errors":      worker(n(5), `{"catalogue":"f","errors":5,"codes":{"a":4}}`),
		"no codes":                       worker(n(5), `{"catalogue":"f","errors":5}`),
		"errors_count disagrees":         worker(n(6), `{"catalogue":"f","errors":5,"codes":{"a":5}}`),
		"errors_count null":              worker(nil, `{"catalogue":"f","errors":5,"codes":{"a":5}}`),
		"a negative count":               worker(n(5), `{"catalogue":"f","errors":5,"codes":{"a":6,"b":-1}}`),
		"not json":                       worker(n(5), `{"catalogue`),
		"json null":                      worker(n(0), `null`),
		"another shape":                  worker(n(5), `{"catalogue":"f","errors":5,"codes":{"a":"5"}}`),
		"a list":                         worker(n(5), `[5]`),
	} {
		if got, ok := SumTotals("f", []WorkerTotals{good, w}); ok || got != nil {
			t.Errorf("%s: %v, %v; want no totals", name, got, ok)
		}
	}
	if _, ok := SumTotals("f", nil); ok {
		t.Errorf("a run with no worker has totals")
	}
	// What the worker writes is what the reader takes.
	doc, err := json.Marshal(Totals{Catalogue: "f", Errors: 2, Codes: map[string]int64{"a": 2}})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := SumTotals("f", []WorkerTotals{worker(n(2), string(doc))}); !ok || got["a"] != 2 {
		t.Errorf("a worker's document is not read back: %s, %v", doc, got)
	}
}
