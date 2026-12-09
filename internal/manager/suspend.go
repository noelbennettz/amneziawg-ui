package manager

import (
	"fmt"
	"time"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/events"
	"amneziawg-web-ui/internal/wgconf"
)

// SuspendClient removes the client peer block from the active server config.
func (m *Manager) SuspendClient(serverID, clientID string) (string, error) {
	ifaceName, err := m.suspendClientLocked(serverID, clientID)
	if err != nil {
		return "", err
	}

	m.saveOrLog("client suspend")
	if err := m.syncLiveConfig(ifaceName); err != nil {
		return "", notApplied(err)
	}
	return "client suspended", nil
}

// suspendClientLocked moves the client's peer block out of the live server
// config and marks it suspended, all under a single write lock, so the file
// and the in-memory status cannot disagree.
func (m *Manager) suspendClientLocked(serverID, clientID string) (ifaceName string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	srv, client := m.findClient(serverID, clientID)
	if srv == nil {
		return "", serverNotFound(serverID)
	}
	if client == nil {
		return "", clientNotFound(clientID)
	}

	if err := wgconf.ParkPeer(srv.ConfigPath, client); err != nil {
		return "", err
	}
	client.Status = "suspended"
	client.SuspendReason = "manual"

	return srv.Interface, nil
}

// ActivateClient restores a suspended client peer block.
func (m *Manager) ActivateClient(serverID, clientID string) (string, error) {
	ifaceName, err := m.activateClientLocked(serverID, clientID)
	if err != nil {
		return "", err
	}

	m.saveOrLog("client activation")
	if err := m.syncLiveConfig(ifaceName); err != nil {
		return "", notApplied(err)
	}
	return "client activated", nil
}

// activateClientLocked restores the client's peer block into the live server
// config and marks it active, all under a single write lock.
func (m *Manager) activateClientLocked(serverID, clientID string) (ifaceName string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	srv, client := m.findClient(serverID, clientID)
	if srv == nil {
		return "", serverNotFound(serverID)
	}
	if client == nil {
		return "", clientNotFound(clientID)
	}
	if client.Status != "suspended" {
		return "", fmt.Errorf("client %s is not suspended: %w", clientID, ErrConflict)
	}

	if err := wgconf.RestorePeer(srv.ConfigPath, client); err != nil {
		return "", err
	}
	client.Status = "active"

	// Activating a client that ran out of traffic hands out a fresh allowance:
	// without that the next pass would put it straight back, and the operator
	// would have no way to allow more than the limit already set. An expired
	// client needs nothing here - firing the expiry cleared it, which is what
	// makes this one activation stick.
	if client.SuspendReason == "quota" {
		client.TrafficUsed = 0
		client.TrafficBaseAt = 0
	}
	client.SuspendReason = ""

	return srv.Interface, nil
}

// UpdateClientSuspendTime sets or clears the client's expiry.
func (m *Manager) UpdateClientSuspendTime(serverID, clientID string, suspendAt *float64) (*api.Client, string, error) {
	clientCopy, err := m.updateClientLocked(serverID, clientID, func(client *api.Client) {
		client.SuspendAt = suspendAt
	})
	if err != nil {
		return nil, "", err
	}

	m.saveOrLog("client suspend time")
	return clientCopy, "expiry updated", nil
}

// pendingSuspension identifies a client that has reached its expiry or its
// traffic limit, and which of the two it was - the row says why it went down,
// and so does the event.
type pendingSuspension struct {
	serverID, clientID     string
	serverName, clientName string
	cause                  string
}

// runSuspender suspends clients as their expiry passes or they use up the
// traffic they are allowed. It runs for the life of the process.
func (m *Manager) runSuspender() {
	ticker := time.NewTicker(m.settings.SuspendCheckInterval)
	defer ticker.Stop()
	for range ticker.C {
		m.suspendDue(time.Now())
	}
}

