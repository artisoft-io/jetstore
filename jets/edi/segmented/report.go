package segmented

import (
	"cmp"
	"slices"
)

// Report is the control report of one file: what was read, what was emitted,
// what the layout does not map, and every control the sender gave and whether
// it matched. A rejected file has Accepted false, its Faults say why, and no
// record of it was written (Records count zero).
type Report struct {
	Transaction  string `json:"transaction"`
	Version      string `json:"version"`
	Accepted     bool   `json:"accepted"`
	Separators   string `json:"separators,omitempty"`
	Interchanges int    `json:"interchanges"`
	Groups       int    `json:"groups"`
	Transactions int    `json:"transactions"`
	Segments     int    `json:"segments"`
	// Faults are what rejected the file, the first MaxReportedFaults of them;
	// FaultCount counts them all.
	Faults     []Fault `json:"faults,omitempty"`
	FaultCount int     `json:"faultCount"`
	// Records counts the records written, by record type.
	Records []RecordCount `json:"records"`
	// Unmapped counts the segments no record reads, by loop, segment and
	// qualifier value. Declared is false for a segment the layout does not
	// declare at all.
	Unmapped []UnmappedCount `json:"unmapped"`
	// Unemitted counts the segments a record type reads that no written
	// record read, by loop, segment and qualifier value: an Each occurrence
	// whose element groups are all empty, or a segment read only by a record
	// type that wrote no record for its instance.
	Unemitted []UnmappedCount `json:"unemitted"`
	// ElementFaults counts the elements that break their definition. They
	// reject the file only when the layout's controls say so.
	ElementFaults []ElementFaultCount `json:"elementFaults"`
	// Controls are the envelope's controls and the layout's totals.
	Controls []ControlCheck `json:"controls"`
}

// MaxReportedFaults bounds Report.Faults, and MaxReportedValues each
// ControlCheck's Values.
const (
	MaxReportedFaults = 100
	MaxReportedValues = 50
)

// The kinds of fault.
const (
	FaultEnvelope  = "envelope"
	FaultStructure = "structure"
	FaultControl   = "control"
	FaultElement   = "element"
	FaultLayout    = "layout"
	FaultInput     = "input"
)

// Fault is one reason a file is rejected. Segment is the 1-based position of
// the segment in the file where it was found, 0 when none.
type Fault struct {
	Kind      string `json:"kind"`
	Segment   int    `json:"segment,omitempty"`
	SegmentID string `json:"segmentId,omitempty"`
	Loop      string `json:"loop,omitempty"`
	Message   string `json:"message"`
}

// RecordCount is the number of records of one type written.
type RecordCount struct {
	Record     string `json:"record"`
	ObjectType string `json:"objectType"`
	Count      int    `json:"count"`
}

// UnmappedCount counts the occurrences of one segment, in one loop and with
// one qualifier value, that no record reads. A loop whose opening segment's
// qualifier value the layout does not know is named `<parent>/?<segment>`.
type UnmappedCount struct {
	Loop      string `json:"loop"`
	Segment   string `json:"segment"`
	Qualifier string `json:"qualifier,omitempty"`
	Declared  bool   `json:"declared"`
	Count     int    `json:"count"`
	// FirstAt is the 1-based position in the file of the first occurrence.
	FirstAt int `json:"firstAt"`
}

// ElementFaultCount counts one kind of element fault at one element, or, with
// Record and Column, one kind of value a column could not normalise.
type ElementFaultCount struct {
	Loop      string `json:"loop"`
	Record    string `json:"record,omitempty"`
	Column    string `json:"column,omitempty"`
	Segment   string `json:"segment,omitempty"`
	Element   int    `json:"element,omitempty"`
	Component int    `json:"component,omitempty"`
	Kind      string `json:"kind"`
	Count     int    `json:"count"`
	FirstAt   int    `json:"firstAt"`
}

// The control statuses.
const (
	StatusMatched = "matched"
	StatusFailed  = "failed"
	StatusAbsent  = "absent"
)

// ControlCheck is one control: an envelope control number or count, or a
// layout total, with how many times it was checked and how it went.
type ControlCheck struct {
	Name    string         `json:"name"`
	Kind    string         `json:"kind"`
	Scope   string         `json:"scope"`
	Checked int            `json:"checked"`
	Matched int            `json:"matched"`
	Failed  int            `json:"failed"`
	Absent  int            `json:"absent"`
	Values  []ControlValue `json:"values,omitempty"`
}

// ControlValue is one check of a control: the value the sender gave, the
// value the parser computed, and the status. Instance names where it was
// checked.
type ControlValue struct {
	Instance string `json:"instance"`
	Sender   string `json:"sender"`
	Computed string `json:"computed"`
	Status   string `json:"status"`
}

// The kinds of control.
const (
	ControlEnvelope = "envelope"
	ControlTotal    = "total"
)

func (r *Report) fault(f Fault) {
	r.FaultCount++
	if len(r.Faults) < MaxReportedFaults {
		r.Faults = append(r.Faults, f)
	}
}

