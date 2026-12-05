package segmented

import (
	"fmt"
	"slices"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

// loopRT is a loop as the parser walks it.
type loopRT struct {
	def      *LoopDef
	index    int
	parent   *loopRT
	children []*loopRT
	members  map[string]bool
	qualVals map[string]bool
	// retain keeps an instance after it completes, because a record of an
	// ancestor loop reads it (a column path into a single descendant).
	retain  bool
	records []*recordRT
	totals  []*totalRT
}

func (l *loopRT) id() string { return l.def.ID }

// isAncestorOf reports whether l is a proper ancestor of m.
func (l *loopRT) isAncestorOf(m *loopRT) bool {
	for p := m.parent; p != nil; p = p.parent {
		if p == l {
			return true
		}
	}
	return false
}

type qualKey struct{ loop, segment string }

type mapKey struct{ loop, segment, qualifier string }

// anyQualifier is the qualifier of a mapping that reads every occurrence of a
// qualified segment, whatever its qualifier value (an Each with no qualifier).
const anyQualifier = "\x00*"

type occSet struct {
	all bool
	idx map[int]bool
}

// The relation of a column's loop to its record's loop.
const (
	relSelf = iota
	relAncestor
	relDescendant
)

type recordRT struct {
	def   *RecordDef
	index int
	loop  *loopRT
	cols  []*columnRT
	each  *Each
}

type columnRT struct {
	def      *ColumnDef
	loop     *loopRT
	relation int
	// chain is, for a descendant, the loops from the record loop's child down
	// to the column's loop.
	chain   []*loopRT
	element *ElementDef
	// eachSegment is set when the column reads the record's Each segment in the
	// record's own instance with no explicit occurrence: the current occurrence.
	eachSegment bool
	// groups are the record's element groups, for a group-element column.
	groups *Groups
	// norm, when set, rewrites the value (Normalise).
	norm *normaliser
}

type totalRT struct {
	def   *TotalDef
	index int
	scope *loopRT
	total *columnRT
}

type termRT struct {
	total *totalRT
	term  *Term
	sign  int
}

type countRT struct {
	total *totalRT
	def   *CountDef
}

// Parser is a compiled, valid layout. It is safe for concurrent use: Parse
// keeps its state in a run of its own.
type Parser struct {
	layout    *Layout
	loops     map[string]*loopRT
	loopList  []*loopRT
	root      *loopRT
	qualified map[qualKey]*Qualified
	mapped    map[mapKey]*occSet
	records   []*recordRT
	totals    []*totalRT
	terms     map[qualKey][]termRT
	loopCount map[string][]countRT
	segCount  map[qualKey][]countRT
	envSegs   map[string]bool
	strict    bool
}

// Layout returns the layout the parser was compiled from.
func (p *Parser) Layout() *Layout { return p.layout }

// RecordType is one record type a parser emits, with its column names in
// order.
type RecordType struct {
	Name       string
	ObjectType string
	Columns    []string
}

// RecordTypes returns the record types the parser emits, in layout order.
func (p *Parser) RecordTypes() []RecordType {
	out := make([]RecordType, 0, len(p.records))
	for _, r := range p.records {
		cols := make([]string, len(r.cols))
		for i, c := range r.cols {
			cols[i] = c.def.Name
		}
		out = append(out, RecordType{Name: r.def.Name, ObjectType: r.def.ObjectType, Columns: cols})
	}
	return out
}

// NewParser validates a layout file and compiles it. The parser is nil when a
// finding is an error; the findings include the warnings either way.
func NewParser(content []byte) (*Parser, []wsvalidate.Finding) {
	if fs := validateSchema(content); len(fs) > 0 {
		return nil, fs
	}
	l, err := DecodeLayout(content)
	if err != nil {
		return nil, []wsvalidate.Finding{{Severity: wsvalidate.Error, Code: "decode", Message: err.Error()}}
	}
	return compileLayout(l)
}

// compileLayout makes the checks the schema cannot, and builds the parser when
// none fails.
func compileLayout(l *Layout) (*Parser, []wsvalidate.Finding) {
	c := &checker{}
	p := &Parser{
		layout:    l,
		loops:     map[string]*loopRT{},
		qualified: map[qualKey]*Qualified{},
		mapped:    map[mapKey]*occSet{},
		terms:     map[qualKey][]termRT{},
		loopCount: map[string][]countRT{},
		segCount:  map[qualKey][]countRT{},
		envSegs:   map[string]bool{},
		strict:    l.Controls.ElementFaults == FaultsReject,
	}
	if l.FormatVersion != FormatVersion {
		c.errorf("format_version", "/formatVersion", "formatVersion is %d; this parser reads %d", l.FormatVersion, FormatVersion)
	}
	p.checkSegments(c)
	p.checkEnvelope(c)
	p.checkIdentityAndSyntax(c)
	p.checkLoops(c)
	if !c.failed() {
		p.checkQualified(c)
		p.checkRecords(c)
		p.checkTotals(c)
	}
	if c.failed() {
		return nil, c.findings
	}
	return p, c.findings
}

func (p *Parser) checkSegments(c *checker) {
	ids := sortedKeys(p.layout.Segments)
	for _, id := range ids {
		s := p.layout.Segments[id]
		for i, e := range s.Elements {
			path := ptr("segments", id, "elements", i)
			checkField(c, path, e.Type, e.Min, e.Max)
			for j, comp := range e.Components {
				checkField(c, ptr("segments", id, "elements", i, "components", j), comp.Type, comp.Min, comp.Max)
			}
		}
	}
}

func (p *Parser) envelopeLevels() []struct {
	name  string
	level *EnvelopeLevel
} {
	env := &p.layout.Envelope
	out := []struct {
		name  string
		level *EnvelopeLevel
	}{{LevelInterchange, &env.Interchange}}
	if env.Group != nil {
		out = append(out, struct {
			name  string
			level *EnvelopeLevel
		}{LevelGroup, env.Group})
	}
	return append(out, struct {
		name  string
		level *EnvelopeLevel
	}{LevelTransaction, &env.Transaction})
}

func (p *Parser) envelopeLevel(name string) *EnvelopeLevel {
	for _, lv := range p.envelopeLevels() {
		if lv.name == name {
			return lv.level
		}
	}
	return nil
}

func (p *Parser) checkEnvelope(c *checker) {
	l := p.layout
	seen := map[string]string{}
	for _, lv := range p.envelopeLevels() {
		base := ptr("envelope", lv.name)
		for _, side := range []struct{ key, id string }{{"header", lv.level.Header}, {"trailer", lv.level.Trailer}} {
			path := base + "/" + side.key
			if c.segment(l, side.id, path) == nil {
				continue
			}
			if other, dup := seen[side.id]; dup {
				c.errorf("envelope", path, "segment %q is also the %s; every envelope segment must be distinct", side.id, other)
			}
			seen[side.id] = lv.name + " " + side.key
			p.envSegs[side.id] = true
		}
		if cn := lv.level.ControlNumber; cn != nil {
			c.element(l, lv.level.Header, cn.Header, 0, base+"/controlNumber/header")
			c.element(l, lv.level.Trailer, cn.Trailer, 0, base+"/controlNumber/trailer")
		}
		if lv.level.Count > 0 {
			c.element(l, lv.level.Trailer, lv.level.Count, 0, base+"/count")
		}
	}
}

func (p *Parser) checkIdentityAndSyntax(c *checker) {
	l := p.layout
	headers := map[string]bool{}
	for _, lv := range p.envelopeLevels() {
		headers[lv.level.Header] = true
	}
	for _, at := range []struct {
		key string
		ref ElementRef
	}{{"transactionAt", l.Identity.TransactionAt}, {"versionAt", l.Identity.VersionAt}} {
		path := "/identity/" + at.key
		if !headers[at.ref.Segment] {
			c.errorf("identity", path+"/segment", "segment %q is not an envelope header; the identity is read from one", at.ref.Segment)
			continue
		}
		c.element(l, at.ref.Segment, at.ref.Element, 0, path+"/element")
	}
	// A composite or repeating element needs its separator located, or the
	// parser would read its value whole (Locator, Syntax).
	composite, repeats := "", ""
	for _, id := range sortedKeys(l.Segments) {
		for i, e := range l.Segments[id].Elements {
			if len(e.Components) > 0 && composite == "" {
				composite = ptr("segments", id, "elements", i)
			}
			if e.Repeats && repeats == "" {
				repeats = ptr("segments", id, "elements", i)
			}
		}
	}
	if composite != "" && l.Syntax.ComponentSeparator == nil {
		c.errorf("separator", "/syntax", "%s is a composite element, so syntax must locate the componentSeparator", composite)
	}
	if repeats != "" && l.Syntax.RepetitionSeparator == nil {
		c.errorf("separator", "/syntax", "%s repeats, so syntax must locate the repetitionSeparator", repeats)
	}
	header := l.Envelope.Interchange.Header
	values := map[string]string{}
	offsets := map[int]string{}
	for _, loc := range []struct {
		key string
		loc *Locator
	}{{"elementSeparator", &l.Syntax.ElementSeparator}, {"componentSeparator", l.Syntax.ComponentSeparator},
		{"repetitionSeparator", l.Syntax.RepetitionSeparator}, {"segmentTerminator", &l.Syntax.SegmentTerminator}} {
		if loc.loc == nil {
			continue
		}
		path := "/syntax/" + loc.key
		switch {
		case loc.loc.Offset != nil:
			if *loc.loc.Offset < len(header) {
				c.errorf("separator", path+"/offset", "offset %d is inside the header's segment identifier %q", *loc.loc.Offset, header)
			}
			if other, dup := offsets[*loc.loc.Offset]; dup {
				c.errorf("separator", path+"/offset", "offset %d is also where the %s is", *loc.loc.Offset, other)
			}
			offsets[*loc.loc.Offset] = loc.key
		case loc.loc.Element > 0:
			e := c.element(l, header, loc.loc.Element, 0, path+"/element")
			if e != nil && (e.Repeats || len(e.Components) > 0) {
				c.errorf("separator", path+"/element", "element %d of %q carries a separator and cannot repeat or be a composite", loc.loc.Element, header)
			}
		case loc.loc.Value != "":
			if v := loc.loc.Value; len(v) != 1 || v[0] >= 0x80 || isAlnum(v[0]) {
				c.errorf("separator", path+"/value", "%q is not one ASCII character other than a letter or digit; a separator is one byte", v)
			}
			if other, dup := values[loc.loc.Value]; dup {
				c.errorf("separator", path+"/value", "%q is also the %s", loc.loc.Value, other)
			}
			values[loc.loc.Value] = loc.key
		}
	}
}

func (p *Parser) checkLoops(c *checker) {
	l := p.layout
	for i, d := range l.Loops {
		if _, dup := p.loops[d.ID]; dup {
			c.errorf("duplicate_id", ptr("loops", i, "id"), "loop %q is declared twice", d.ID)
			continue
		}
		rt := &loopRT{def: d, index: i, members: map[string]bool{}}
		p.loops[d.ID] = rt
		p.loopList = append(p.loopList, rt)
	}
	trailer := l.Envelope.Transaction.Trailer
	for _, rt := range p.loopList {
		d, base := rt.def, ptr("loops", rt.index)
		if d.Parent == "" {
			if p.root != nil {
				c.errorf("root_loop", base, "loops %q and %q both have no parent; the loop tree has one root", p.root.id(), d.ID)
				continue
			}
			p.root = rt
			if d.Segment != l.Envelope.Transaction.Header {
				c.errorf("root_loop", base+"/segment", "the root loop opens with %q; it must open with the transaction header %q",
					d.Segment, l.Envelope.Transaction.Header)
			}
			if d.Qualifier != nil || d.Hierarchy != nil || d.Min != 0 || d.Max != 0 {
				c.errorf("root_loop", base, "the root loop is the transaction: it takes no qualifier, hierarchy, min or max")
			}
		} else {
			parent := p.loops[d.Parent]
			if parent == nil {
				c.errorf("unknown_loop", base+"/parent", "loop %q has parent %q, which is not a loop", d.ID, d.Parent)
			} else {
				rt.parent = parent
				parent.children = append(parent.children, rt)
			}
			if p.envSegs[d.Segment] {
				c.errorf("envelope", base+"/segment", "loop %q opens with the envelope segment %q", d.ID, d.Segment)
			}
		}
		c.segment(l, d.Segment, base+"/segment")
		for j, m := range d.Segments {
			mp := ptr("loops", rt.index, "segments", j)
			if c.segment(l, m, mp) == nil {
				continue
			}
			switch {
			case m == d.Segment:
				c.errorf("loop_member", mp, "segment %q opens loop %q and cannot also be its member: every occurrence would open a new instance", m, d.ID)
			case p.envSegs[m] && !(d.Parent == "" && m == trailer):
				c.errorf("envelope", mp, "loop %q lists the envelope segment %q", d.ID, m)
			}
			rt.members[m] = true
		}
		if q := d.Qualifier; q != nil {
			c.element(l, d.Segment, q.Element, q.Component, base+"/qualifier")
			rt.qualVals = map[string]bool{}
			for _, v := range q.Values {
				rt.qualVals[v] = true
			}
		}
		if h := d.Hierarchy; h != nil {
			c.element(l, d.Segment, h.ID, 0, base+"/hierarchy/id")
			c.element(l, d.Segment, h.Parent, 0, base+"/hierarchy/parent")
			if h.ID == h.Parent {
				c.errorf("hierarchy", base+"/hierarchy", "a level's own identifier and its parent's are in the same element %d", h.ID)
			}
		}
		if d.Max > 0 && d.Min > d.Max {
			c.errorf("loop_repeat", base, "min %d is greater than max %d", d.Min, d.Max)
		}
	}
	if p.root == nil {
		c.errorf("root_loop", "/loops", "no loop is the root: one loop must have no parent and open with the transaction header")
		return
	}
	// Every loop reaches the root: a parent cycle is detached from it.
	for _, rt := range p.loopList {
		seen := map[*loopRT]bool{}
		for q := rt; q != nil && q != p.root; q = q.parent {
			if seen[q] {
				c.errorf("loop_cycle", ptr("loops", rt.index, "parent"), "loop %q is in a parent cycle", rt.id())
				break
			}
			seen[q] = true
		}
	}
	if c.failed() {
		return
	}
	p.checkDistinguishable(c)
}

// onOnePath reports whether instances of a and b can be open at once: one is
// the other or its ancestor.
func onOnePath(a, b *loopRT) bool {
	return a == b || a.isAncestorOf(b) || b.isAncestorOf(a)
}

// checkDistinguishable checks the segments the walk could read two ways.
//
// A segment opens a loop when that loop's parent is open, and the walk
// (place) asks the open loops from the innermost outwards, each for a child it
// opens and then for a member. So two loops opening with one segment compete
// whenever their parents can be open at once, which is when one parent is the
// other or its ancestor: siblings, a loop and its child, a grandchild and its
// grandparent, a descendant and a later sibling of its ancestor. Every such
// pair must carry qualifiers on one element with disjoint values (an error
// otherwise). A member of loop M that an unqualified loop opens, under M or
// under a descendant of M, is captured by that loop whenever its parent is
// open (an error: never read as a member when the parent is M itself). A
// member of M that opens a loop under one of M's ancestors keeps that loop
// from opening while M is open (a warning, which a layout may intend).
//
// Until 2026-12-04 the first check compared a loop with its children and
// later siblings only, and missed the grandparent and the ancestor's sibling.
func (p *Parser) checkDistinguishable(c *checker) {
	for i, a := range p.loopList {
		if a == p.root {
			continue
		}
		for _, b := range p.loopList[i+1:] {
			if b == p.root || a.def.Segment != b.def.Segment || !onOnePath(a.parent, b.parent) {
				continue
			}
			if !qualifiersDisjoint(a.def.Qualifier, b.def.Qualifier) {
				c.errorf("indistinguishable_loops", ptr("loops", b.index),
					"loops %q (under %q) and %q (under %q) both open with %q and can be open at once, and no qualifier on one element with disjoint values tells them apart",
					a.id(), a.parent.id(), b.id(), b.parent.id(), a.def.Segment)
			}
		}
	}
	for _, m := range p.loopList {
		members := make([]string, 0, len(m.members))
		for s := range m.members {
			members = append(members, s)
		}
		slices.Sort(members)
		for _, s := range members {
			for _, other := range p.loopList {
				if other == p.root || other.def.Segment != s {
					continue
				}
				switch {
				case other.parent == m && other.def.Qualifier == nil:
					c.errorf("unreachable_member", ptr("loops", m.index, "segments"),
						"segment %q is a member of loop %q and opens its child loop %q with no qualifier, so it is never read as a member",
						s, m.id(), other.id())
				case m.isAncestorOf(other.parent) && other.def.Qualifier == nil:
					c.errorf("captured_member", ptr("loops", m.index, "segments"),
						"segment %q is a member of loop %q and opens loop %q under %q with no qualifier, so it is read as %q whenever a %q is open",
						s, m.id(), other.id(), other.parent.id(), other.id(), other.parent.id())
				case other.parent.isAncestorOf(m):
					c.warnf("shadowed_opener", ptr("loops", m.index, "segments"),
						"segment %q is a member of loop %q and opens loop %q; while %q is open, %q is read as its member",
						s, m.id(), other.id(), m.id(), s)
				}
			}
		}
	}
}

func qualifiersDisjoint(a, b *LoopQualifier) bool {
	if a == nil || b == nil || a.Element != b.Element || a.Component != b.Component {
		return false
	}
	for _, v := range a.Values {
		if slices.Contains(b.Values, v) {
			return false
		}
	}
	return true
}

// inLoop reports whether a segment is read in an instance of the loop.
func (p *Parser) inLoop(loop *loopRT, segment string) bool {
	return loop.def.Segment == segment || loop.members[segment] ||
		(loop == p.root && segment == p.layout.Envelope.Transaction.Trailer)
}

func (p *Parser) checkQualified(c *checker) {
	for i, q := range p.layout.Qualified {
		base := ptr("qualified", i)
		loop := p.loops[q.Loop]
		if loop == nil {
			c.errorf("unknown_loop", base+"/loop", "%q is not a loop", q.Loop)
			continue
		}
		if c.segment(p.layout, q.Segment, base+"/segment") == nil {
			continue
		}
		if !loop.members[q.Segment] {
			c.errorf("qualified", base+"/segment", "segment %q is not a member of loop %q", q.Segment, q.Loop)
			continue
		}
		c.element(p.layout, q.Segment, q.Element, q.Component, base+"/element")
		k := qualKey{q.Loop, q.Segment}
		if _, dup := p.qualified[k]; dup {
			c.errorf("duplicate_qualified", base, "segment %q in loop %q is qualified twice; one entry says which element tells its occurrences apart",
				q.Segment, q.Loop)
			continue
		}
		p.qualified[k] = q
	}
}

// checkQualifier checks a path's qualifier value against the qualified
// section: required when the segment is qualified in the loop (unless
// optional), known when given, and absent when the segment is not qualified.
func (p *Parser) checkQualifier(c *checker, loop *loopRT, segment, value, path string, optional bool) {
	q := p.qualified[qualKey{loop.id(), segment}]
	switch {
	case q == nil && value != "":
		c.errorf("qualifier", path, "segment %q is not qualified in loop %q; give no qualifier", segment, loop.id())
	case q != nil && value == "" && !optional:
		c.errorf("qualifier", path, "segment %q is qualified in loop %q; name the qualifier value of the occurrence", segment, loop.id())
	case q != nil && value != "" && !slices.Contains(q.Values, value):
		c.errorf("qualifier", path, "%q is not one of the qualifier values of %q in loop %q (%v)", value, segment, loop.id(), q.Values)
	}
}

// relate resolves a path's loop against the record's loop.
func (p *Parser) relate(c *checker, rec *loopRT, target *loopRT, path string) (int, []*loopRT, bool) {
	switch {
	case target == rec:
		return relSelf, nil, true
	case target.isAncestorOf(rec):
		return relAncestor, nil, true
	case rec.isAncestorOf(target):
		var chain []*loopRT
		for q := target; q != rec; q = q.parent {
			if q.def.Max != 1 {
				c.errorf("column_path", path, "loop %q is below %q and may repeat (max %d); a record at %q cannot pick one of its instances",
					q.id(), rec.id(), q.def.Max, rec.id())
				return 0, nil, false
			}
			chain = append([]*loopRT{q}, chain...)
		}
		for _, q := range chain {
			q.retain = true
		}
		return relDescendant, chain, true
	}
	c.errorf("column_path", path, "loop %q is neither the record's loop %q, an ancestor of it, nor a descendant", target.id(), rec.id())
	return 0, nil, false
}

func (p *Parser) mark(loop, segment, qualifier string, occurrence int, all bool) {
	k := mapKey{loop, segment, qualifier}
	s := p.mapped[k]
	if s == nil {
		s = &occSet{idx: map[int]bool{}}
		p.mapped[k] = s
	}
	if all {
		s.all = true
	} else {
		s.idx[max(occurrence, 1)] = true
	}
}

func (p *Parser) checkRecords(c *checker) {
	names := map[string]bool{}
	for i, d := range p.layout.Records {
		base := ptr("records", i)
		if names[d.Name] {
			c.errorf("duplicate_id", base+"/name", "record %q is declared twice", d.Name)
		}
		names[d.Name] = true
		if d.Name == ReservedRecordName {
			c.errorf("reserved_name", base+"/name", "%q is reserved: the control report is written as %s and %s beside the records",
				d.Name, ControlReportJSON, ControlReportCSV)
		}
		loop := p.loops[d.Loop]
		if loop == nil {
			c.errorf("unknown_loop", base+"/loop", "%q is not a loop", d.Loop)
			continue
		}
		rec := &recordRT{def: d, index: i, loop: loop, each: d.Each}
		if e := d.Each; e != nil {
			ep := base + "/each"
			if p.inLoop(loop, e.Segment) && e.Segment != loop.def.Segment {
				p.checkQualifier(c, loop, e.Segment, e.Qualifier, ep+"/qualifier", true)
				q := e.Qualifier
				if q == "" && p.qualified[qualKey{loop.id(), e.Segment}] != nil {
					q = anyQualifier
				}
				p.mark(loop.id(), e.Segment, q, 0, true)
			} else {
				c.errorf("each", ep+"/segment", "segment %q is not a member of loop %q", e.Segment, loop.id())
			}
			if g := e.Groups; g != nil {
				if s := p.layout.Segments[e.Segment]; s != nil && g.First+g.Size*g.Count-1 > len(s.Elements) {
					c.errorf("element_position", ep+"/groups",
						"%d groups of %d elements from element %d end at element %d; segment %q has %d",
						g.Count, g.Size, g.First, g.First+g.Size*g.Count-1, e.Segment, len(s.Elements))
				}
			}
		}
		cols := map[string]bool{}
		paths := map[string]string{}
		for j, col := range d.Columns {
			cp := ptr("records", i, "columns", j)
			if cols[col.Name] {
				c.errorf("duplicate_id", cp+"/name", "column %q is declared twice in record %q", col.Name, d.Name)
			}
			cols[col.Name] = true
			rt := p.checkColumn(c, rec, col, cp)
			if rt == nil {
				continue
			}
			if col.Normalise != nil {
				n, err := newNormaliser(col.Normalise)
				if err != nil {
					c.errorf("normalise", cp+"/normalise", "%v", err)
					continue
				}
				rt.norm = n
			}
			rec.cols = append(rec.cols, rt)
			if col.Segment != "" {
				key := fmt.Sprintf("%s|%s|%s|%d|%d|%d|%d", rt.loop.id(), col.Segment, col.Qualifier, col.Occurrence, col.Element, col.Component, col.Repetition)
				if other, dup := paths[key]; dup {
					c.warnf("duplicate_path", cp, "column %q reads the same value as column %q", col.Name, other)
				}
				paths[key] = col.Name
			}
		}
		p.records = append(p.records, rec)
		loop.records = append(loop.records, rec)
	}
}

func (p *Parser) checkColumn(c *checker, rec *recordRT, col *ColumnDef, cp string) *columnRT {
	rt := &columnRT{def: col, loop: rec.loop}
	switch {
	case col.Generated != "":
		switch col.Generated {
		case GeneratedOccurrence:
			if rec.each == nil {
				c.errorf("generated", cp+"/generated", "an occurrence is generated only for a record with each")
			}
		case GeneratedElementGroup:
			if rec.each == nil || rec.each.Groups == nil {
				c.errorf("generated", cp+"/generated", "an element group is generated only for a record with each.groups")
			}
		case GeneratedGroup:
			if p.layout.Envelope.Group == nil {
				c.errorf("generated", cp+"/generated", "the envelope has no group level")
			}
		case GeneratedInstance, GeneratedPosition:
			if col.Loop != "" {
				target := p.loops[col.Loop]
				if target == nil {
					c.errorf("unknown_loop", cp+"/loop", "%q is not a loop", col.Loop)
					return nil
				}
				rel, chain, ok := p.relate(c, rec.loop, target, cp+"/loop")
				if !ok {
					return nil
				}
				rt.loop, rt.relation, rt.chain = target, rel, chain
			}
		}
		if col.Loop != "" && col.Generated != GeneratedInstance && col.Generated != GeneratedPosition {
			c.errorf("generated", cp+"/loop", "a loop is named only for a generated instance or position")
		}
		return rt
	case col.Envelope != "":
		level := p.envelopeLevel(col.Envelope)
		if level == nil {
			c.errorf("envelope", cp+"/envelope", "the envelope has no %s level", col.Envelope)
			return nil
		}
		rt.element = c.element(p.layout, level.Header, col.Element, col.Component, cp+"/element")
		p.checkRepetition(c, rt.element, col, cp)
		return rt
	case col.GroupElement > 0:
		if rec.each == nil || rec.each.Groups == nil {
			c.errorf("column_path", cp+"/groupElement", "a group element is read only in a record with each.groups")
			return nil
		}
		if col.GroupElement > rec.each.Groups.Size {
			c.errorf("element_position", cp+"/groupElement", "group element %d is outside groups of %d elements",
				col.GroupElement, rec.each.Groups.Size)
			return nil
		}
		rt.groups = rec.each.Groups
		return rt
	}
	if col.Loop != "" {
		target := p.loops[col.Loop]
		if target == nil {
			c.errorf("unknown_loop", cp+"/loop", "%q is not a loop", col.Loop)
			return nil
		}
		rel, chain, ok := p.relate(c, rec.loop, target, cp+"/loop")
		if !ok {
			return nil
		}
		rt.loop, rt.relation, rt.chain = target, rel, chain
	}
	if c.segment(p.layout, col.Segment, cp+"/segment") == nil {
		return nil
	}
	if !p.inLoop(rt.loop, col.Segment) {
		c.errorf("column_path", cp+"/segment", "segment %q is not read in loop %q (neither its opening segment nor a member)",
			col.Segment, rt.loop.id())
		return nil
	}
	rt.element = c.element(p.layout, col.Segment, col.Element, col.Component, cp+"/element")
	p.checkRepetition(c, rt.element, col, cp)
	if col.Segment == rt.loop.def.Segment || (rt.loop == p.root && col.Segment == p.layout.Envelope.Transaction.Trailer) {
		if col.Qualifier != "" || col.Occurrence > 1 {
			c.errorf("column_path", cp, "segment %q occurs once in an instance of loop %q; give no qualifier or occurrence",
				col.Segment, rt.loop.id())
			return nil
		}
		p.mark(rt.loop.id(), col.Segment, "", 1, false)
		return rt
	}
	isEach := rec.each != nil && rt.loop == rec.loop && col.Segment == rec.each.Segment && col.Occurrence == 0
	if isEach {
		if col.Qualifier != "" {
			c.errorf("column_path", cp+"/qualifier", "column reads the record's each segment %q, whose occurrence is the record's; give no qualifier",
				col.Segment)
			return nil
		}
		rt.eachSegment = true
		return rt
	}
	p.checkQualifier(c, rt.loop, col.Segment, col.Qualifier, cp+"/qualifier", false)
	p.mark(rt.loop.id(), col.Segment, col.Qualifier, col.Occurrence, false)
	return rt
}

func (p *Parser) checkRepetition(c *checker, e *ElementDef, col *ColumnDef, cp string) {
	if e != nil && col.Repetition > 1 && !e.Repeats {
		c.errorf("column_path", cp+"/repetition", "element %d does not repeat; there is no repetition %d", col.Element, col.Repetition)
	}
}

func (p *Parser) checkTotals(c *checker) {
	names := map[string]bool{}
	for i, d := range p.layout.Controls.Totals {
		base := ptr("controls", "totals", i)
		if names[d.Name] {
			c.errorf("duplicate_id", base+"/name", "control %q is declared twice", d.Name)
		}
		names[d.Name] = true
		scope := p.root
		if d.Scope != "" {
			if scope = p.loops[d.Scope]; scope == nil {
				c.errorf("unknown_loop", base+"/scope", "%q is not a loop", d.Scope)
				continue
			}
		}
		t := &totalRT{def: d, index: i, scope: scope}
		within := func(loop *loopRT) bool { return loop == scope || scope.isAncestorOf(loop) }
		for j, term := range d.Sum {
			tp := ptr("controls", "totals", i, "sum", j)
			loop := p.loops[term.Loop]
			switch {
			case loop == nil:
				c.errorf("unknown_loop", tp+"/loop", "%q is not a loop", term.Loop)
				continue
			case !within(loop):
				c.errorf("control_path", tp+"/loop", "loop %q is not %q or below it, so it is not summed in an instance of the scope",
					term.Loop, scope.id())
				continue
			}
			if c.segment(p.layout, term.Segment, tp+"/segment") == nil {
				continue
			}
			if !p.inLoop(loop, term.Segment) {
				c.errorf("control_path", tp+"/segment", "segment %q is not read in loop %q", term.Segment, term.Loop)
				continue
			}
			p.checkQualifier(c, loop, term.Segment, term.Qualifier, tp+"/qualifier", true)
			c.element(p.layout, term.Segment, term.Element, term.Component, tp+"/element")
			sign := term.Sign
			if sign == 0 {
				sign = 1
			}
			k := qualKey{loop.id(), term.Segment}
			p.terms[k] = append(p.terms[k], termRT{total: t, term: term, sign: sign})
		}
		if cd := d.Count; cd != nil {
			cp := base + "/count"
			loop := p.loops[cd.Loop]
			switch {
			case loop == nil:
				c.errorf("unknown_loop", cp+"/loop", "%q is not a loop", cd.Loop)
			case cd.Segment == "" && !scope.isAncestorOf(loop):
				c.errorf("control_path", cp+"/loop", "loop %q is not below %q, so its instances are not counted in one", cd.Loop, scope.id())
			case cd.Segment == "":
				p.loopCount[loop.id()] = append(p.loopCount[loop.id()], countRT{total: t, def: cd})
			case !within(loop):
				c.errorf("control_path", cp+"/loop", "loop %q is not %q or below it", cd.Loop, scope.id())
			case c.segment(p.layout, cd.Segment, cp+"/segment") == nil:
			case !p.inLoop(loop, cd.Segment):
				c.errorf("control_path", cp+"/segment", "segment %q is not read in loop %q", cd.Segment, cd.Loop)
			default:
				p.checkQualifier(c, loop, cd.Segment, cd.Qualifier, cp+"/qualifier", true)
				k := qualKey{loop.id(), cd.Segment}
				p.segCount[k] = append(p.segCount[k], countRT{total: t, def: cd})
			}
		}
		tp := base + "/total"
		if d.Total.Loop != "" && d.Total.Loop != scope.id() {
			c.errorf("control_path", tp+"/loop", "the sender's total is read in the scope's instance, loop %q", scope.id())
			continue
		}
		if c.segment(p.layout, d.Total.Segment, tp+"/segment") == nil {
			continue
		}
		if !p.inLoop(scope, d.Total.Segment) {
			c.errorf("control_path", tp+"/segment", "segment %q is not read in loop %q", d.Total.Segment, scope.id())
			continue
		}
		e := c.element(p.layout, d.Total.Segment, d.Total.Element, d.Total.Component, tp+"/element")
		col := &ColumnDef{Name: d.Name, Path: d.Total}
		// The same checks as a column's path (checkColumn): a total that can
		// never be read would make an optional control absent for ever.
		p.checkRepetition(c, e, col, tp)
		if d.Total.Segment == scope.def.Segment || (scope == p.root && d.Total.Segment == p.layout.Envelope.Transaction.Trailer) {
			if d.Total.Qualifier != "" || d.Total.Occurrence > 1 {
				c.errorf("control_path", tp, "segment %q occurs once in an instance of loop %q; give no qualifier or occurrence",
					d.Total.Segment, scope.id())
				continue
			}
		} else {
			p.checkQualifier(c, scope, d.Total.Segment, d.Total.Qualifier, tp+"/qualifier", false)
		}
		t.total = &columnRT{def: col, loop: scope, relation: relSelf, element: e}
		p.totals = append(p.totals, t)
		scope.totals = append(scope.totals, t)
	}
}
