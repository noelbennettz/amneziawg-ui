package manager

import (
	"fmt"

	"amneziawg-web-ui/internal/events"
)

// The watchdog closes the one gap the traffic poll leaves: a tunnel can die
// while nobody is watching the page. The panel's own processes do not notice
// that - the container is alive, the health check answers, and the stored
// Status still says "running" because only a start, a stop or a poll ever
// writes it.
//
// It runs with the suspension pass, once a minute, and asks the kernel about
// the interfaces this process has actually seen up. An interface that is gone
// is recorded as stopped - the operator's page then says so - and an event
// goes out, which is the part that reaches somebody who is not looking.

// detectStoppedServers reports the interfaces that were up and are not any
// more.
func (m *Manager) detectStoppedServers() {
	servers := m.copyServers()
	for i := range servers {
		srv := &servers[i]
		iface := srv.Interface
		if iface == "" || m.lastObserved(iface) != "running" {
			continue
		}
		if m.tools.InterfaceUp(iface) {
			// Still up: refresh the observation so its uptime keeps counting
			// from the first sighting.
			m.noteServerStatus(iface, "running")
			continue
		}

		m.noteServerStatus(iface, "stopped")
		m.mu.Lock()
		if live := m.findServer(srv.ID); live != nil {
			live.Status = "stopped"
		}
		m.mu.Unlock()
		m.saveOrLog("server stop")

		m.publish(events.ServerStopped, events.SeverityError,
			fmt.Sprintf("Server %q stopped", srv.Name),
			fmt.Sprintf("The interface %s of server %q was up and is gone. Clients cannot connect until it is started again.", iface, srv.Name),
			map[string]string{"server_id": srv.ID, "server_name": srv.Name, "interface": iface})

		fmt.Printf("Server %s: interface %s is gone, marked stopped\n", srv.Name, iface)
	}
}
