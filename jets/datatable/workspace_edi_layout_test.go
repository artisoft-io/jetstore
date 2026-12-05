package datatable

import (
	"os"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/edi/segmented"
)

// A segmented EDI layout is never saved into a workspace, valid or not, in
// any folder: the sixteenth row refuses it.
func TestTheSavePathRefusesAnEdiLayout(t *testing.T) {
	valid, err := os.ReadFile("../edi/segmented/testdata/widget_notice.edilayout.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"widget" + segmented.LayoutSuffix, "reports/widget" + segmented.LayoutSuffix,
		"edi/WIDGET.EDILAYOUT.JSON"} {
		_, err := checkWorkspaceFile(name, string(valid))
		if err == nil || !strings.Contains(err.Error(), "never saved into a workspace") {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
	// Any other JSON file is unaffected.
	if _, err := checkWorkspaceFile("reports/widget.layout.json", string(valid)); err != nil {
		t.Errorf("a plain JSON file: %v", err)
	}
}
