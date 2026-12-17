package state

import (
	"testing"

	"dronewatch/internal/contracts"
)

func TestDisplay(t *testing.T) {
	cases := []struct {
		conn       contracts.Connectivity
		openAlerts int
		want       contracts.DisplayStatus
	}{
		{contracts.Online, 0, contracts.StatusNominal},
		{contracts.Online, 2, contracts.StatusWarning},
		{contracts.Offline, 3, contracts.StatusOffline}, // offline outranks an open alert
	}
	for _, c := range cases {
		if got := Display(c.conn, c.openAlerts); got != c.want {
			t.Errorf("Display(%s, %d) = %s; want %s", c.conn, c.openAlerts, got, c.want)
		}
	}
}
