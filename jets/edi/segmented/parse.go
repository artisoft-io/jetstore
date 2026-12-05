package segmented

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"
	"time"
)

// occurrence is one segment read from the file.
type occurrence struct {
	fields []string // fields[0] is the segment identifier
	at     int      // 1-based position in the file
	// qualifier is the value of the qualifier element when the segment is
	// qualified in its loop, and index its 1-based ordinal among the
	// instance's occurrences of the segment with that qualifier value.
	qualifier string
	index     int
	// used is set when a written record reads the occurrence.
	used bool
}

func (o *occurrence) id() string { return o.fields[0] }

// instance is one instance of a loop, or of an unrecognised loop (loop nil):
// a segment that opens a loop of the layout with a qualifier value the layout
// does not know.
type instance struct {
	loop       *loopRT
	label      string
	parent     *instance
	ordinal    int
	position   int
	segs       map[string][]*occurrence
	occCount   map[[2]string]int
	childCount map[*loopRT]int
	retained   map[*loopRT]*instance
	acc        map[*totalRT]*accum
	hierID     string
}

type accum struct {
	sum     big.Rat
	count   int64
	invalid string
}

func (i *instance) accumulator(t *totalRT) *accum {
	a := i.acc[t]
	if a == nil {
		a = &accum{}
		i.acc[t] = a
	}
	return a
}

// run is the state of one Parse.
type run struct {
	p    *Parser
	seps Separators
	sink Sink
	rep  *Report
	t    *tally
	stop bool

	level         int // 0 outside, 1 interchange, 2 group, 3 transaction
	done          bool
	ihd, ghd, txh *occurrence
	groupsInIchg  int
	txInGroup     int
	txInIchg      int
	segInTx       int
	groupOrdinal  int
	txOrdinal     int
	pos           int

	stack    []*instance
	ordinals map[*loopRT]int
	hier     map[string]*instance
	sinkErr  error
	// writing is set while a record is written, so that read marks what it
	// reads as used.
	writing bool
}

// Parse reads one file with the layout and writes its records to sink, then
// commits the sink when the file is accepted or discards it when the file is
// rejected. The report says which, and why. The error is for a failure to
// read the input or to write the sink, never for a rejected file.
func (p *Parser) Parse(in io.Reader, sink Sink) (*Report, error) {
	br := bufio.NewReaderSize(in, 64*1024)
	r := &run{p: p, sink: sink, t: newTally(), rep: &Report{
		Transaction: p.layout.Identity.Transaction, Version: p.layout.Identity.Version}}
	if err := skipPreamble(br); err != nil {
		return r.abort(err)
	}
	prefix, err := br.Peek(headerPeek)
	if err != nil && err != io.EOF {
		return r.abort(err)
	}
	seps, err := detectSeparators(p.layout, prefix)
	if err != nil {
		r.rep.fault(Fault{Kind: FaultEnvelope, Message: err.Error()})
		return r.finish()
	}
	return r.walk(br, seps)
}

func (r *run) walk(br *bufio.Reader, seps Separators) (*Report, error) {
	r.seps = seps
	r.rep.Separators = seps.String()
	sc := segmentScanner(br, seps.Segment)
	for !r.stop && sc.Scan() {
		r.segment(sc.Bytes())
	}
	if err := sc.Err(); err != nil {
		if !errors.Is(err, bufio.ErrTooLong) {
			return r.abort(err)
		}
		r.rep.fault(Fault{Kind: FaultInput, Segment: r.pos + 1,
			Message: fmt.Sprintf("segment %d is longer than %d bytes: the file is not segmented with %q", r.pos+1, MaxSegmentLength, seps.Segment)})
		r.stop = true
	}
	if !r.stop && !r.done {
		r.rep.fault(Fault{Kind: FaultEnvelope, Segment: r.pos,
			Message: "the file ends before the interchange trailer " + r.p.layout.Envelope.Interchange.Trailer})
	}
	return r.finish()
}

