package segmented

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

// The tests use a fictional standard, the Widget Shipment Notice of
// testdata/widget_notice.edilayout.json, so that the parser is tested with no
// real transaction in it.

func widgetLayout(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/widget_notice.edilayout.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func widgetParser(t *testing.T) *Parser {
	t.Helper()
	p, fs := NewParser(widgetLayout(t))
	if p == nil {
		t.Fatalf("the widget layout does not compile: %v", fs)
	}
	if len(fs) != 0 {
		t.Fatalf("the widget layout has findings: %v", fs)
	}
	return p
}

// widgetNotice is a file of the fictional standard, with {E}, {R}, {C} and
// {T} for its element, repetition and component separators and segment
// terminator. The interchange header is fixed width: the element separator is
// at offset 3 and the terminator at offset 43, and its elements 5 and 6 are
// the repetition and component separators.
const widgetNotice = `IHD{E}010{E}SENDER0001{E}RECVR00001{E}000000007{E}{R}{E}{C}{T}
GHD{E}SN{E}SENDER{E}RECEIVER{E}20261204{E}42{E}0100{T}
TXH{E}WSN{E}0001{T}
BEG{E}00{E}N-1001{E}20261201{T}
TOT{E}3{E}57.50{T}
NTE{E}handle with care{T}
PTY{E}SF{E}Brightwater Widgets{E}BW1{T}
ADR{E}1 Mill Lane{E}Riverton{E}11111{T}
CTC{E}Dana{E}555-0100{T}
PTY{E}ST{E}Harbour Depot{E}HD7{T}
ADR{E}9 Quay Road{E}Portside{E}22222{T}
CTC{E}Lee{E}555-0200{R}555-0299{T}
SHP{E}S-1{E}FASTFREIGHT{E}2{T}
RFN{E}PO{E}PO-77{T}
RFN{E}BL{E}BL-99{T}
RFN{E}IV{E}INV-5{T}
DTX{E}SH{E}20261201{T}
DTX{E}DL{E}20261203{T}
PKG{E}P-1{E}BOX{T}
MSR{E}WT{C}KG{E}12.5{T}
MSR{E}VL{C}L{E}40{T}
ITM{E}1{E}SKU-A{E}2{E}20.00{E}blue widget{T}
PID{E}blue{C}L{C}matte{T}
CHG{E}LN{E}FR{E}1.50{E}1{E}HD{E}0.75{E}1{T}
ITM{E}2{E}SKU-B{E}1{E}7.50{E}red widget{T}
PKG{E}P-2{E}CRATE{T}
MSR{E}WT{C}KG{E}30{T}
ITM{E}3{E}SKU-C{E}5{E}30.00{E}green widget{T}
CHG{E}LN{E}FR{E}2.00{E}1{E}{E}{E}{E}IN{E}0.25{E}5{T}
ZZZ{E}unknown{T}
TXT{E}29{E}0001{T}
GTR{E}1{E}42{T}
ITR{E}1{E}000000007{T}
`

func render(tmpl, e, r, c, term string, edits ...string) string {
	s := strings.NewReplacer("{E}", e, "{R}", r, "{C}", c, "{T}", term).Replace(tmpl)
	for i := 0; i+1 < len(edits); i += 2 {
		if !strings.Contains(s, edits[i]) {
			panic("edit not found: " + edits[i])
		}
		s = strings.Replace(s, edits[i], edits[i+1], 1)
	}
	return s
}

func pipeNotice(edits ...string) string { return render(widgetNotice, "|", "^", ":", "~", edits...) }

func parseString(t *testing.T, p *Parser, s string) (*Report, *MemorySink) {
	t.Helper()
	sink := NewMemorySink()
	rep, err := p.Parse(strings.NewReader(s), sink)
	if err != nil {
		t.Fatal(err)
	}
	return rep, sink
}

func rowsByColumn(p *Parser, sink *MemorySink, record string) []map[string]string {
	var cols []string
	for _, rt := range p.RecordTypes() {
		if rt.Name == record {
			cols = rt.Columns
		}
	}
	var out []map[string]string
	for _, row := range sink.Records[record] {
		m := map[string]string{}
		for i, c := range cols {
			m[c] = row[i]
		}
		out = append(out, m)
	}
	return out
}

func TestHappyPathEmitsEveryRecordType(t *testing.T) {
	p := widgetParser(t)
	rep, sink := parseString(t, p, pipeNotice())
	if !rep.Accepted {
		t.Fatalf("rejected: %+v", rep.Faults)
	}
	if !sink.Committed || sink.Discarded {
		t.Fatalf("sink committed %v discarded %v", sink.Committed, sink.Discarded)
	}
	counts := map[string]int{}
	for _, rc := range rep.Records {
		counts[rc.Record] = rc.Count
	}
	want := map[string]int{"notice": 1, "shipment": 1, "item": 3, "charge": 4}
	for k, v := range want {
		if counts[k] != v || len(sink.Records[k]) != v {
			t.Errorf("record %s: report %d, sink %d, want %d", k, counts[k], len(sink.Records[k]), v)
		}
	}
	notice := rowsByColumn(p, sink, "notice")[0]
	for col, want := range map[string]string{
		"transaction": "1", "sender": "SENDER0001", "group_control": "42", "notice_number": "N-1001",
		"notice_date": "2026-12-01", "ship_from_name": "Brightwater Widgets", "ship_to_name": "Harbour Depot",
		"ship_to_second_phone": "555-0299", "total_value": "57.50",
	} {
		if notice[col] != want {
			t.Errorf("notice.%s = %q, want %q", col, notice[col], want)
		}
	}
	shipment := rowsByColumn(p, sink, "shipment")[0]
	for col, want := range map[string]string{
		"shipment_position": "1", "notice_number": "N-1001", "shipment_id": "S-1", "purchase_order": "PO-77",
		"bill_of_lading": "BL-99", "ship_date": "2026-12-01", "delivery_date": "2026-12-03",
	} {
		if shipment[col] != want {
			t.Errorf("shipment.%s = %q, want %q", col, shipment[col], want)
		}
	}
	items := rowsByColumn(p, sink, "item")
	wantItems := []map[string]string{
		{"package_position": "1", "item_position": "1", "sku": "SKU-A", "package_weight": "12.5", "weight_unit": "KG", "colour": "blue", "size": "L"},
		{"package_position": "1", "item_position": "2", "sku": "SKU-B", "package_weight": "12.5", "colour": ""},
		{"package_position": "2", "item_position": "1", "sku": "SKU-C", "package_weight": "30", "line_value": "30.00"},
	}
	for i, w := range wantItems {
		for col, v := range w {
			if items[i][col] != v {
				t.Errorf("item %d .%s = %q, want %q", i+1, col, items[i][col], v)
			}
		}
		if items[i]["shipment_position"] != "1" {
			t.Errorf("item %d shipment_position = %q", i+1, items[i]["shipment_position"])
		}
	}
}

// One record per non-empty element group, each carrying the segment's other
// elements and its parents' positions.
func TestARecordPerElementGroup(t *testing.T) {
	p := widgetParser(t)
	_, sink := parseString(t, p, pipeNotice())
	got := []string{}
	for _, r := range rowsByColumn(p, sink, "charge") {
		got = append(got, fmt.Sprintf("%s/%s/%s %s seg%s grp%s %s %s %s %s ctx=%s", r["shipment_position"], r["package_position"],
			r["item_position"], r["sku"], r["charge_segment"], r["charge_group"], r["code"], r["amount"], r["credit"], r["quantity"], r["context"]))
	}
	want := []string{
		"1/1/1 SKU-A seg1 grp1 FR 1.50 -1.50 1 ctx=LN",
		"1/1/1 SKU-A seg1 grp2 HD 0.75 -0.75 1 ctx=LN",
		"1/2/1 SKU-C seg1 grp1 FR 2.00 -2.00 1 ctx=LN",
		"1/2/1 SKU-C seg1 grp3 IN 0.25 -0.25 5 ctx=LN",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("charges:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestUnmappedSegmentsAreCountedByLoop(t *testing.T) {
	p := widgetParser(t)
	rep, _ := parseString(t, p, pipeNotice("NTE|handle with care~", "NTE|handle with care~\nNTE|second note~",
		"TXT|29|0001~", "TXT|30|0001~"))
	if !rep.Accepted {
		t.Fatalf("rejected: %+v", rep.Faults)
	}
	got := map[string]int{}
	for _, u := range rep.Unmapped {
		got[fmt.Sprintf("%s %s %s %v", u.Loop, u.Segment, u.Qualifier, u.Declared)] = u.Count
	}
	want := map[string]int{
		"notice NTE  true":     2,
		"ship_from ADR  true":  1,
		"ship_from CTC  true":  1,
		"ship_to ADR  true":    1,
		"shipment RFN IV true": 1,
		"package PKG  true":    2,
		"package MSR VL true":  1,
		"item ZZZ  false":      1,
		"notice TOT  true":     0, // read by a record: not unmapped
		"shipment RFN PO true": 0,
		"ship_from PTY  true":  0,
		"shipment SHP  true":   0,
		"notice BEG  true":     0,
		"item CHG  true":       0,
		"shipment DTX SH true": 0,
		"package MSR WT true":  0,
		"ship_to CTC  true":    0,
		"item ITM  true":       0,
		"item PID  true":       0,
		"notice TXH  true":     0,
		"notice TXT  true":     0,
		"shipment DTX DL true": 0,
		"shipment RFN BL true": 0,
		"ship_to PTY  true":    0,
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("unmapped %q = %d, want %d", k, got[k], v)
		}
	}
}

func TestControlsAreReconciled(t *testing.T) {
	p := widgetParser(t)
	rep, _ := parseString(t, p, pipeNotice())
	got := map[string]string{}
	for _, c := range rep.Controls {
		got[c.Name] = fmt.Sprintf("%d/%d", c.Matched, c.Checked)
	}
	for _, name := range []string{"interchange control number", "interchange count", "group control number", "group count",
		"transaction control number", "transaction count", "item_count", "total_value", "package_count"} {
		if got[name] != "1/1" {
			t.Errorf("control %q: %q, want 1/1", name, got[name])
		}
	}
	rows := rep.Rows()
	if len(rows) == 0 || rows[0][0] != "file" || rows[0][1] != "true" {
		t.Errorf("control report rows start %v", rows[0])
	}
}

// A broken envelope or control rejects the whole file: no record reaches the
// sink, and the report says why.
func TestBrokenFilesAreRejectedWhole(t *testing.T) {
	p := widgetParser(t)
	cases := map[string]struct {
		file string
		kind string
	}{
		"segment count":          {pipeNotice("TXT|29|0001~", "TXT|28|0001~"), FaultEnvelope},
		"transaction control":    {pipeNotice("TXT|29|0001~", "TXT|29|0002~"), FaultEnvelope},
		"group count":            {pipeNotice("GTR|1|42~", "GTR|2|42~"), FaultEnvelope},
		"interchange control":    {pipeNotice("ITR|1|000000007~", "ITR|1|000000008~"), FaultEnvelope},
		"no interchange trailer": {pipeNotice("ITR|1|000000007~\n", ""), FaultEnvelope},
		"total value":            {pipeNotice("TOT|3|57.50~", "TOT|3|57.49~"), FaultControl},
		"item count":             {pipeNotice("TOT|3|57.50~", "TOT|4|57.50~"), FaultControl},
		"package count":          {pipeNotice("SHP|S-1|FASTFREIGHT|2~", "SHP|S-1|FASTFREIGHT|3~"), FaultControl},
		"repeat limit":           {pipeNotice("PTY|ST|", "PTY|SF|"), FaultStructure},
		"wrong transaction":      {pipeNotice("TXH|WSN|", "TXH|WSX|"), FaultStructure},
		"wrong version":          {pipeNotice("|42|0100~", "|42|0200~"), FaultStructure},
		"segment outside":        {pipeNotice("GTR|1|42~", "BEG|00|X~\nGTR|1|42~"), FaultEnvelope},
		"after the trailer":      {pipeNotice() + "NTE|late~\n", FaultEnvelope},
		"not this standard":      {"HELLO|world~", FaultEnvelope},
	}
	for name, c := range cases {
		rep, sink := parseString(t, p, c.file)
		if rep.Accepted {
			t.Errorf("%s: accepted", name)
			continue
		}
		if !sink.Discarded || sink.Committed || sink.Records != nil {
			t.Errorf("%s: sink committed %v discarded %v records %d", name, sink.Committed, sink.Discarded, len(sink.Records))
		}
		for _, rc := range rep.Records {
			if rc.Count != 0 {
				t.Errorf("%s: report counts %d %s records", name, rc.Count, rc.Record)
			}
		}
		kinds := []string{}
		for _, f := range rep.Faults {
			kinds = append(kinds, f.Kind)
		}
		if !strings.Contains(strings.Join(kinds, ","), c.kind) {
			t.Errorf("%s: faults %+v, want one of kind %s", name, rep.Faults, c.kind)
		}
	}
}

// The separators are the file's, read from its interchange header: one layout
// reads files whose separators differ.
func TestSeparatorsAreReadFromTheEnvelope(t *testing.T) {
	p := widgetParser(t)
	for _, seps := range [][4]string{{"|", "^", ":", "~"}, {"*", "!", ">", "'"}, {"+", "`", "\\", "\n"}} {
		file := render(widgetNotice, seps[0], seps[1], seps[2], seps[3])
		if seps[3] == "\n" {
			file = strings.ReplaceAll(file, "\n\n", "\n")
		}
		rep, sink := parseString(t, p, file)
		if !rep.Accepted {
			t.Errorf("separators %q: rejected: %+v", seps, rep.Faults)
			continue
		}
		want := fmt.Sprintf("element %q, component %q, repetition %q, segment %q", seps[0][0], seps[2][0], seps[1][0], seps[3][0])
		if rep.Separators != want {
			t.Errorf("separators: %s, want %s", rep.Separators, want)
		}
		n := rowsByColumn(p, sink, "notice")[0]
		if n["ship_to_second_phone"] != "555-0299" {
			t.Errorf("separators %q: repetition read %q", seps, n["ship_to_second_phone"])
		}
		if it := rowsByColumn(p, sink, "item")[0]; it["colour"] != "blue" || it["size"] != "L" {
			t.Errorf("separators %q: components read %q %q", seps, it["colour"], it["size"])
		}
	}
	// A header that makes two separators the same is refused.
	rep, _ := parseString(t, p, render(widgetNotice, "|", "|", ":", "~"))
	if rep.Accepted {
		t.Error("a file whose repetition separator is its element separator was accepted")
	}
}

func TestElementFaultsAreReportedOrRejected(t *testing.T) {
	p := widgetParser(t)
	file := pipeNotice("BEG|00|N-1001|20261201~", "BEG|00|N-1001|20261341~")
	rep, _ := parseString(t, p, file)
	if !rep.Accepted {
		t.Fatalf("an element fault rejected the file under the report policy: %+v", rep.Faults)
	}
	var kinds []string
	for _, f := range rep.ElementFaults {
		kinds = append(kinds, fmt.Sprintf("%s %s %d %s %s.%s", f.Loop, f.Segment, f.Element, f.Kind, f.Record, f.Column))
	}
	want := "notice BEG 3 not_date ., notice  0 not_date notice.notice_date"
	if strings.Join(kinds, ", ") != want {
		t.Errorf("element faults: %q, want %q", strings.Join(kinds, ", "), want)
	}
	strict := strings.Replace(string(widgetLayout(t)), `"elementFaults": "report"`, `"elementFaults": "reject"`, 1)
	sp, fs := NewParser([]byte(strict))
	if sp == nil {
		t.Fatal(fs)
	}
	if rep, _ := parseString(t, sp, file); rep.Accepted {
		t.Error("an element fault did not reject the file under the reject policy")
	}
}

func TestAnUnknownQualifierOpensAnUnrecognisedLoop(t *testing.T) {
	p := widgetParser(t)
	rep, sink := parseString(t, p, pipeNotice("PTY|ST|Harbour Depot|HD7~", "PTY|XX|Somewhere|Q1~"))
	if !rep.Accepted {
		t.Fatalf("rejected: %+v", rep.Faults)
	}
	got := map[string]int{}
	for _, u := range rep.Unmapped {
		got[u.Loop+" "+u.Segment] = u.Count
	}
	// The ADR and CTC after the unknown party are its own, not ship_from's.
	if got["notice/?PTY PTY"] != 1 || got["notice/?PTY ADR"] != 1 || got["notice/?PTY CTC"] != 1 {
		t.Errorf("unmapped: %v", rep.Unmapped)
	}
	if n := rowsByColumn(p, sink, "notice")[0]; n["ship_to_name"] != "" || n["ship_from_name"] != "Brightwater Widgets" {
		t.Errorf("notice: %v", n)
	}
}

func TestNormalise(t *testing.T) {
	cases := []struct {
		n       Normalise
		in, out string
		fault   string
	}{
		{Normalise{Date: "YYYYMMDD"}, "20260229", "", "not_date"},
		{Normalise{Date: "YYYYMMDD"}, "20240229", "2024-02-29", ""},
		{Normalise{Date: "YYMMDD"}, "491231", "2049-12-31", ""},
		{Normalise{Date: "YYMMDD"}, "500101", "1950-01-01", ""},
		{Normalise{Date: "MM/DD/CCYY"}, "12/04/2026", "2026-12-04", ""},
		{Normalise{Decimal: true}, "0012.50", "12.50", ""},
		{Normalise{Decimal: true}, ".5", "0.5", ""},
		{Normalise{Decimal: true}, "-007.", "-7", ""},
		{Normalise{Decimal: true}, "+3", "", "not_decimal"},
		{Normalise{ImpliedDecimals: 2}, "+3", "", "not_integer"},
		{Normalise{Date: "YYYYMMDD"}, "00000101", "", "not_date"},
		{Normalise{Date: "YYYYMMDD"}, "+0260101", "", "not_date"},
		{Normalise{Decimal: true}, "1e3", "", "not_decimal"},
		{Normalise{ImpliedDecimals: 2}, "1250", "12.50", ""},
		{Normalise{ImpliedDecimals: 2}, "-5", "-0.05", ""},
		{Normalise{Decimal: true, Negate: true}, "12.5", "-12.5", ""},
		{Normalise{Decimal: true, Negate: true}, "-0.75", "0.75", ""},
		{Normalise{Decimal: true, Negate: true}, "0.00", "0.00", ""},
		{Normalise{Negate: true}, "-4", "4", ""},
	}
	for _, c := range cases {
		n, err := newNormaliser(&c.n)
		if err != nil {
			t.Fatal(err)
		}
		out, fault := n.apply(c.in)
		if out != c.out || fault != c.fault {
			t.Errorf("%+v(%q) = %q, %q; want %q, %q", c.n, c.in, out, fault, c.out, c.fault)
		}
	}
	for _, bad := range []string{"YYYYMM", "YYYYMMDDDD", "YYYYXMMDD"} {
		if _, err := newNormaliser(&Normalise{Date: bad}); err == nil {
			t.Errorf("date pattern %q accepted", bad)
		}
	}
}

// A hierarchical transaction, with no group level and separators given as
// values: a second fictional transaction, an inventory report of warehouses
// and their bins, whose levels name their parents.
const inventoryLayout = `{
  "formatVersion": 1,
  "identity": {"transaction": "IVR", "version": "0200",
    "transactionAt": {"segment": "TXH", "element": 1}, "versionAt": {"segment": "TXH", "element": 3}},
  "syntax": {"elementSeparator": {"value": "*"}, "segmentTerminator": {"value": "~"}},
  "envelope": {
    "interchange": {"header": "IHD", "trailer": "ITR", "controlNumber": {"header": 4, "trailer": 2}, "count": 1},
    "transaction": {"header": "TXH", "trailer": "TXT", "controlNumber": {"header": 2, "trailer": 2}, "count": 1}
  },
  "segments": {
    "IHD": {"elements": [{}, {}, {}, {"required": true}]},
    "ITR": {"elements": [{"type": "integer"}, {}]},
    "TXH": {"elements": [{}, {}, {}]},
    "TXT": {"elements": [{"type": "integer"}, {}]},
    "LVL": {"elements": [{"name": "id"}, {"name": "parent"}, {"name": "level", "type": "id"}]},
    "QTY": {"elements": [{"name": "sku"}, {"name": "quantity", "type": "integer"}]}
  },
  "loops": [
    {"id": "report", "segment": "TXH"},
    {"id": "warehouse", "parent": "report", "segment": "LVL", "qualifier": {"element": 3, "values": ["W"]}, "hierarchy": {"id": 1, "parent": 2}},
    {"id": "bin", "parent": "warehouse", "segment": "LVL", "qualifier": {"element": 3, "values": ["B"]}, "hierarchy": {"id": 1, "parent": 2}, "segments": ["QTY"]}
  ],
  "records": [
    {"name": "stock", "loop": "bin", "objectType": "WidgetStock", "each": {"segment": "QTY"}, "columns": [
      {"name": "warehouse", "loop": "warehouse", "segment": "LVL", "element": 1},
      {"name": "warehouse_position", "generated": "position", "loop": "warehouse"},
      {"name": "bin", "segment": "LVL", "element": 1},
      {"name": "bin_position", "generated": "position"},
      {"name": "sku", "segment": "QTY", "element": 1},
      {"name": "quantity", "segment": "QTY", "element": 2}
    ]}
  ]
}`

const inventoryFile = `IHD*1*S*R*5~TXH*IVR*1*0200~LVL*1**W~LVL*2*1*B~QTY*A*3~QTY*B*4~LVL*3*1*B~QTY*C*1~` +
	`LVL*4**W~LVL*5*4*B~QTY*D*9~TXT*11*1~ITR*1*5~`

func TestHierarchicalLevels(t *testing.T) {
	p, fs := NewParser([]byte(inventoryLayout))
	if p == nil {
		t.Fatal(fs)
	}
	rep, sink := parseString(t, p, inventoryFile)
	if !rep.Accepted {
		t.Fatalf("rejected: %+v", rep.Faults)
	}
	var got []string
	for _, r := range rowsByColumn(p, sink, "stock") {
		got = append(got, fmt.Sprintf("%s(%s)/%s(%s) %s=%s", r["warehouse"], r["warehouse_position"], r["bin"], r["bin_position"], r["sku"], r["quantity"]))
	}
	want := "1(1)/2(1) A=3, 1(1)/2(1) B=4, 1(1)/3(2) C=1, 4(2)/5(1) D=9"
	if strings.Join(got, ", ") != want {
		t.Errorf("stock: %s, want %s", strings.Join(got, ", "), want)
	}
	bad := strings.Replace(inventoryFile, "LVL*5*4*B", "LVL*5*1*B", 1)
	if rep, sink := parseString(t, p, bad); rep.Accepted || !sink.Discarded {
		t.Errorf("a level naming a parent it does not nest under was accepted")
	}
}

func TestLibrarySelectsByVersionKey(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(dir+"/"+name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("widget"+LayoutSuffix, string(widgetLayout(t)))
	write("inventory"+LayoutSuffix, inventoryLayout)
	write("notes.json", "{}")
	lib, _, err := LoadLibrary(os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(lib.Layouts(), ","); got != "IVR/0200,WSN/0100" {
		t.Errorf("layouts %s", got)
	}
	for file, want := range map[string]string{pipeNotice(): "WSN", inventoryFile: "IVR"} {
		sink := NewMemorySink()
		rep, err := lib.Parse(strings.NewReader(file), sink)
		if err != nil || !rep.Accepted || rep.Transaction != want {
			t.Errorf("library parse: %v %+v, want %s", err, rep, want)
		}
	}
	sink := NewMemorySink()
	rep, err := lib.Parse(strings.NewReader(pipeNotice("|42|0100~", "|42|0300~")), sink)
	if err != nil || rep.Accepted || !sink.Discarded || rep.Faults[0].Kind != FaultLayout {
		t.Errorf("a file of no known version: %v %+v", err, rep)
	}
	// Two layouts with one version key are refused as a set.
	write("widget_copy"+LayoutSuffix, string(widgetLayout(t)))
	if _, findings, err := LoadLibrary(os.DirFS(dir)); err == nil || !hasCode(findings["widget_copy"+LayoutSuffix], "duplicate_version_key") {
		t.Errorf("duplicate version key: %v %v", err, findings)
	}
}

func hasCode(fs []wsvalidate.Finding, code string) bool {
	for _, f := range fs {
		if f.Code == code {
			return true
		}
	}
	return false
}

// testdata/widget_notice.txt is the template with the separators | ^ : ~, the
// sample the command's tests and the format's documentation use.
func TestTheSampleFileIsTheTemplate(t *testing.T) {
	b, err := os.ReadFile("testdata/widget_notice.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != pipeNotice() {
		t.Error("testdata/widget_notice.txt differs from widgetNotice rendered with | ^ : ~")
	}
}

// A DirSink writes nothing visible for a rejected file, and a file per
// record type for an accepted one.
func TestDirSink(t *testing.T) {
	p := widgetParser(t)
	dir := t.TempDir()
	rep, err := p.Parse(strings.NewReader(pipeNotice("TOT|3|57.50~", "TOT|3|57.49~")), NewDirSink(dir, p))
	if err != nil || rep.Accepted {
		t.Fatalf("%v %v", err, rep.Accepted)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a rejected file left %d files", len(entries))
	}
	rep, err = p.Parse(strings.NewReader(pipeNotice()), NewDirSink(dir, p))
	if err != nil || !rep.Accepted {
		t.Fatalf("%v %+v", err, rep.Faults)
	}
	b, err := os.ReadFile(dir + "/charge.csv")
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); len(lines) != 5 ||
		lines[0] != "transaction,shipment_position,package_position,item_position,charge_segment,charge_group,sku,context,code,amount,credit,quantity" {
		t.Errorf("charge.csv:\n%s", b)
	}
}

// An identity element carried on the interchange header is checked like one
// on a group or transaction header.
func TestIdentityOnTheInterchangeHeaderIsChecked(t *testing.T) {
	p, fs := NewParser(mutate(t, func(l map[string]any) {
		obj(l, "identity")["version"] = "010"
		obj(l, "identity")["versionAt"] = map[string]any{"segment": "IHD", "element": 1}
	}))
	if p == nil {
		t.Fatalf("layout refused: %v", fs)
	}
	if rep, _ := parseString(t, p, pipeNotice()); !rep.Accepted {
		t.Fatalf("the matching version was rejected: %v", rep.Faults)
	}
	rep, sink := parseString(t, p, pipeNotice("IHD|010|", "IHD|999|"))
	if rep.Accepted || sink.Committed || len(rep.Faults) != 1 || rep.Faults[0].Kind != FaultStructure {
		t.Errorf("another version was not rejected: accepted=%v faults=%v", rep.Accepted, rep.Faults)
	}
}

// A segment that is read only by records that wrote nothing from it is
// counted as unemitted, not lost silently.
func TestReadButNotEmittedIsCounted(t *testing.T) {
	unemitted := func(rep *Report, segment string) int {
		n := 0
		for _, u := range rep.Unemitted {
			if u.Segment == segment {
				n += u.Count
			}
		}
		return n
	}
	// a charge whose element groups are all empty writes no record
	rep, sink := parseString(t, widgetParser(t), pipeNotice("CHG|LN|FR|1.50|1|HD|0.75|1~", "CHG|XX~"))
	if !rep.Accepted {
		t.Fatalf("%v", rep.Faults)
	}
	if n := len(sink.Records["charge"]); n != 2 {
		t.Errorf("charge records = %d, want 2", n)
	}
	if n := unemitted(rep, "CHG"); n != 1 {
		t.Errorf("CHG unemitted = %d, want 1: %+v", n, rep.Unemitted)
	}
	// a segment read only by the each record, in an item with no CHG
	p := mustParse(t, mutate(t, func(l map[string]any) {
		recs := l["records"].([]any)
		item := recs[2].(map[string]any)
		cols := item["columns"].([]any)
		kept := []any{}
		for _, c := range cols {
			if c.(map[string]any)["segment"] != "PID" {
				kept = append(kept, c)
			}
		}
		item["columns"] = kept
		charge := recs[3].(map[string]any)
		charge["columns"] = append(charge["columns"].([]any), map[string]any{"name": "colour", "segment": "PID", "element": 1, "component": 1})
	}))
	file := strings.Replace(pipeNotice("CHG|LN|FR|1.50|1|HD|0.75|1~\n", ""), "TXT|29|", "TXT|28|", 1)
	rep, _ = parseString(t, p, file)
	if !rep.Accepted {
		t.Fatalf("%v", rep.Faults)
	}
	if n := unemitted(rep, "PID"); n != 1 {
		t.Errorf("PID unemitted = %d, want 1: %+v", n, rep.Unemitted)
	}
	// and the widget file itself emits everything it reads
	if rep, _ := parseString(t, widgetParser(t), pipeNotice()); len(rep.Unemitted) != 0 {
		t.Errorf("unemitted in the sample: %+v", rep.Unemitted)
	}
}

func mustParse(t *testing.T, b []byte) *Parser {
	t.Helper()
	p, fs := NewParser(b)
	if p == nil {
		t.Fatalf("layout refused: %v", fs)
	}
	return p
}

// Two transactions in one group: the transaction column tells their records
// apart, since every position restarts in each transaction.
func TestTwoTransactionsAreToldApart(t *testing.T) {
	p := widgetParser(t)
	one := pipeNotice()
	start, end := strings.Index(one, "TXH|"), strings.Index(one, "GTR|")
	second := strings.ReplaceAll(one[start:end], "|0001~", "|0002~")
	file := one[:end] + second + strings.Replace(one[end:], "GTR|1|", "GTR|2|", 1)
	rep, sink := parseString(t, p, file)
	if !rep.Accepted {
		t.Fatalf("%v", rep.Faults)
	}
	for _, record := range []string{"notice", "item", "charge"} {
		seen := map[string]int{}
		for _, r := range rowsByColumn(p, sink, record) {
			seen[r["transaction"]]++
		}
		if len(seen) != 2 || seen["1"] != seen["2"] || seen["1"] == 0 {
			t.Errorf("%s by transaction: %v", record, seen)
		}
	}
}

func TestTimeValues(t *testing.T) {
	for v, want := range map[string]string{
		"1230": "", "123059": "", "1230591": "", "12305912": "",
		"123": "not_time", "12345": "not_time", "123059123": "not_time", "2400": "not_time", "1260": "not_time",
	} {
		if got := checkValue(v, TypeTime, 0, 0); got != want {
			t.Errorf("time %q = %q, want %q", v, got, want)
		}
	}
	for v, want := range map[string]string{"20261204": "", "00000101": "not_date", "+0261204": "not_date"} {
		if got := checkValue(v, TypeDate, 0, 0); got != want {
			t.Errorf("date %q = %q, want %q", v, got, want)
		}
	}
	for v, want := range map[string]string{"+5": "not_integer", "-5": ""} {
		if got := checkValue(v, TypeInteger, 0, 0); got != want {
			t.Errorf("integer %q = %q, want %q", v, got, want)
		}
	}
	for v, want := range map[string]string{"+5.5": "not_decimal", "-5.5": ""} {
		if got := checkValue(v, TypeDecimal, 0, 0); got != want {
			t.Errorf("decimal %q = %q, want %q", v, got, want)
		}
	}
	if _, ok := parseDecimal("+5"); ok {
		t.Error("a total read +5 as a decimal")
	}
}

// DirSink publishes every record file or none, and never replaces one.
func TestDirSinkPublishesAllOrNone(t *testing.T) {
	p := widgetParser(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shipment.csv"), []byte("theirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Parse(strings.NewReader(pipeNotice()), NewDirSink(dir, p)); err == nil {
		t.Fatal("a commit over an existing record file succeeded")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "shipment.csv" {
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("after a refused commit the directory holds %v", names)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "shipment.csv")); string(b) != "theirs\n" {
		t.Errorf("the existing file was replaced: %q", b)
	}
}
