// Package platformclient names JetStore's own clients: the clients
// jets_init_db.sql deletes and inserts again into jetsapi.client_registry at
// every base init, which the platform's own source and pipeline configurations
// name. It imports nothing, so any package may use it.
package platformclient

// names is the one list. The init script's DELETE and INSERT on
// client_registry name exactly these clients (TestNamesAreTheInitScripts).
var names = []string{"Any", "JetsA"}

// Names returns the platform clients, in the order jets_init_db.sql lists
// them. Each call returns a new slice, so a caller may not change the list.
func Names() []string {
	return append([]string(nil), names...)
}
