// Package state holds the server's pure state rules (§3.6).
package state

import "dronewatch/internal/contracts"

// Display is the status the UI shows: OFFLINE if the drone isn't connected, otherwise WARNING
// if it has an open alert, otherwise NOMINAL.
func Display(c contracts.Connectivity, openAlerts int) contracts.DisplayStatus {
	switch {
	case c != contracts.Online:
		return contracts.StatusOffline
	case openAlerts > 0:
		return contracts.StatusWarning
	default:
		return contracts.StatusNominal
	}
}
