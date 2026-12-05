package segmented

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// LayoutSuffix ends the name of every layout file. It names what the file is,
// a layout of a segmented EDI transaction, and no other file type's suffix is
// a suffix of it or has it as a suffix. A layout is JSON, so the name ends
// `.json` and every JSON tool reads it.
const LayoutSuffix = ".edilayout.json"

// FormatVersion is the layout format this package reads. A layout declares it
// in `formatVersion`, so that a later format can be told apart.
const FormatVersion = 1

// Layout is one layout file: the description of one transaction at one version,
// which is all the parser knows about the standard the file follows. Its eight
// sections are documented on their types and in the format reference
// (docs/src/content/docs/developer/engine/segmented-edi-layout.md).
type Layout struct {
	FormatVersion int                    `json:"formatVersion"`
	Description   string                 `json:"description,omitempty"`
	Identity      Identity               `json:"identity"`
	Syntax        Syntax                 `json:"syntax"`
	Envelope      Envelope               `json:"envelope"`
	Segments      map[string]*SegmentDef `json:"segments"`
	Loops         []*LoopDef             `json:"loops"`
	Qualified     []*Qualified           `json:"qualified,omitempty"`
	Records       []*RecordDef           `json:"records"`
	Controls      Controls               `json:"controls"`
}

// Identity names the transaction and version the layout describes, and where
// an envelope header carries each. The parser selects a layout by the two
// values, and refuses a transaction whose values differ.
type Identity struct {
	Transaction   string     `json:"transaction"`
	Version       string     `json:"version"`
	TransactionAt ElementRef `json:"transactionAt"`
	VersionAt     ElementRef `json:"versionAt"`
}

// ElementRef is an element of a segment, by 1-based position.
type ElementRef struct {
	Segment string `json:"segment"`
	Element int    `json:"element"`
}

// Syntax says where the interchange header carries the separators.
type Syntax struct {
	ElementSeparator    Locator  `json:"elementSeparator"`
	ComponentSeparator  *Locator `json:"componentSeparator,omitempty"`
	RepetitionSeparator *Locator `json:"repetitionSeparator,omitempty"`
	SegmentTerminator   Locator  `json:"segmentTerminator"`
}

// Locator finds one separator character: at a 0-based Offset from the start of
// the interchange header, as the value of the header's 1-based Element, or as
// a fixed Value. Exactly one is set.
type Locator struct {
	Offset  *int   `json:"offset,omitempty"`
	Element int    `json:"element,omitempty"`
	Value   string `json:"value,omitempty"`
}

// Envelope names the control segments of the three envelope levels. Group is
// optional: a standard with no functional group puts its transactions directly
// in the interchange.
type Envelope struct {
	Interchange EnvelopeLevel  `json:"interchange"`
	Group       *EnvelopeLevel `json:"group,omitempty"`
	Transaction EnvelopeLevel  `json:"transaction"`
}

// EnvelopeLevel is one level's header and trailer segments, the elements that
// carry its control number in each, and the trailer element that carries its
// count. What a level counts is fixed: an interchange counts its groups (its
// transactions when there is no group level), a group its transactions, and a
// transaction its segments, header and trailer included.
type EnvelopeLevel struct {
	Header        string            `json:"header"`
	Trailer       string            `json:"trailer"`
	ControlNumber *ControlNumberRef `json:"controlNumber,omitempty"`
	Count         int               `json:"count,omitempty"`
}

// ControlNumberRef is the header element and the trailer element that carry
// the same control number.
type ControlNumberRef struct {
	Header  int `json:"header"`
	Trailer int `json:"trailer"`
}

// SegmentDef is a segment's elements, in position order: Elements[0] is
// element 1.
type SegmentDef struct {
	Description string        `json:"description,omitempty"`
	Elements    []*ElementDef `json:"elements"`
}

// ElementDef is one element. Repeats says the element may carry several
// values separated by the repetition separator; Components, that its value is
// a composite separated by the component separator. Neither separator is
// applied to an element that does not declare it.
type ElementDef struct {
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Type        string          `json:"type,omitempty"`
	Min         int             `json:"min,omitempty"`
	Max         int             `json:"max,omitempty"`
	Required    bool            `json:"required,omitempty"`
	Repeats     bool            `json:"repeats,omitempty"`
	Components  []*ComponentDef `json:"components,omitempty"`
}