// abort discards the sink after an I/O failure.
func (r *run) abort(err error) (*Report, error) {
	if derr := r.sink.Discard(); derr != nil {
		err = errors.Join(err, derr)
	}
	r.t.fill(r.rep, r.p)
	return r.rep, err
}

func (r *run) finish() (*Report, error) {
	r.rep.Accepted = r.rep.FaultCount == 0 && r.sinkErr == nil
	var err error
	if r.rep.Accepted {
		err = r.sink.Commit()
		if err != nil {
			r.rep.Accepted = false
		}
	} else {
		err = r.sink.Discard()
	}
	r.t.fill(r.rep, r.p)
	return r.rep, errors.Join(r.sinkErr, err)
}

func (r *run) fault(kind string, o *occurrence, loop, format string, args ...any) {
	f := Fault{Kind: kind, Loop: loop, Message: fmt.Sprintf(format, args...)}
	if o != nil {
		f.Segment, f.SegmentID = o.at, o.id()
	}
	r.rep.fault(f)
}

func (r *run) stopf(o *occurrence, format string, args ...any) {
	r.fault(FaultEnvelope, o, "", format, args...)
	r.stop = true
}

var levelNames = []string{"outside any interchange", "in an interchange", "in a group", "in a transaction"}

// segment handles one raw segment: the envelope here, the rest by place.
func (r *run) segment(raw []byte) {
	tok := strings.TrimRight(strings.TrimLeft(string(raw), "\r\n"), "\r\n")
	if strings.TrimSpace(tok) == "" {
		return
	}
	r.pos++
	r.rep.Segments++
	o := &occurrence{fields: strings.Split(tok, string(r.seps.Element)), at: r.pos}
	id := o.id()
	env := &r.p.layout.Envelope
	txLevel := 1
	if env.Group != nil {
		txLevel = 2
	}
	switch {
	case r.done:
		r.stopf(o, "segment %q follows the interchange trailer", id)
	case id == env.Interchange.Header:
		if r.level != 0 {
			r.stopf(o, "interchange header %s", levelNames[r.level])
			return
		}
		r.level, r.ihd = 1, o
		r.rep.Interchanges++
		r.validate(o, LevelInterchange)
		// The identity may be carried by any envelope header, this one too.
		r.checkIdentity(o)
	case r.level == 0:
		r.stopf(o, "segment %q comes before the interchange header", id)
	case env.Group != nil && id == env.Group.Header:
		if r.level != 1 {
			r.stopf(o, "group header %s", levelNames[r.level])
			return
		}
		r.level, r.ghd, r.txInGroup = 2, o, 0
		r.groupOrdinal++
		r.groupsInIchg++
		r.rep.Groups++
		r.validate(o, LevelGroup)
		r.checkIdentity(o)
	case env.Group != nil && id == env.Group.Trailer:
		if r.level != 2 {
			r.stopf(o, "group trailer %s", levelNames[r.level])
			return
		}
		r.validate(o, LevelGroup)
		label := fmt.Sprintf("group %d", r.groupOrdinal)
		r.checkControlNumber(LevelGroup, label, r.ghd, o, env.Group)
		r.checkCount(LevelGroup, label, o, env.Group, r.txInGroup, "transactions")
		r.level = 1
	case id == env.Transaction.Header:
		if r.level != txLevel {
			r.stopf(o, "transaction header %s", levelNames[r.level])
			return
		}
		r.level, r.txh, r.segInTx = 3, o, 1
		r.txOrdinal++
		r.txInGroup++
		r.txInIchg++
		r.rep.Transactions++
		r.checkIdentity(o)
		if !r.stop {
			r.startTransaction(o)
		}
	case id == env.Transaction.Trailer:
		if r.level != 3 {
			r.stopf(o, "transaction trailer %s", levelNames[r.level])
			return
		}
		r.segInTx++
		r.finishTransaction(o)
		label := fmt.Sprintf("transaction %d", r.txOrdinal)
		r.checkControlNumber(LevelTransaction, label, r.txh, o, &env.Transaction)
		r.checkCount(LevelTransaction, label, o, &env.Transaction, r.segInTx, "segments")
		r.level = txLevel
	case id == env.Interchange.Trailer:
		if r.level != 1 {
			r.stopf(o, "interchange trailer %s", levelNames[r.level])
			return
		}
		r.validate(o, LevelInterchange)
		label := fmt.Sprintf("interchange %d", r.rep.Interchanges)
		r.checkControlNumber(LevelInterchange, label, r.ihd, o, &env.Interchange)
		if env.Group != nil {
			r.checkCount(LevelInterchange, label, o, &env.Interchange, r.groupsInIchg, "groups")
		} else {
			r.checkCount(LevelInterchange, label, o, &env.Interchange, r.txInIchg, "transactions")
		}
		r.level, r.done = 0, true
	case r.level != 3:
		r.stopf(o, "segment %q is %s but outside a transaction", id, levelNames[r.level])
	default:
		r.segInTx++
		r.place(o)
	}
}

