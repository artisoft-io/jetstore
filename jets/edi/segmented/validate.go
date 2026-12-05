package segmented

import (
	"embed"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// The layout's JSON Schema, public in this repository so that a layout can be
// checked by any JSON Schema tool as well as by ValidateLayout.
//
//go:embed schema/edilayout.schema.json
var schemaFS embed.FS

// SchemaFile is the schema's path inside this package.
const SchemaFile = "schema/edilayout.schema.json"

// Schema returns the layout's JSON Schema document.
func Schema() []byte {
	b, _ := schemaFS.ReadFile(SchemaFile)
	return b
}

var messagePrinter = message.NewPrinter(language.English)

// ValidateLayout is every check of one layout file, the checks the save-time
// table's row, the command-line tool and the loader all run:
//
//   - the schema;
//   - that the sections' references resolve: every loop, segment and record a
//     section names exists, and the loop tree has one root, opened by the
//     transaction header;
//   - that sibling loops are distinguishable: two loops that may open at the
//     same point with the same segment carry qualifiers on the same element
//     with disjoint values;
//   - that every record's column path resolves, and every control's;
//   - that element positions are within their segment, and components within
//     their element;
//   - that the qualifier mappings are unique: one entry per loop and segment,
//     and each value once.
//
// That version keys are unique is a check of a set of layouts, ValidateLayoutSet.
// Every finding carries a JSON Pointer into the layout.
func ValidateLayout(content []byte) []wsvalidate.Finding {
	if fs := validateSchema(content); len(fs) > 0 {
		return fs
	}
	l, err := DecodeLayout(content)
	if err != nil {
		return []wsvalidate.Finding{{Severity: wsvalidate.Error, Code: "decode", Message: err.Error()}}
	}
	_, fs := compileLayout(l)
	return fs
}

// ValidateLayoutSet validates every layout of a set, by file name, and that no
// two share a version key (transaction and version), since the parser selects
// a layout by it. It returns the findings by file name; a file with none is
// absent.
func ValidateLayoutSet(files map[string][]byte) map[string][]wsvalidate.Finding {
	out := map[string][]wsvalidate.Finding{}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	seen := map[string]string{}
	for _, n := range names {
		fs := ValidateLayout(files[n])
		if len(wsvalidate.ErrorsOnly(fs)) == 0 {
			if l, err := DecodeLayout(files[n]); err == nil {
				if first, dup := seen[l.Key()]; dup {
					fs = append(fs, wsvalidate.Finding{Severity: wsvalidate.Error, Code: "duplicate_version_key",
						Path: "/identity",
						Message: fmt.Sprintf("transaction %q version %q is also the key of %s; the parser selects a layout by it",
							l.Identity.Transaction, l.Identity.Version, first)})
				} else {
					seen[l.Key()] = n
				}
			}
		}
		if len(fs) > 0 {
			out[n] = fs
		}
	}
	return out
}

func validateSchema(content []byte) []wsvalidate.Finding {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(Schema())))
	if err != nil {
		return []wsvalidate.Finding{{Severity: wsvalidate.Error, Code: "schemaUnavailable", Message: err.Error()}}
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(SchemaFile, doc); err != nil {
		return []wsvalidate.Finding{{Severity: wsvalidate.Error, Code: "schemaUnavailable", Message: err.Error()}}
	}
	schema, err := c.Compile(SchemaFile)
	if err != nil {
		return []wsvalidate.Finding{{Severity: wsvalidate.Error, Code: "schemaUnavailable", Message: err.Error()}}
	}
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(content)))
	if err != nil {
		return []wsvalidate.Finding{{Severity: wsvalidate.Error, Code: "notJson", Message: err.Error()}}
	}
	err = schema.Validate(inst)
	if err == nil {
		return nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []wsvalidate.Finding{{Severity: wsvalidate.Error, Code: "schema", Message: err.Error()}}
	}
	var findings []wsvalidate.Finding
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			findings = append(findings, wsvalidate.Finding{Severity: wsvalidate.Error, Code: "schema",
				Message: e.ErrorKind.LocalizedString(messagePrinter), Path: pointer(e.InstanceLocation...)})
			return
		}
		for _, cause := range e.Causes {
			walk(cause)
		}
	}
	walk(ve)
	return findings
}

// pointer builds an RFC 6901 JSON Pointer from its segments.
func pointer(segments ...string) string {
	var b strings.Builder
	for _, s := range segments {
		b.WriteByte('/')
		b.WriteString(strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1"))
	}
	return b.String()
}

func ptr(segments ...any) string {
	s := make([]string, len(segments))
	for i, v := range segments {
		s[i] = fmt.Sprint(v)
	}
	return pointer(s...)
}

// checker accumulates the findings of compileLayout.
type checker struct {
	findings []wsvalidate.Finding
}

func (c *checker) errorf(code, path, format string, args ...any) {
	c.findings = append(c.findings, wsvalidate.Finding{Severity: wsvalidate.Error, Code: code, Path: path,
		Message: fmt.Sprintf(format, args...)})
}

func (c *checker) warnf(code, path, format string, args ...any) {
	c.findings = append(c.findings, wsvalidate.Finding{Severity: wsvalidate.Warning, Code: code, Path: path,
		Message: fmt.Sprintf(format, args...)})
}

func (c *checker) failed() bool {
	return len(wsvalidate.ErrorsOnly(c.findings)) > 0
}

// segment returns the segment's definition, reporting an undeclared one.
func (c *checker) segment(l *Layout, id, path string) *SegmentDef {
	s := l.Segments[id]
	if s == nil {
		c.errorf("unknown_segment", path, "segment %q is not declared in segments", id)
	}
	return s
}

// element checks that element (and component) is within the segment.
func (c *checker) element(l *Layout, segID string, element, component int, path string) *ElementDef {
	s := l.Segments[segID]
	if s == nil {
		return nil
	}
	if element < 1 || element > len(s.Elements) {
		c.errorf("element_position", path, "element %d is outside segment %q, which has %d elements",
			element, segID, len(s.Elements))
		return nil
	}
	e := s.Elements[element-1]
	if component > 0 && component > len(e.Components) {
		if len(e.Components) == 0 {
			c.errorf("element_position", path, "element %d of segment %q is not a composite; it has no component %d",
				element, segID, component)
		} else {
			c.errorf("element_position", path, "component %d is outside element %d of segment %q, which has %d components",
				component, element, segID, len(e.Components))
		}
		return nil
	}
	return e
}

func checkField(c *checker, path, typ string, min, max int) {
	if max > 0 && min > max {
		c.errorf("element_length", path, "min %d is greater than max %d", min, max)
	}
	_ = typ
}
