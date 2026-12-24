// What the sign-in response says of the hub (hub_login.go). The first tests
// need no database; the last two sign a user in through the handler, as
// login_response_test.go does, and need JETS_TEST_DSN.
package main

import (
	"os"
	"testing"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
)

const hubLoginTestSpokes = `[{"stack_id": "lob-a-prod", "account": "123456789012", "group": "Line A"}]`

// unsetHubSettings clears every hub and spoke setting for the test.
func unsetHubSettings(t *testing.T) {
	t.Helper()
	for _, name := range append(transport.HubSettingNames(), transport.SpokeSettingNames()...) {
		t.Setenv(name, "")
	}
}

// TestHubLoginOffByDefault: a stack that sets nothing is not a hub.
func TestHubLoginOffByDefault(t *testing.T) {
	unsetHubSettings(t)
	if hub, silent := hubLogin(); hub || silent != 0 {
		t.Errorf("hubLogin() = %v, %d with no hub setting; want false, 0", hub, silent)
	}
}

// TestHubLoginOnAHub: JETS_HUB_ENABLED makes the stack a hub, with the default
// silence of 180 minutes unless JETS_HUB_SILENT_AFTER_MIN says otherwise.
func TestHubLoginOnAHub(t *testing.T) {
	unsetHubSettings(t)
	t.Setenv(transport.EnvHubEnabled, "true")
	t.Setenv(transport.EnvHubSpokesJSON, hubLoginTestSpokes)
	if hub, silent := hubLogin(); !hub || silent != 180 {
		t.Errorf("hubLogin() = %v, %d on a hub with the default silence; want true, 180", hub, silent)
	}
	t.Setenv(transport.EnvHubSilentAfterMin, "45")
	if hub, silent := hubLogin(); !hub || silent != 45 {
		t.Errorf("hubLogin() = %v, %d with JETS_HUB_SILENT_AFTER_MIN=45; want true, 45", hub, silent)
	}
}

// TestHubLoginRefusedSettings: a value the reader refuses offers no fleet
// screen, and does not fail the sign-in.
func TestHubLoginRefusedSettings(t *testing.T) {
	unsetHubSettings(t)
	t.Setenv(transport.EnvHubEnabled, "true")
	if hub, silent := hubLogin(); hub || silent != 0 {
		t.Errorf("hubLogin() = %v, %d with a hub and no spokes list; want false, 0", hub, silent)
	}
}

// TestLoginReportsNoHub: the keys travel at sign-in, false and 0, on a stack
// that sets nothing.
func TestLoginReportsNoHub(t *testing.T) {
	if os.Getenv("JETS_TEST_DSN") == "" {
		t.Skip("JETS_TEST_DSN not set; needs a throwaway Postgres")
	}
	unsetHubSettings(t)
	out := loginResponse(t)
	if got, present := out["hub"]; !present || got != false {
		t.Errorf("hub = %#v (present %v), want false", got, present)
	}
	if got, present := out["hub_silent_after_min"]; !present || got != float64(0) {
		t.Errorf("hub_silent_after_min = %#v (present %v), want 0", got, present)
	}
}

// TestLoginReportsTheHub: on a hub, under the keys jetsclient_ide/src/api/client.ts reads.
func TestLoginReportsTheHub(t *testing.T) {
	if os.Getenv("JETS_TEST_DSN") == "" {
		t.Skip("JETS_TEST_DSN not set; needs a throwaway Postgres")
	}
	unsetHubSettings(t)
	t.Setenv(transport.EnvHubEnabled, "true")
	t.Setenv(transport.EnvHubSpokesJSON, hubLoginTestSpokes)
	t.Setenv(transport.EnvHubSilentAfterMin, "45")
	out := loginResponse(t)
	if got := out["hub"]; got != true {
		t.Errorf("hub = %#v, want true", got)
	}
	if got := out["hub_silent_after_min"]; got != float64(45) {
		t.Errorf("hub_silent_after_min = %#v, want 45", got)
	}
}