func field(o *occurrence, element int) string {
	if o == nil || element < 1 || element >= len(o.fields) {
		return ""
	}
	return o.fields[element]
}

func (r *run) checkIdentity(o *occurrence) {
	id := r.p.layout.Identity
	for _, at := range []struct {
		what, want string
		ref        ElementRef
	}{{"transaction", id.Transaction, id.TransactionAt}, {"version", id.Version, id.VersionAt}} {
		if at.ref.Segment != o.id() {
			continue
		}
		if got := strings.TrimSpace(field(o, at.ref.Element)); got != at.want {
			r.fault(FaultStructure, o, "", "the %s is %q; this layout reads %s %q version %q", at.what, got, at.what, id.Transaction, id.Version)
			r.stop = true
		}
	}
}

func (r *run) checkControlNumber(level, label string, header, trailer *occurrence, lv *EnvelopeLevel) {
	cn := lv.ControlNumber
	if cn == nil {
		return
	}
	h, t := strings.TrimSpace(field(header, cn.Header)), strings.TrimSpace(field(trailer, cn.Trailer))
	status := StatusMatched
	if h == "" || h != t {
		status = StatusFailed
		r.fault(FaultEnvelope, trailer, "", "the %s trailer's control number %q does not match its header's %q", level, t, h)
	}
	r.t.check(level+" control number", ControlEnvelope, level, label, t, h, status)
}

func (r *run) checkCount(level, label string, trailer *occurrence, lv *EnvelopeLevel, actual int, what string) {
	if lv.Count == 0 {
		return
	}
	v := strings.TrimSpace(field(trailer, lv.Count))
	computed := strconv.Itoa(actual)
	status := StatusMatched
	switch n, err := strconv.Atoi(v); {
	case v == "":
		status = StatusFailed
		r.fault(FaultEnvelope, trailer, "", "the %s trailer gives no count of its %s", level, what)
	case err != nil || n != actual:
		status = StatusFailed
		r.fault(FaultEnvelope, trailer, "", "the %s trailer counts %s %s; there are %d", level, v, what, actual)
	}
	r.t.check(level+" count", ControlEnvelope, level, label, v, computed, status)
}

func (r *run) newInstance(loop *loopRT, parent *instance, label string) *instance {
	return &instance{loop: loop, label: label, parent: parent,
		segs: map[string][]*occurrence{}, occCount: map[[2]string]int{},
		childCount: map[*loopRT]int{}, retained: map[*loopRT]*instance{}, acc: map[*totalRT]*accum{}}
}

func (r *run) startTransaction(o *occurrence) {
	r.ordinals = map[*loopRT]int{r.p.root: 1}
	r.hier = map[string]*instance{}
	root := r.newInstance(r.p.root, nil, r.p.root.id())
	root.ordinal, root.position = 1, 1
	r.stack = []*instance{root}
	r.add(root, o)
}

func (r *run) finishTransaction(o *occurrence) {
	for len(r.stack) > 1 {
		r.closeTop()
	}
	if len(r.stack) == 1 {
		r.add(r.stack[0], o)
		r.closeTop()
	}
	r.stack = nil
}

