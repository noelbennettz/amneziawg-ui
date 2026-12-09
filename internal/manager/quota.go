package manager

import (
	"slices"
	"time"

	"amneziawg-web-ui/internal/api"
)

// Quota accounting.
//
// awg reports peer counters that are cumulative since the interface - or the
// peer - came up, and that fall back to zero whenever either is re-created.
// The quota a client is held to is neither: it is a total the panel owns, so
// the counter is turned into one here. Each pass differences the interface's
// reading against the sample stored with the client, and a reading that went
// backwards rebaselines instead of subtracting.
//
// Storing the sample with the client is what makes the total survive a
// restart. Without it a restarted backend would read the whole cumulative
// counter again and charge every client twice for traffic it had already
// recorded.

// accrueTraffic samples the peer counters of every server and adds what has
// been used since the last sample to the clients that carry a limit,
// reporting whether the config changed and therefore needs saving. Clients
// without a limit are not tracked: their counters are on the page already,
// and rewriting the config every minute to record a figure nobody asked for
// is not worth it.
func (m *Manager) accrueTraffic() bool {
	servers := m.copyServers()
	now := time.Now().Unix()

	// The same batch the traffic poll uses: a pass that has to read several
	// interfaces asks once for all of them.
	dump, batched := m.peersForAll(quotaServerCount(servers))

	type sample struct {
		serverID, clientID string
		rx, tx             uint64
	}
	var samples []sample
	for i := range servers {
		srv := &servers[i]
		// A server whose clients have no limit is not asked at all: that is
		// the whole panel when nobody uses quotas, and it should not pay for
		// a process a minute.
		if !slices.ContainsFunc(srv.Clients, func(c api.Client) bool { return c.TrafficLimit > 0 }) {
			continue
		}
		peers, ok := m.peersOf(srv.Interface, dump, batched)
		if !ok {
			continue
		}
		for _, c := range srv.Clients {
			if c.TrafficLimit == 0 {
				continue
			}
			// A peer the interface does not list is a suspended client, or
			// one it has not loaded yet. There is nothing to difference,
			// and the stored sample stays where it was.
			p, ok := peers[c.ClientPublicKey]
			if !ok {
				continue
			}
			samples = append(samples, sample{srv.ID, c.ID, p.RXBytes, p.TXBytes})
		}
	}
	if len(samples) == 0 {
		return false
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	for _, s := range samples {
		srv, client := m.findClient(s.serverID, s.clientID)
		if srv == nil || client == nil || client.TrafficLimit == 0 {
			continue
		}
		if accrueClient(client, s.rx, s.tx, now) {
			changed = true
		}
	}
	return changed
}

// quotaServerCount is how many servers a quota pass has to read, which is what
// decides whether one batch call is worth it.
func quotaServerCount(servers []api.Server) int {
	n := 0
	for i := range servers {
		if slices.ContainsFunc(servers[i].Clients, func(c api.Client) bool { return c.TrafficLimit > 0 }) {
			n++
		}
	}
	return n
}

// accrueClient folds one counter reading into a client's total. The first
// reading after a reset only becomes the baseline: the counters are
// cumulative for the client's whole life, and charging the quota for traffic
// from before it was set - or before the counter was zeroed - would suspend
// somebody for bytes they never spent under this limit.
func accrueClient(c *api.Client, rx, tx uint64, now int64) bool {
	if c.TrafficBaseAt == 0 {
		c.TrafficRXBase, c.TrafficTXBase, c.TrafficBaseAt = rx, tx, float64(now)
		return true
	}
	if rx == c.TrafficRXBase && tx == c.TrafficTXBase {
		return false
	}

	var delta uint64
	if rx >= c.TrafficRXBase {
		delta += rx - c.TrafficRXBase
	}
	if tx >= c.TrafficTXBase {
		delta += tx - c.TrafficTXBase
	}
	c.TrafficUsed += delta
	c.TrafficRXBase, c.TrafficTXBase, c.TrafficBaseAt = rx, tx, float64(now)
	return true
}

// quotaReached reports whether a client has used up the traffic it is allowed.
func quotaReached(c *api.Client) bool {
	return c.TrafficLimit > 0 && c.TrafficUsed >= c.TrafficLimit
}

// ResetClientTraffic zeroes a client's counter and leaves the limit alone:
// the operator's way to hand out a fresh allowance, and what activating a
// client that ran out does on its own.
func (m *Manager) ResetClientTraffic(serverID, clientID string) (*api.Client, string, error) {
	clientCopy, err := m.updateClientLocked(serverID, clientID, func(client *api.Client) {
		client.TrafficUsed = 0
		client.TrafficBaseAt = 0
	})
	if err != nil {
		return nil, "", err
	}

	m.saveOrLog("traffic reset")
	return clientCopy, "traffic counter reset", nil
}