// ComponentDef is one component of a composite element.
type ComponentDef struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type,omitempty"`
	Min         int    `json:"min,omitempty"`
	Max         int    `json:"max,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// The element types. A numeric length excludes a leading minus sign and the
// decimal point.
const (
	TypeString  = "string"
	TypeID      = "id"
	TypeInteger = "integer"
	TypeDecimal = "decimal"
	TypeDate    = "date"
	TypeTime    = "time"
)

// LoopDef is one loop of the loop tree. The root loop has no Parent and opens
// with the transaction header. Every other loop opens with Segment, under an
// instance of Parent, and when Qualifier is set only when the qualifier
// element's value is one of its values. Segments are the loop's other
// segments. Min and Max bound the instances under one parent instance; Max 0
// is unbounded. Hierarchy, for a hierarchical transaction, names the opening
// segment's elements carrying the level's own identifier and its parent's.
type LoopDef struct {
	ID          string         `json:"id"`
	Description string         `json:"description,omitempty"`
	Parent      string         `json:"parent,omitempty"`
	Segment     string         `json:"segment"`
	Qualifier   *LoopQualifier `json:"qualifier,omitempty"`
	Min         int            `json:"min,omitempty"`
	Max         int            `json:"max,omitempty"`
	Segments    []string       `json:"segments,omitempty"`
	Hierarchy   *Hierarchy     `json:"hierarchy,omitempty"`
}

// LoopQualifier is the element (and component, when the element is a
// composite) of a loop's opening segment whose value selects the loop.
type LoopQualifier struct {
	Element   int      `json:"element"`
	Component int      `json:"component,omitempty"`
	Values    []string `json:"values"`
}

// Hierarchy names the opening segment's elements carrying a hierarchical
// level's own identifier and its parent level's identifier.
type Hierarchy struct {
	ID     int `json:"id"`
	Parent int `json:"parent"`
}

// Qualified says that within Loop, Segment repeats and each occurrence is told
// apart by the value of its Element (and Component). Values are the qualifier
// values the layout knows; a record column selects an occurrence by one of
// them.
type Qualified struct {
	Loop        string   `json:"loop"`
	Segment     string   `json:"segment"`
	Element     int      `json:"element"`
	Component   int      `json:"component,omitempty"`
	Values      []string `json:"values"`
	Description string   `json:"description,omitempty"`
}

// RecordDef is one flat record type: one record per completed instance of
// Loop, or, with Each, one per occurrence of a segment in that instance, or
// per element group in that occurrence. ObjectType is what the flattened file
// is registered as.
type RecordDef struct {
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Loop        string       `json:"loop"`
	ObjectType  string       `json:"objectType"`
	Each        *Each        `json:"each,omitempty"`
	Columns     []*ColumnDef `json:"columns"`
}

// Each makes a record per occurrence of Segment in the record's loop instance,
// of one qualifier value when Qualifier is set. With Groups, per non-empty
// element group of each occurrence.
type Each struct {
	Segment   string  `json:"segment"`
	Qualifier string  `json:"qualifier,omitempty"`
	Groups    *Groups `json:"groups,omitempty"`
}

// Groups are Count groups of Size consecutive elements, the first at element
// First: elements First to First+Size-1, then the next Size, and so on.
type Groups struct {
	First int `json:"first"`
	Size  int `json:"size"`
	Count int `json:"count"`
}

// Path is where a value is read: the Occurrence (1-based, default 1) of
// Segment, of the Qualifier value when the segment is qualified in Loop, in
// the instance of Loop the record is emitted with, then its Element, Component
// and Repetition (1-based, default 1). Loop defaults to the record's loop, or
// for a control to its scope.
type Path struct {
	Loop       string `json:"loop,omitempty"`
	Segment    string `json:"segment,omitempty"`
	Qualifier  string `json:"qualifier,omitempty"`
	Occurrence int    `json:"occurrence,omitempty"`
	Element    int    `json:"element,omitempty"`
	Component  int    `json:"component,omitempty"`
	Repetition int    `json:"repetition,omitempty"`
}

// ColumnDef is one column of a record: a Path, an element of an Envelope
// level's header, an element of the current element group (GroupElement), or
// a Generated value.
type ColumnDef struct {
	Name         string     `json:"name"`
	Description  string     `json:"description,omitempty"`
	Envelope     string     `json:"envelope,omitempty"`
	GroupElement int        `json:"groupElement,omitempty"`
	Generated    string     `json:"generated,omitempty"`
	Normalise    *Normalise `json:"normalise,omitempty"`
	Path
}

// Normalise rewrites a column's value so that the flattened file meets its
// reader's contract. Date is the input pattern of a date, written with YYYY
// (or CCYY), YY, MM and DD and literal characters, and the output is
// YYYY-MM-DD; a two-digit year is 20YY below 50 and 19YY from 50. Decimal
// writes a number in canonical form: no leading zeros, a zero
// before a bare decimal point and no trailing point. ImpliedDecimals reads an
// integer as having that many implied decimal places ("1250" with 2 is
// "12.50") and implies Decimal. Negate flips the sign of a number. A number
// may carry a leading minus and never a plus, as everywhere in this package
// (element types, totals). Year 0000 is not a date. A value
// that cannot be normalised is written empty and counted in the report's
// element faults, under its record and column.
type Normalise struct {
	Date            string `json:"date,omitempty"`
	Decimal         bool   `json:"decimal,omitempty"`
	ImpliedDecimals int    `json:"impliedDecimals,omitempty"`
	Negate          bool   `json:"negate,omitempty"`
}

// The generated column values.
const (
	// GeneratedTransaction is the transaction's 1-based ordinal in the file.
	GeneratedTransaction = "transaction"
	// GeneratedGroup is the functional group's 1-based ordinal in the file.
	GeneratedGroup = "group"
	// GeneratedInstance is the 1-based ordinal of the loop instance (the
	// column's loop, default the record's) among that loop's instances in the
	// transaction.
	GeneratedInstance = "instance"
	// GeneratedPosition is the 1-based position of the loop instance (the
	// column's loop, default the record's) among its parent instance's
	// instances of that loop: with one such column per enclosing loop, a child
	// record names its parents without relying on file order.
	GeneratedPosition = "position"
	// GeneratedOccurrence is the 1-based ordinal of the Each occurrence.
	GeneratedOccurrence = "occurrence"
	// GeneratedElementGroup is the 1-based ordinal of the element group.
	GeneratedElementGroup = "elementGroup"
)

// The envelope levels, as a column's Envelope names them.
const (
	LevelInterchange = "interchange"
	LevelGroup       = "group"
	LevelTransaction = "transaction"
)

// Controls are the totals the parser reconciles beyond the envelope's, and
// what an element fault does: "report" (the default) counts it in the report,
// "reject" rejects the file.
type Controls struct {
	ElementFaults string      `json:"elementFaults,omitempty"`
	Totals        []*TotalDef `json:"totals,omitempty"`
}

// The element fault policies.
const (
	FaultsReport = "report"
	FaultsReject = "reject"
)

// TotalDef compares, for every instance of Scope (default the root loop), a
// value the sender gave (Total, read in that instance) with one the parser
// computes in it: the Sum of the Terms over the instance and its descendants,
// or a Count of loop instances or segment occurrences. A missing Total fails
// the control unless Optional.
type TotalDef struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Scope       string    `json:"scope,omitempty"`
	Sum         []*Term   `json:"sum,omitempty"`
	Count       *CountDef `json:"count,omitempty"`
	Total       Path      `json:"total"`
	Optional    bool      `json:"optional,omitempty"`
}

// Term is one element summed by a total, over every occurrence of Segment (of
// Qualifier, when set) in every instance of Loop. Sign is 1 (the default) or
// -1.
type Term struct {
	Loop      string `json:"loop"`
	Segment   string `json:"segment"`
	Qualifier string `json:"qualifier,omitempty"`
	Element   int    `json:"element"`
	Component int    `json:"component,omitempty"`
	Sign      int    `json:"sign,omitempty"`
}

// CountDef counts the instances of Loop, or with Segment the occurrences of
// Segment (of Qualifier, when set) in instances of Loop.
type CountDef struct {
	Loop      string `json:"loop"`
	Segment   string `json:"segment,omitempty"`
	Qualifier string `json:"qualifier,omitempty"`
}

// DecodeLayout reads a layout strictly: an unknown field is an error, because
// a misspelt key in a layout would otherwise be a mapping silently dropped.
// It does not validate; ValidateLayout does.
func DecodeLayout(content []byte) (*Layout, error) {
	dec := json.NewDecoder(bytes.NewReader(content))
	dec.DisallowUnknownFields()
	var l Layout
	if err := dec.Decode(&l); err != nil {
		return nil, fmt.Errorf("decoding layout: %w", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("decoding layout: content after the layout object")
	}
	return &l, nil
}

// Key is a layout's version key: its transaction and version.
func (l *Layout) Key() string {
	return l.Identity.Transaction + "/" + l.Identity.Version
}