// place puts a segment in the loop tree: it opens a child of the innermost
// open loop, is a member of it, or else of the nearest ancestor that opens or
// holds it. A segment that opens a loop with an unknown qualifier value opens
// an unrecognised loop, whose segments are all reported unmapped; any other
// segment is read in the innermost loop, and reported unmapped there.
func (r *run) place(o *occurrence) {
	id := o.id()
	for d := len(r.stack) - 1; d >= 0; d-- {
		inst := r.stack[d]
		if inst.loop == nil {
			continue
		}
		for _, ch := range inst.loop.children {
			if ch.def.Segment == id && r.qualifies(ch, o) {
				r.closeTo(d)
				r.openChild(ch, o, inst)
				return
			}
		}
		if inst.loop.members[id] {
			r.closeTo(d)
			r.add(inst, o)
			return
		}
	}
	for d := len(r.stack) - 1; d >= 0; d-- {
		inst := r.stack[d]
		if inst.loop == nil {
			continue
		}
		for _, ch := range inst.loop.children {
			if ch.def.Segment == id {
				r.closeTo(d)
				pseudo := r.newInstance(nil, inst, inst.label+"/?"+id)
				r.stack = append(r.stack, pseudo)
				r.add(pseudo, o)
				return
			}
		}
	}
	r.add(r.stack[len(r.stack)-1], o)
}

func (r *run) qualifies(loop *loopRT, o *occurrence) bool {
	q := loop.def.Qualifier
	if q == nil {
		return true
	}
	return loop.qualVals[strings.TrimSpace(r.value(o, q.Element, q.Component, 0))]
}

// closeTo closes the open instances deeper than depth d.
func (r *run) closeTo(d int) {
	for len(r.stack) > d+1 {
		r.closeTop()
	}
}

func (r *run) openChild(loop *loopRT, o *occurrence, parent *instance) {
	parent.childCount[loop]++
	if n := parent.childCount[loop]; loop.def.Max > 0 && n > loop.def.Max {
		r.fault(FaultStructure, o, loop.id(), "loop %q repeats %d times under %s %d; the layout allows %d",
			loop.id(), n, parent.label, parent.ordinal, loop.def.Max)
	}
	inst := r.newInstance(loop, parent, loop.id())
	r.ordinals[loop]++
	inst.ordinal = r.ordinals[loop]
	inst.position = parent.childCount[loop]
	if h := loop.def.Hierarchy; h != nil {
		id, pid := strings.TrimSpace(field(o, h.ID)), strings.TrimSpace(field(o, h.Parent))
		expected := ""
		for a := parent; a != nil; a = a.parent {
			if a.loop != nil && a.loop.def.Hierarchy != nil {
				expected = a.hierID
				break
			}
		}
		switch _, dup := r.hier[id]; {
		case id == "":
			r.fault(FaultStructure, o, loop.id(), "hierarchical level %q has no identifier", loop.id())
		case dup:
			r.fault(FaultStructure, o, loop.id(), "hierarchical identifier %q is used twice in the transaction", id)
		}
		if pid != expected {
			r.fault(FaultStructure, o, loop.id(), "hierarchical level %q names parent %q, but it nests under %q", id, pid, expected)
		}
		inst.hierID = id
		r.hier[id] = inst
	}
	for _, c := range r.p.loopCount[loop.id()] {
		if scope := findScope(parent, c.total.scope); scope != nil {
			scope.accumulator(c.total).count++
		}
	}
	r.stack = append(r.stack, inst)
	r.add(inst, o)
}

func findScope(inst *instance, loop *loopRT) *instance {
	for a := inst; a != nil; a = a.parent {
		if a.loop == loop {
			return a
		}
	}
	return nil
}