// tally accumulates the report's counted sections while a file is read.
type tally struct {
	unmapped  map[UnmappedCount]*UnmappedCount
	unemitted map[UnmappedCount]*UnmappedCount
	faults    map[ElementFaultCount]*ElementFaultCount
	controls  map[string]*ControlCheck
	order     []string
	records   map[string]int
}

func newTally() *tally {
	return &tally{
		unmapped:  map[UnmappedCount]*UnmappedCount{},
		unemitted: map[UnmappedCount]*UnmappedCount{},
		faults:    map[ElementFaultCount]*ElementFaultCount{},
		controls:  map[string]*ControlCheck{},
		records:   map[string]int{},
	}
}

func (t *tally) addUnmapped(loop, segment, qualifier string, declared bool, at int) {
	k := UnmappedCount{Loop: loop, Segment: segment, Qualifier: qualifier, Declared: declared}
	u := t.unmapped[k]
	if u == nil {
		u = &UnmappedCount{Loop: loop, Segment: segment, Qualifier: qualifier, Declared: declared, FirstAt: at}
		t.unmapped[k] = u
	}
	u.Count++
}

func (t *tally) addUnemitted(loop, segment, qualifier string, at int) {
	k := UnmappedCount{Loop: loop, Segment: segment, Qualifier: qualifier, Declared: true}
	u := t.unemitted[k]
	if u == nil {
		u = &UnmappedCount{Loop: loop, Segment: segment, Qualifier: qualifier, Declared: true, FirstAt: at}
		t.unemitted[k] = u
	}
	u.Count++
}

func (t *tally) addElementFault(loop, segment string, element, component int, kind string, at int) {
	k := ElementFaultCount{Loop: loop, Segment: segment, Element: element, Component: component, Kind: kind}
	f := t.faults[k]
	if f == nil {
		f = &ElementFaultCount{Loop: loop, Segment: segment, Element: element, Component: component, Kind: kind, FirstAt: at}
		t.faults[k] = f
	}
	f.Count++
}

func (t *tally) addColumnFault(loop, record, column, kind string, at int) {
	k := ElementFaultCount{Loop: loop, Record: record, Column: column, Kind: kind}
	f := t.faults[k]
	if f == nil {
		f = &ElementFaultCount{Loop: loop, Record: record, Column: column, Kind: kind, FirstAt: at}
		t.faults[k] = f
	}
	f.Count++
}

func (t *tally) control(name, kind, scope string) *ControlCheck {
	c := t.controls[name]
	if c == nil {
		c = &ControlCheck{Name: name, Kind: kind, Scope: scope}
		t.controls[name] = c
		t.order = append(t.order, name)
	}
	return c
}

func (t *tally) check(name, kind, scope, instance, sender, computed, status string) {
	c := t.control(name, kind, scope)
	c.Checked++
	switch status {
	case StatusMatched:
		c.Matched++
	case StatusFailed:
		c.Failed++
	case StatusAbsent:
		c.Absent++
	}
	if len(c.Values) < MaxReportedValues {
		c.Values = append(c.Values, ControlValue{Instance: instance, Sender: sender, Computed: computed, Status: status})
	}
}

// fill writes the tally into the report, sorted.
func (t *tally) fill(r *Report, p *Parser) {
	r.Unmapped = sortedCounts(t.unmapped)
	r.Unemitted = sortedCounts(t.unemitted)
	r.ElementFaults = []ElementFaultCount{}
	for _, f := range t.faults {
		r.ElementFaults = append(r.ElementFaults, *f)
	}
	slices.SortFunc(r.ElementFaults, func(a, b ElementFaultCount) int {
		return cmp.Or(cmp.Compare(a.Loop, b.Loop), cmp.Compare(a.Record, b.Record), cmp.Compare(a.Column, b.Column),
			cmp.Compare(a.Segment, b.Segment), cmp.Compare(a.Element, b.Element),
			cmp.Compare(a.Component, b.Component), cmp.Compare(a.Kind, b.Kind))
	})
	r.Controls = []ControlCheck{}
	for _, n := range t.order {
		r.Controls = append(r.Controls, *t.controls[n])
	}
	r.Records = []RecordCount{}
	if p != nil {
		for _, rec := range p.records {
			n := 0
			if r.Accepted {
				n = t.records[rec.def.Name]
			}
			r.Records = append(r.Records, RecordCount{Record: rec.def.Name, ObjectType: rec.def.ObjectType, Count: n})
		}
	}
}

func sortedCounts(m map[UnmappedCount]*UnmappedCount) []UnmappedCount {
	out := []UnmappedCount{}
	for _, u := range m {
		out = append(out, *u)
	}
	slices.SortFunc(out, func(a, b UnmappedCount) int {
		return cmp.Or(cmp.Compare(a.Loop, b.Loop), cmp.Compare(a.Segment, b.Segment), cmp.Compare(a.Qualifier, b.Qualifier))
	})
	return out
}