// suspendDue is one pass of the suspender: the peer counters are sampled, then
// whatever is due is suspended. The config is written once for the whole pass
// and the live interfaces are synced after it, rather than per client: a
// minute in which ten clients come due should not mean ten rewrites of the
// same file.
func (m *Manager) suspendDue(now time.Time) {
	// The watchdog goes first: an interface that died is the reason a client
	// is not connecting, and the operator should read that before a
	// notification about somebody's traffic.
	m.detectStoppedServers()

	// The counters are read before anything is suspended: a client that has
	// just used up its quota has to have that traffic counted, and the peer
	// is about to leave the interface carrying the only record of it.
	changed := m.accrueTraffic()
	ifaces := map[string]bool{}

	for _, it := range m.findDue(float64(now.Unix())) {
		ifaceName, err := m.autoSuspendLocked(it.serverID, it.clientID, it.cause, float64(now.Unix()))
		if err != nil {
			fmt.Printf("Auto-suspend failed for client %s: %v\n", it.clientID, err)
			continue
		}
		if ifaceName == "" {
			continue
		}
		changed = true
		ifaces[ifaceName] = true
		fmt.Printf("Auto-suspended client %s (%s) at %s\n", it.clientID, it.cause, now.Format(time.RFC1123))
		m.publishSuspension(it)
	}

	if !changed {
		return
	}
	m.saveOrLog("client traffic accounting")
	for iface := range ifaces {
		if err := m.syncLiveConfig(iface); err != nil {
			// Nobody asked for this pass and there is no response to put
			// the failure in: the config is saved, and the log line is what
			// tells the operator the running interface still has the peer.
			fmt.Printf("Auto-suspend on %s: %v\n", iface, err)
		}
	}
}

// publishSuspension reports one automatic suspension. The text is English
// because it leaves the panel: the page is translated for the browser that
// reads it, a webhook has one reader the panel cannot ask.
func (m *Manager) publishSuspension(it pendingSuspension) {
	data := map[string]string{
		"client_id": it.clientID, "client_name": it.clientName,
		"server_id": it.serverID, "server_name": it.serverName,
	}
	if it.cause == "quota" {
		m.publish(events.ClientQuota, events.SeverityWarning,
			fmt.Sprintf("Client %q used up its traffic", it.clientName),
			fmt.Sprintf("Client %q on server %q reached its allowance and was suspended.", it.clientName, it.serverName),
			data)
		return
	}
	m.publish(events.ClientExpired, events.SeverityWarning,
		fmt.Sprintf("Client %q expired", it.clientName),
		fmt.Sprintf("Client %q on server %q reached its expiry and was suspended.", it.clientName, it.serverName),
		data)
}

// autoSuspendLocked suspends a client whose expiry passed or whose traffic
// limit is used up, and records which of the two it was. For an expiry the
// schedule is cleared, so the time fires once: a client switched back on by
// hand afterwards stays on instead of being suspended again on the next tick.
// The condition is checked again under the write lock, since the limit or the
// time may have been raised or cleared since findDue read it; an empty
// ifaceName means there was nothing to do.
func (m *Manager) autoSuspendLocked(serverID, clientID, cause string, now float64) (ifaceName string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	srv, client := m.findClient(serverID, clientID)
	// A missing status means an old config; the migration fills it in, and
	// until it runs anything that does not say "suspended" is active.
	if srv == nil || client == nil || client.Status == "suspended" {
		return "", nil
	}
	switch cause {
	case "expiry":
		if client.SuspendAt == nil || now < *client.SuspendAt {
			return "", nil
		}
	case "quota":
		if !quotaReached(client) {
			return "", nil
		}
	default:
		return "", nil
	}

	if err := wgconf.ParkPeer(srv.ConfigPath, client); err != nil {
		return "", err
	}
	client.Status = "suspended"
	client.SuspendReason = cause
	// Cleared only once the peer is out of the live config: a pass that
	// failed to park it must leave the deadline in place, or the client
	// would stay up and never be looked at again.
	if cause == "expiry" {
		client.SuspendAt = nil
	}

	return srv.Interface, nil
}

// findDue locks and returns all active clients that have passed their expiry
// or used up their traffic limit. An expiry is reported ahead of a quota the
// client also happens to have reached: both take it off the interface, but the
// row says "expired" rather than "out of traffic", which is the more useful
// fact when a deadline passed as well.
func (m *Manager) findDue(now float64) []pendingSuspension {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var items []pendingSuspension
	for _, srv := range m.cfg.Servers {
		for _, c := range srv.Clients {
			if c.Status == "suspended" {
				continue
			}
			item := pendingSuspension{serverID: srv.ID, clientID: c.ID, serverName: srv.Name, clientName: c.Name}
			switch {
			case c.SuspendAt != nil && now >= *c.SuspendAt:
				item.cause = "expiry"
				items = append(items, item)
			case quotaReached(&c):
				item.cause = "quota"
				items = append(items, item)
			}
		}
	}
	return items
}