// add reads a segment in an instance: it validates its elements, counts it
// unmapped when no record reads it, and adds it to the controls.
func (r *run) add(inst *instance, o *occurrence) {
	id := o.id()
	_, declared := r.p.layout.Segments[id]
	r.validate(o, inst.label)
	if inst.loop == nil {
		r.t.addUnmapped(inst.label, id, "", declared, o.at)
		return
	}
	loopID := inst.loop.id()
	q := ""
	if qd := r.p.qualified[qualKey{loopID, id}]; qd != nil {
		q = strings.TrimSpace(r.value(o, qd.Element, qd.Component, 0))
	}
	k := [2]string{id, q}
	inst.occCount[k]++
	o.qualifier, o.index = q, inst.occCount[k]
	inst.segs[id] = append(inst.segs[id], o)
	if !r.p.envSegs[id] && !r.p.isMapped(loopID, id, q, o.index) {
		r.t.addUnmapped(loopID, id, q, declared, o.at)
	}
	for _, tr := range r.p.terms[qualKey{loopID, id}] {
		if tr.term.Qualifier != "" && tr.term.Qualifier != q {
			continue
		}
		scope := findScope(inst, tr.total.scope)
		if scope == nil {
			continue
		}
		v := strings.TrimSpace(r.value(o, tr.term.Element, tr.term.Component, 0))
		if v == "" {
			continue
		}
		a := scope.accumulator(tr.total)
		n, ok := parseDecimal(v)
		if !ok {
			if a.invalid == "" {
				a.invalid = fmt.Sprintf("%q at segment %d is not a number", v, o.at)
			}
			continue
		}
		if tr.sign < 0 {
			n.Neg(n)
		}
		a.sum.Add(&a.sum, n)
	}
	for _, c := range r.p.segCount[qualKey{loopID, id}] {
		if c.def.Qualifier != "" && c.def.Qualifier != q {
			continue
		}
		if scope := findScope(inst, c.total.scope); scope != nil {
			scope.accumulator(c.total).count++
		}
	}
}

func (p *Parser) isMapped(loop, segment, qualifier string, index int) bool {
	if s := p.mapped[mapKey{loop, segment, qualifier}]; s != nil && (s.all || s.idx[index]) {
		return true
	}
	s := p.mapped[mapKey{loop, segment, anyQualifier}]
	return s != nil && s.all
}

// closeTop completes the innermost instance: its loop's minimums, its
// controls, its records.
func (r *run) closeTop() {
	inst := r.stack[len(r.stack)-1]
	r.stack = r.stack[:len(r.stack)-1]
	loop := inst.loop
	if loop == nil {
		return
	}
	for _, ch := range loop.children {
		if n := inst.childCount[ch]; ch.def.Min > 0 && n < ch.def.Min {
			r.fault(FaultStructure, nil, loop.id(), "%s %d has %d instances of loop %q; the layout requires at least %d",
				loop.id(), inst.ordinal, n, ch.id(), ch.def.Min)
		}
	}
	for _, t := range loop.totals {
		r.evaluate(inst, t)
	}
	for _, rec := range loop.records {
		r.emit(inst, rec)
	}
	if loop.retain && inst.parent != nil && inst.parent.retained[loop] == nil {
		// An ancestor's record may still read it: counted when the ancestor
		// completes.
		inst.parent.retained[loop] = inst
		return
	}
	r.countUnemitted(inst)
}

// countUnemitted counts the occurrences that a record type reads but that no
// written record read: an Each occurrence whose element groups are all empty,
// or a segment read only by such a record. Together with the unmapped
// segments, it is what keeps a segment from being dropped silently. It counts
// an instance's retained descendants too, which its records were the last to
// read.
func (r *run) countUnemitted(inst *instance) {
	if inst.loop == nil {
		return
	}
	loopID := inst.loop.id()
	for id, occs := range inst.segs {
		if r.p.envSegs[id] {
			continue
		}
		for _, o := range occs {
			if !o.used && r.p.isMapped(loopID, id, o.qualifier, o.index) {
				r.t.addUnemitted(loopID, id, o.qualifier, o.at)
			}
		}
	}
	for _, child := range inst.retained {
		r.countUnemitted(child)
	}
}

func (r *run) instanceLabel(inst *instance) string {
	if inst.loop == r.p.root {
		return fmt.Sprintf("transaction %d", r.txOrdinal)
	}
	return fmt.Sprintf("transaction %d, %s %d", r.txOrdinal, inst.label, inst.ordinal)
}

