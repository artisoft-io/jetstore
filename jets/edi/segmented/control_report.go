package segmented

import (
	"strconv"
)

// The control report is written in two forms beside a file's records.
//
//   - ControlReportJSON, the Report as one JSON object, for a person.
//   - ControlReportCSV, the same content flattened to one delimited table,
//     ControlReportColumns, one row per fact, for a pipeline to register and
//     load as any other delimited file: JetStore's readers take delimited
//     files and not JSON documents. The suggested object type for it is
//     ControlReportObjectType.
const (
	ControlReportJSON       = "control_report.json"
	ControlReportCSV        = "control_report.csv"
	ControlReportObjectType = "EdiControlReport"
	// ReservedRecordName is the one name a record type may not take: its
	// file would be the control report's.
	ReservedRecordName = "control_report"
)

// ControlReportColumns are the columns of the flattened control report. A
// row's section says which columns it fills:
//
//	file           accepted, transaction, version, separators, count (segments)
//	envelope       name (interchanges, groups or transactions), count
//	fault          kind, loop, segment, position, message
//	record         name (record type), object_type, count
//	unmapped       loop, segment, qualifier, declared, count, position (first)
//	unemitted      loop, segment, qualifier, count, position (first)
//	element_fault  loop, segment, element, component, name (record.column), kind, count, position (first)
//	control        name, kind, scope, instance, sender, computed, status
//	control_total  name, kind, scope, count (checked), matched, failed, absent
var ControlReportColumns = []string{
	"section", "accepted", "transaction", "version", "separators", "name", "object_type", "kind",
	"loop", "segment", "qualifier", "declared", "element", "component", "position", "scope", "instance",
	"sender", "computed", "status", "count", "matched", "failed", "absent", "message",
}

// Rows flattens the report to ControlReportColumns.
func (r *Report) Rows() [][]string {
	idx := map[string]int{}
	for i, c := range ControlReportColumns {
		idx[c] = i
	}
	var rows [][]string
	row := func(section string, kv ...string) {
		out := make([]string, len(ControlReportColumns))
		out[0] = section
		for i := 0; i+1 < len(kv); i += 2 {
			out[idx[kv[i]]] = kv[i+1]
		}
		rows = append(rows, out)
	}
	itoa := strconv.Itoa
	row("file", "accepted", strconv.FormatBool(r.Accepted), "transaction", r.Transaction, "version", r.Version,
		"separators", r.Separators, "count", itoa(r.Segments))
	row("envelope", "name", "interchanges", "count", itoa(r.Interchanges))
	row("envelope", "name", "groups", "count", itoa(r.Groups))
	row("envelope", "name", "transactions", "count", itoa(r.Transactions))
	for _, f := range r.Faults {
		row("fault", "kind", f.Kind, "loop", f.Loop, "segment", f.SegmentID, "position", itoa(f.Segment), "message", f.Message)
	}
	for _, rc := range r.Records {
		row("record", "name", rc.Record, "object_type", rc.ObjectType, "count", itoa(rc.Count))
	}
	for _, u := range r.Unmapped {
		row("unmapped", "loop", u.Loop, "segment", u.Segment, "qualifier", u.Qualifier,
			"declared", strconv.FormatBool(u.Declared), "count", itoa(u.Count), "position", itoa(u.FirstAt))
	}
	for _, u := range r.Unemitted {
		row("unemitted", "loop", u.Loop, "segment", u.Segment, "qualifier", u.Qualifier,
			"count", itoa(u.Count), "position", itoa(u.FirstAt))
	}
	for _, f := range r.ElementFaults {
		name := ""
		if f.Record != "" {
			name = f.Record + "." + f.Column
		}
		row("element_fault", "loop", f.Loop, "segment", f.Segment, "element", itoa(f.Element),
			"component", itoa(f.Component), "name", name, "kind", f.Kind, "count", itoa(f.Count), "position", itoa(f.FirstAt))
	}
	for _, c := range r.Controls {
		row("control_total", "name", c.Name, "kind", c.Kind, "scope", c.Scope, "count", itoa(c.Checked),
			"matched", itoa(c.Matched), "failed", itoa(c.Failed), "absent", itoa(c.Absent))
		for _, v := range c.Values {
			row("control", "name", c.Name, "kind", c.Kind, "scope", c.Scope, "instance", v.Instance,
				"sender", v.Sender, "computed", v.Computed, "status", v.Status)
		}
	}
	return rows
}
