package segmented

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

// mutate decodes the widget layout, applies edit and encodes it again.
func mutate(t *testing.T, edit func(l map[string]any)) []byte {
	t.Helper()
	var l map[string]any
	if err := json.Unmarshal(widgetLayout(t), &l); err != nil {
		t.Fatal(err)
	}
	edit(l)
	b, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func at(l map[string]any, path ...any) any {
	var cur any = l
	for _, p := range path {
		switch k := p.(type) {
		case string:
			cur = cur.(map[string]any)[k]
		case int:
			cur = cur.([]any)[k]
		}
	}
	return cur
}

func obj(l map[string]any, path ...any) map[string]any { return at(l, path...).(map[string]any) }

func TestTheWidgetLayoutIsValid(t *testing.T) {
	if fs := ValidateLayout(widgetLayout(t)); len(fs) != 0 {
		t.Errorf("findings: %v", fs)
	}
	if fs := ValidateLayout([]byte(inventoryLayout)); len(fs) != 0 {
		t.Errorf("inventory findings: %v", fs)
	}
}

// A layout failing each of the validator's checks is refused, with the code
// and the JSON Pointer of the fault.
func TestEachCheckRefusesItsFault(t *testing.T) {
	cases := map[string]struct {
		edit func(l map[string]any)
		code string
		path string
	}{
		// the schema
		"unknown section": {func(l map[string]any) { l["mappings"] = []any{} }, "schema", ""},
		"misspelt key": {func(l map[string]any) {
			obj(l, "records", 0, "columns", 3)["elemnt"] = 2
		}, "schema", "/records/0/columns/3"},
		"column with two sources": {func(l map[string]any) {
			obj(l, "records", 0, "columns", 1)["segment"] = "BEG"
		}, "schema", "/records/0/columns/1"},
		// sibling loops are distinguishable
		"same qualifier value": {func(l map[string]any) {
			obj(l, "loops", 2, "qualifier")["values"] = []any{"SF"}
		}, "indistinguishable_loops", "/loops/2"},
		"no qualifier": {func(l map[string]any) { delete(obj(l, "loops", 2), "qualifier") }, "indistinguishable_loops", "/loops/2"},
		"member behind its child": {func(l map[string]any) {
			obj(l, "loops", 4)["segments"] = []any{"MSR", "ITM"}
			delete(obj(l, "loops", 5), "qualifier")
		}, "unreachable_member", "/loops/4/segments"},
		// every record's column path resolves
		"unknown loop": {func(l map[string]any) {
			obj(l, "records", 1, "columns", 2)["loop"] = "nowhere"
		}, "unknown_loop", "/records/1/columns/2/loop"},
		"segment not in loop": {func(l map[string]any) {
			obj(l, "records", 1, "columns", 3)["segment"] = "ITM"
		}, "column_path", "/records/1/columns/3/segment"},
		"undeclared segment": {func(l map[string]any) {
			obj(l, "records", 1, "columns", 3)["segment"] = "QQQ"
		}, "unknown_segment", "/records/1/columns/3/segment"},
		"repeating descendant": {func(l map[string]any) {
			cols := at(l, "records", 1, "columns").([]any)
			obj(l, "records", 1)["columns"] = append(cols, map[string]any{"name": "sku", "loop": "item", "segment": "ITM", "element": 2})
		}, "column_path", "/records/1/columns/9/loop"},
		"unrelated loop": {func(l map[string]any) {
			obj(l, "records", 2, "columns", 4)["loop"] = "ship_to"
			obj(l, "records", 2, "columns", 4)["segment"] = "PTY"
		}, "column_path", "/records/2/columns/4/loop"},
		"control term outside scope": {func(l map[string]any) {
			obj(l, "controls", "totals", 2, "count")["loop"] = "ship_to"
		}, "control_path", "/controls/totals/2/count/loop"},
		"group element without groups": {func(l map[string]any) {
			cols := at(l, "records", 2, "columns").([]any)
			obj(l, "records", 2)["columns"] = append(cols, map[string]any{"name": "code", "groupElement": 1})
		}, "column_path", "/records/2/columns/11/groupElement"},
		// element positions are within their segment
		"element past the end": {func(l map[string]any) {
			obj(l, "records", 0, "columns", 3)["element"] = 4
		}, "element_position", "/records/0/columns/3/element"},
		"component of a simple element": {func(l map[string]any) {
			obj(l, "records", 0, "columns", 3)["component"] = 1
		}, "element_position", "/records/0/columns/3/element"},
		"envelope count position": {func(l map[string]any) {
			obj(l, "envelope", "transaction")["count"] = 3
		}, "element_position", "/envelope/transaction/count"},
		"groups past the end": {func(l map[string]any) {
			obj(l, "records", 3, "each", "groups")["count"] = 4
		}, "element_position", "/records/3/each/groups"},
		"separator element": {func(l map[string]any) {
			obj(l, "syntax", "componentSeparator")["element"] = 7
		}, "element_position", "/syntax/componentSeparator/element"},
		// the qualifier mappings are unique
		"qualified twice": {func(l map[string]any) {
			q := at(l, "qualified").([]any)
			l["qualified"] = append(q, map[string]any{"loop": "shipment", "segment": "RFN", "element": 2, "values": []any{"X"}})
		}, "duplicate_qualified", "/qualified/3"},
		"value twice": {func(l map[string]any) {
			obj(l, "qualified", 0)["values"] = []any{"PO", "PO"}
		}, "schema", "/qualified/0/values"},
		"unknown qualifier value": {func(l map[string]any) {
			obj(l, "records", 1, "columns", 5)["qualifier"] = "ZZ"
		}, "qualifier", "/records/1/columns/5/qualifier"},
		"qualified segment with no qualifier": {func(l map[string]any) {
			delete(obj(l, "records", 1, "columns", 5), "qualifier")
		}, "qualifier", "/records/1/columns/5/qualifier"},
		// the structure of the tree
		"two roots":                {func(l map[string]any) { delete(obj(l, "loops", 3), "parent") }, "root_loop", "/loops/3"},
		"root not the transaction": {func(l map[string]any) { obj(l, "loops", 0)["segment"] = "BEG" }, "root_loop", "/loops/0/segment"},
		"parent cycle":             {func(l map[string]any) { obj(l, "loops", 4)["parent"] = "item" }, "loop_cycle", "/loops/4/parent"},
		"opener as member": {func(l map[string]any) {
			obj(l, "loops", 5)["segments"] = []any{"CHG", "PID", "ITM"}
		}, "loop_member", "/loops/5/segments/2"},
		"identity not in a header": {func(l map[string]any) {
			obj(l, "identity", "versionAt")["segment"] = "BEG"
		}, "identity", "/identity/versionAt/segment"},
		"duplicate record": {func(l map[string]any) { obj(l, "records", 1)["name"] = "notice" }, "duplicate_id", "/records/1/name"},
		// loops that can be open at once are told apart (review of the first draft)
		"grandchild with an ancestor's opener": {func(l map[string]any) {
			l["loops"] = append(l["loops"].([]any), map[string]any{"id": "subpkg", "parent": "item", "segment": "PKG", "segments": []any{}})
		}, "indistinguishable_loops", "/loops/6"},
		"later uncle with a descendant's opener": {func(l map[string]any) {
			l["loops"] = append(l["loops"].([]any), map[string]any{"id": "remark", "parent": "notice", "segment": "ITM", "segments": []any{}})
		}, "indistinguishable_loops", "/loops/6"},
		"member captured by a grandchild loop": {func(l map[string]any) {
			root := obj(l, "loops", 0)
			root["segments"] = append(root["segments"].([]any), "PKG")
		}, "captured_member", "/loops/0/segments"},
		// a total reads a value that can exist
		"total qualifier on the scope's opener": {func(l map[string]any) {
			obj(l, "controls", "totals", 2, "total")["qualifier"] = "X"
		}, "control_path", "/controls/totals/2/total"},
		"total occurrence on the scope's opener": {func(l map[string]any) {
			obj(l, "controls", "totals", 2, "total")["occurrence"] = 2
		}, "control_path", "/controls/totals/2/total"},
		"total repetition of a simple element": {func(l map[string]any) {
			obj(l, "controls", "totals", 2, "total")["repetition"] = 2
		}, "", "/controls/totals/2/total/repetition"},
		// the separators a layout needs are located
		"composite without a component separator": {func(l map[string]any) {
			delete(obj(l, "syntax"), "componentSeparator")
		}, "separator", "/syntax"},
		"repeat without a repetition separator": {func(l map[string]any) {
			delete(obj(l, "syntax"), "repetitionSeparator")
		}, "separator", "/syntax"},
		"separator value not ASCII": {func(l map[string]any) {
			obj(l, "syntax")["segmentTerminator"] = map[string]any{"value": "\u00a7"}
		}, "separator", "/syntax/segmentTerminator/value"},
		"record named control_report": {func(l map[string]any) {
			obj(l, "records", 1)["name"] = ReservedRecordName
		}, "reserved_name", "/records/1/name"},
		"bad date pattern": {func(l map[string]any) {
			obj(l, "records", 0, "columns", 4, "normalise")["date"] = "YYYYMMXX"
		}, "normalise", "/records/0/columns/4/normalise"},
	}
	for name, c := range cases {
		fs := ValidateLayout(mutate(t, c.edit))
		found := false
		for _, f := range wsvalidate.ErrorsOnly(fs) {
			if (c.code == "" || f.Code == c.code) && (c.path == "" || f.Path == c.path) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: want an error %s at %q, got %v", name, c.code, c.path, fs)
		}
		if p, _ := NewParser(mutate(t, c.edit)); p != nil {
			t.Errorf("%s: a parser was compiled from an invalid layout", name)
		}
	}
}

func TestVersionKeysAreUniqueInASet(t *testing.T) {
	b := widgetLayout(t)
	other := mutate(t, func(l map[string]any) { obj(l, "identity")["version"] = "0101" })
	if got := ValidateLayoutSet(map[string][]byte{"a" + LayoutSuffix: b, "b" + LayoutSuffix: other}); len(got) != 0 {
		t.Errorf("two versions: %v", got)
	}
	got := ValidateLayoutSet(map[string][]byte{"a" + LayoutSuffix: b, "b" + LayoutSuffix: b})
	if len(got) != 1 || !hasCode(got["b"+LayoutSuffix], "duplicate_version_key") {
		t.Errorf("one version twice: %v", got)
	}
}

func TestAShadowedOpenerIsAWarning(t *testing.T) {
	fs := ValidateLayout(mutate(t, func(l map[string]any) {
		obj(l, "loops", 5)["segments"] = []any{"CHG", "PID", "PKG"}
	}))
	if len(wsvalidate.ErrorsOnly(fs)) != 0 || !hasCode(fs, "shadowed_opener") {
		t.Errorf("findings: %v", fs)
	}
}

func TestTheWorkspaceRowRefusesAnyLayout(t *testing.T) {
	fs := ValidateInWorkspace(string(widgetLayout(t)))
	if len(fs) == 0 || fs[0].Code != "layout_in_workspace" || fs[0].Severity != wsvalidate.Error {
		t.Errorf("findings: %v", fs)
	}
	if !strings.Contains(fs[0].Message, "never saved into a workspace") {
		t.Errorf("message: %s", fs[0].Message)
	}
}

func TestTheSchemaIsPublic(t *testing.T) {
	var s map[string]any
	if err := json.Unmarshal(Schema(), &s); err != nil || s["title"] != "Segmented EDI layout" {
		t.Errorf("schema: %v %v", err, s["title"])
	}
}