func (r *run) evaluate(inst *instance, t *totalRT) {
	a := inst.acc[t]
	if a == nil {
		a = &accum{}
	}
	where := r.instanceLabel(inst)
	sender := strings.TrimSpace(r.read(inst, t.total, nil, 0, 0))
	computed := formatRat(&a.sum)
	if t.def.Count != nil {
		computed = strconv.FormatInt(a.count, 10)
	}
	status := StatusMatched
	switch {
	case a.invalid != "":
		status = StatusFailed
		r.fault(FaultControl, nil, inst.label, "control %q in %s cannot be computed: %s", t.def.Name, where, a.invalid)
	case sender == "" && t.def.Optional:
		status = StatusAbsent
	case sender == "":
		status = StatusFailed
		r.fault(FaultControl, nil, inst.label, "control %q in %s: the sender gives no total", t.def.Name, where)
	case t.def.Count != nil:
		if n, err := strconv.ParseInt(sender, 10, 64); err != nil || n != a.count {
			status = StatusFailed
		}
	default:
		if n, ok := parseDecimal(sender); !ok || n.Cmp(&a.sum) != 0 {
			status = StatusFailed
		}
	}
	if status == StatusFailed && a.invalid == "" && sender != "" {
		r.fault(FaultControl, nil, inst.label, "control %q in %s: the sender gives %s, the file adds up to %s",
			t.def.Name, where, sender, computed)
	}
	r.t.check(t.def.Name, ControlTotal, t.scope.id(), where, sender, computed, status)
}

func (r *run) emit(inst *instance, rec *recordRT) {
	if rec.each == nil {
		r.write(rec, inst, nil, 0, 0)
		return
	}
	n := 0
	for _, o := range inst.segs[rec.each.Segment] {
		if rec.each.Qualifier != "" && o.qualifier != rec.each.Qualifier {
			continue
		}
		n++
		g := rec.each.Groups
		if g == nil {
			r.write(rec, inst, o, n, 0)
			continue
		}
		for k := 1; k <= g.Count; k++ {
			start := g.First + (k-1)*g.Size
			for e := start; e < start+g.Size; e++ {
				if strings.TrimSpace(field(o, e)) != "" {
					r.write(rec, inst, o, n, k)
					break
				}
			}
		}
	}
}

func (r *run) write(rec *recordRT, inst *instance, each *occurrence, occ, group int) {
	if r.sinkErr != nil {
		return
	}
	values := make([]string, len(rec.cols))
	r.writing = true
	defer func() { r.writing = false }()
	if each != nil {
		each.used = true
	}
	for i, c := range rec.cols {
		v := r.read(inst, c, each, occ, group)
		if c.norm != nil && v != "" {
			n, kind := c.norm.apply(v)
			if kind != "" {
				r.columnFault(rec, c, each, kind)
			}
			v = n
		}
		values[i] = v
	}
	if err := r.sink.Write(rec.def.Name, values); err != nil {
		r.sinkErr = fmt.Errorf("writing record %q: %w", rec.def.Name, err)
		return
	}
	r.t.records[rec.def.Name]++
}

// columnFault counts a value a column could not normalise.
func (r *run) columnFault(rec *recordRT, c *columnRT, each *occurrence, kind string) {
	at := r.pos
	if each != nil {
		at = each.at
	}
	r.t.addColumnFault(rec.loop.id(), rec.def.Name, c.def.Name, kind, at)
	if r.p.strict {
		r.rep.fault(Fault{Kind: FaultElement, Segment: at, Loop: rec.loop.id(),
			Message: fmt.Sprintf("column %q of record %q: %s", c.def.Name, rec.def.Name, kind)})
	}
}

