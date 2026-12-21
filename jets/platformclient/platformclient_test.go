package platformclient

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// The clients jets_init_db.sql deletes from client_registry and inserts again
// are exactly Names, in its order.
func TestNamesAreTheInitScripts(t *testing.T) {
	buf, err := os.ReadFile("../jets_init_db.sql")
	if err != nil {
		t.Fatal(err)
	}
	script := string(buf)

	deleted := regexp.MustCompile(`DELETE FROM jetsapi\.client_registry WHERE client IN \(([^)]*)\);`).FindStringSubmatch(script)
	if deleted == nil {
		t.Fatal("jets_init_db.sql deletes no platform client from client_registry")
	}
	var inDelete []string
	for _, q := range strings.Split(deleted[1], ",") {
		inDelete = append(inDelete, strings.Trim(strings.TrimSpace(q), "'"))
	}
	if !reflect.DeepEqual(inDelete, Names()) {
		t.Errorf("jets_init_db.sql deletes the platform clients %v, Names() is %v", inDelete, Names())
	}

	inserted := regexp.MustCompile(`(?s)INSERT INTO jetsapi\.client_registry \(\s*client,\s*details\) VALUES(.*?)ON CONFLICT`).FindStringSubmatch(script)
	if inserted == nil {
		t.Fatal("jets_init_db.sql inserts no platform client into client_registry")
	}
	var inInsert []string
	for _, m := range regexp.MustCompile(`\(\s*'([^']*)',`).FindAllStringSubmatch(inserted[1], -1) {
		inInsert = append(inInsert, m[1])
	}
	if !reflect.DeepEqual(inInsert, Names()) {
		t.Errorf("jets_init_db.sql inserts the platform clients %v, Names() is %v", inInsert, Names())
	}
}

// A caller that changes the slice it was given does not change the list.
func TestNamesReturnsACopy(t *testing.T) {
	got := Names()
	got[0] = "changed"
	if Names()[0] != "Any" {
		t.Errorf("Names()[0] is %q after a caller changed its copy", Names()[0])
	}
}
