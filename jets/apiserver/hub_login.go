package main

import (
	"log"
	"time"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
)

// hubLogin is what the sign-in response says of the hub: whether this stack is
// one, and after how many minutes without a batch the fleet screen counts a
// spoke silent. The React app shows the fleet screen, and its entry in the top
// bar, only on a hub (jetsclient_ide/src/fleet).
//
// It reads the settings through transport.HubSettingsFromEnv, as the hub's
// loops do, so the screen is offered exactly where the hub runs. A stack that
// sets no hub setting is not a hub, and answers false and 0. A setting the
// reader refuses is logged and also answers false: the synth refuses the same
// value, so a deployed stack does not reach it, and a sign-in never fails on it.
func hubLogin() (hub bool, silentAfterMin int) {
	h, ok, err := transport.HubSettingsFromEnv()
	if err != nil {
		log.Printf("sign-in: the hub settings are refused, so the fleet screen is not offered: %v", err)
		return false, 0
	}
	if !ok {
		return false, 0
	}
	return true, int(h.SilentAfter / time.Minute)
}