// read is a column's value in an instance.
func (r *run) read(inst *instance, c *columnRT, each *occurrence, occ, group int) string {
	d := c.def
	switch {
	case d.Generated != "":
		switch d.Generated {
		case GeneratedTransaction:
			return strconv.Itoa(r.txOrdinal)
		case GeneratedGroup:
			return strconv.Itoa(r.groupOrdinal)
		case GeneratedOccurrence:
			return strconv.Itoa(occ)
		case GeneratedElementGroup:
			return strconv.Itoa(group)
		case GeneratedInstance:
			if target := r.resolve(inst, c); target != nil {
				return strconv.Itoa(target.ordinal)
			}
		case GeneratedPosition:
			if target := r.resolve(inst, c); target != nil {
				return strconv.Itoa(target.position)
			}
		}
		return ""
	case d.Envelope != "":
		var o *occurrence
		switch d.Envelope {
		case LevelInterchange:
			o = r.ihd
		case LevelGroup:
			o = r.ghd
		case LevelTransaction:
			o = r.txh
		}
		return r.value(o, d.Element, d.Component, d.Repetition)
	case d.GroupElement > 0:
		g := each
		if g == nil {
			return ""
		}
		return field(g, c.groups.First+(group-1)*c.groups.Size+d.GroupElement-1)
	}
	if c.eachSegment {
		return r.value(each, d.Element, d.Component, d.Repetition)
	}
	target := r.resolve(inst, c)
	if target == nil {
		return ""
	}
	occurrence := max(d.Occurrence, 1)
	for _, o := range target.segs[d.Segment] {
		if o.qualifier == d.Qualifier && o.index == occurrence {
			if r.writing {
				o.used = true
			}
			return r.value(o, d.Element, d.Component, d.Repetition)
		}
	}
	return ""
}

func (r *run) resolve(inst *instance, c *columnRT) *instance {
	switch c.relation {
	case relSelf:
		return inst
	case relAncestor:
		for a := inst.parent; a != nil; a = a.parent {
			if a.loop == c.loop {
				return a
			}
		}
		return nil
	}
	cur := inst
	for _, l := range c.chain {
		if cur = cur.retained[l]; cur == nil {
			return nil
		}
	}
	return cur
}

// value reads an element of an occurrence, splitting repetitions and
// components only where the element's definition declares them.
func (r *run) value(o *occurrence, element, component, repetition int) string {
	v := field(o, element)
	if v == "" {
		return ""
	}
	var e *ElementDef
	if s := r.p.layout.Segments[o.id()]; s != nil && element <= len(s.Elements) {
		e = s.Elements[element-1]
	}
	if e != nil && e.Repeats && r.seps.Repetition != 0 {
		parts := strings.Split(v, string(r.seps.Repetition))
		i := max(repetition, 1) - 1
		if i >= len(parts) {
			return ""
		}
		v = parts[i]
	} else if repetition > 1 {
		return ""
	}
	if component > 0 {
		if e == nil || len(e.Components) == 0 || r.seps.Component == 0 {
			if component == 1 {
				return v
			}
			return ""
		}
		parts := strings.Split(v, string(r.seps.Component))
		if component > len(parts) {
			return ""
		}
		v = parts[component-1]
	}
	return v
}

// validate checks an occurrence's elements against its segment's
// definition, and counts each fault. A segment the layout does not declare
// is not checked: it is counted unmapped instead.
func (r *run) validate(o *occurrence, loop string) {
	s := r.p.layout.Segments[o.id()]
	if s == nil {
		return
	}
	report := func(element, component int, kind string) {
		r.t.addElementFault(loop, o.id(), element, component, kind, o.at)
		if r.p.strict {
			r.fault(FaultElement, o, loop, "element %d%s of %q: %s", element, componentSuffix(component), o.id(), kind)
		}
	}
	if n := len(o.fields) - 1; n > len(s.Elements) {
		report(n, 0, "too_many_elements")
	}
	for i, e := range s.Elements {
		pos := i + 1
		v := field(o, pos)
		if v == "" {
			if e.Required {
				report(pos, 0, "missing")
			}
			continue
		}
		reps := []string{v}
		if e.Repeats && r.seps.Repetition != 0 {
			reps = strings.Split(v, string(r.seps.Repetition))
		}
		for _, rv := range reps {
			if len(e.Components) == 0 || r.seps.Component == 0 {
				if kind := checkValue(rv, e.Type, e.Min, e.Max); kind != "" {
					report(pos, 0, kind)
				}
				continue
			}
			comps := strings.Split(rv, string(r.seps.Component))
			if len(comps) > len(e.Components) {
				report(pos, len(comps), "too_many_components")
			}
			for j, cd := range e.Components {
				cv := ""
				if j < len(comps) {
					cv = comps[j]
				}
				if cv == "" {
					if cd.Required {
						report(pos, j+1, "missing")
					}
					continue
				}
				if kind := checkValue(cv, cd.Type, cd.Min, cd.Max); kind != "" {
					report(pos, j+1, kind)
				}
			}
		}
	}
}

func componentSuffix(c int) string {
	if c == 0 {
		return ""
	}
	return fmt.Sprintf(" component %d", c)
}

// The value shapes, as byte loops: they run on every element of a file, and
// regular expressions were a fifth of the parse time (2026-12-04).
type matcher func(string) bool

func (m matcher) MatchString(s string) bool { return m(s) }

var (
	// digitsPattern is one or more digits.
	digitsPattern = matcher(func(s string) bool {
		for i := 0; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return false
			}
		}
		return s != ""
	})
	// integerPattern is digits with an optional leading minus.
	integerPattern = matcher(func(s string) bool { return digitsPattern(strings.TrimPrefix(s, "-")) })
	// decimalPattern is an integer with an optional point and fraction, or a
	// point and a fraction: -?([0-9]+(\.[0-9]*)?|\.[0-9]+).
	decimalPattern = matcher(func(s string) bool {
		s = strings.TrimPrefix(s, "-")
		whole, frac, point := strings.Cut(s, ".")
		switch {
		case !point:
			return digitsPattern(whole)
		case whole == "":
			return digitsPattern(frac)
		}
		return digitsPattern(whole) && (frac == "" || digitsPattern(frac))
	})
)

// checkValue checks a value against its type and length, and returns the kind
// of fault or "". A numeric length counts digits only.
func checkValue(v, typ string, min, max int) string {
	n := len(v)
	switch typ {
	case TypeInteger:
		if !integerPattern.MatchString(v) {
			return "not_integer"
		}
		n = len(strings.TrimPrefix(v, "-"))
	case TypeDecimal:
		if !decimalPattern.MatchString(v) {
			return "not_decimal"
		}
		n = len(strings.ReplaceAll(strings.TrimPrefix(v, "-"), ".", ""))
	case TypeDate:
		layout := map[int]string{8: "20060102", 6: "060102"}[len(v)]
		if layout == "" || !digitsPattern.MatchString(v) {
			return "not_date"
		}
		if d, err := time.Parse(layout, v); err != nil || d.Year() < 1 {
			return "not_date"
		}
	case TypeTime:
		// HHMM, HHMMSS, HHMMSSd or HHMMSSdd.
		if !digitsPattern.MatchString(v) || n < 4 || n == 5 || n > 8 || v[0:2] > "23" || v[2:4] > "59" || (n >= 6 && v[4:6] > "59") {
			return "not_time"
		}
	}
	switch {
	case min > 0 && n < min:
		return "too_short"
	case max > 0 && n > max:
		return "too_long"
	}
	return ""
}

func parseDecimal(v string) (*big.Rat, bool) {
	v = strings.TrimSpace(v)
	if !decimalPattern.MatchString(v) {
		return nil, false
	}
	switch {
	case strings.HasPrefix(v, "."):
		v = "0" + v
	case strings.HasPrefix(v, "-."):
		v = "-0" + v[1:]
	}
	v = strings.TrimSuffix(v, ".")
	n, ok := new(big.Rat).SetString(v)
	return n, ok
}

// formatRat renders an exact decimal with no more places than it needs.
func formatRat(n *big.Rat) string {
	if n.IsInt() {
		return n.Num().String()
	}
	for k := 1; k <= 18; k++ {
		s := n.FloatString(k)
		if m, ok := new(big.Rat).SetString(s); ok && m.Cmp(n) == 0 {
			return s
		}
	}
	return n.FloatString(18)
}
