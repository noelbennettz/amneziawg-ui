package manager

import (
	"time"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/awg"
)

// trafficSampleInterval is how often the background sampler refreshes the
// snapshot every request reads. Ten seconds keeps the five-minute traffic
// graph smooth (the online window is three minutes) while cutting the awg
// process rate in half compared with the old five-second poll.
const trafficSampleInterval = 10 * time.Second

// hostMetricsTTL is how long one host reading is reused. The host gauges
// change slowly and reading them touches procfs and statfs; a background
// traffic sample every ten seconds does not need a fresh reading each time.
const hostMetricsTTL = 30 * time.Second

// TrafficSnapshot returns the peer counters of every server, plus the host's
// own gauges, from the background sampler's latest snapshot. Requests never
// start a collector: an open tab polls this, and polling must not block on
// awg or stack up handlers behind a mutex. If no sample exists yet (a test
// manager that never called Start, or the first request before the sampler's
// first round), it collects once synchronously.
func (m *Manager) TrafficSnapshot() api.TrafficSnapshot {
	if snap := m.traffic.Load(); snap != nil {
		return *snap
	}

	m.collectMu.Lock()
	defer m.collectMu.Unlock()
	if snap := m.traffic.Load(); snap != nil {
		return *snap
	}
	snap := m.collectTraffic()
	m.traffic.Store(&snap)
	return snap
}

// runTrafficSampler keeps the shared snapshot current for the life of the
// process. One collector serves every open tab and every API caller.
func (m *Manager) runTrafficSampler() {
	m.collectAndStore()
	ticker := time.NewTicker(trafficSampleInterval)
	defer ticker.Stop()
	for range ticker.C {
		m.collectAndStore()
	}
}

// collectAndStore runs one collection pass and publishes its result.
// Caller must not hold collectMu.
func (m *Manager) collectAndStore() api.TrafficSnapshot {
	m.collectMu.Lock()
	defer m.collectMu.Unlock()
	snap := m.collectTraffic()
	m.traffic.Store(&snap)
	return snap
}

// systemMetrics returns the cached host reading, refreshing it at most every
// hostMetricsTTL.
func (m *Manager) systemMetrics() api.SystemMetrics {
	m.hostMetricsMu.Lock()
	defer m.hostMetricsMu.Unlock()
	if m.hostMetricsAt.IsZero() || time.Since(m.hostMetricsAt) >= hostMetricsTTL {
		m.hostMetrics = m.host.Metrics()
		m.hostMetricsAt = time.Now()
	}
	return m.hostMetrics
}

// quietTTL is how long an interface awg had nothing to say about is left
// alone. A stopped interface costs two processes per poll - the dump call
// fails, and the plain listing it falls back to fails as well - and has no
// counters to report, so asking four times a minute buys nothing. Twenty
// seconds keeps a server that was just started from waiting long for its first
// numbers.
const quietTTL = 20 * time.Second

// collectTraffic walks every server and asks awg for its peers. Servers that
// are down contribute no entry at all; the page keeps the last counters it
// showed for their clients and only clears their presence lights.
//
// The peers come from one `awg show all dump` when there is more than one
// interface to ask about, and from one call per interface otherwise: the kernel
// dumps a peer table per call either way, so the saving is the processes - a
// background sample shared by every open tab should not cost two forks per
// server. An awg without that form is asked the old way, once per interface.
func (m *Manager) collectTraffic() api.TrafficSnapshot {
	servers := m.copyTrafficSources()
	dump, batched := m.peersForAll(len(servers))

	clientTraffic := map[string]map[string]api.ClientTraffic{}
	serverTraffic := map[string]api.InterfaceTraffic{}
	for i := range servers {
		srv := &servers[i]
		peers, ok := m.peersOf(srv.iface, dump, batched)
		if !ok {
			continue
		}
		// Peers coming back is the interface being up, and this poll is
		// the most frequent one: noting it here is what keeps the uptime
		// running from the first sighting.
		m.noteServerStatus(srv.iface, "running")
		if t := peerTraffic(srv, peers); len(t) > 0 {
			clientTraffic[srv.id] = t
		}
		var rx, tx uint64
		for _, p := range peers {
			rx += p.RXBytes
			tx += p.TXBytes
		}
		serverTraffic[srv.id] = api.InterfaceTraffic{
			RX: api.FormatBytes(float64(rx)), TX: api.FormatBytes(float64(tx)),
			RXBytes: rx, TXBytes: tx,
			UptimeSeconds: m.interfaceUptime(srv.iface),
		}
	}

	return api.TrafficSnapshot{
		Timestamp:     float64(time.Now().Unix()),
		ClientTraffic: clientTraffic,
		ServerTraffic: serverTraffic,
		System:        m.systemMetrics(),
	}
}

// peersForAll asks awg about every interface at once, and reports false when
// the caller should ask per interface instead: there is a single interface to
// ask about, or the installed awg does not have the batch form.
func (m *Manager) peersForAll(count int) (map[string]map[string]awg.PeerStats, bool) {
	if count < 2 {
		return nil, false
	}
	return m.tools.ShowPeersAll()
}

// peersOf is one server's peer counters, from the batch answer when there is
// one and from its own call otherwise. ok is false when the interface has
// nothing to report - it is down, or it is inside the quiet window a failed
// call bought - and the caller skips it.
func (m *Manager) peersOf(iface string, dump map[string]map[string]awg.PeerStats, batched bool) (map[string]awg.PeerStats, bool) {
	if batched {
		// An interface the answer does not name is one the kernel does not
		// have: nothing to ask again, and nothing to report.
		peers, ok := dump[iface]
		if !ok {
			m.markQuiet(iface)
			return nil, false
		}
		m.wake(iface)
		return peers, true
	}

	if m.isQuiet(iface) {
		return nil, false
	}
	peers := m.tools.ShowPeers(iface)
	if peers == nil {
		m.markQuiet(iface)
		return nil, false
	}
	m.wake(iface)
	return peers, true
}

// onlineWindow is how old a handshake may be for the peer to count as
// online. WireGuard renews the session every two minutes while traffic
// flows and drops the keys after three (REJECT_AFTER_TIME): a peer quiet for
// longer than that has no live session.
const onlineWindow = 3 * time.Minute

// peerTraffic joins what `awg show` reports with the clients the server
// owns, keyed by client ID. srv is a snapshot, so no lock is needed.
func peerTraffic(srv *trafficServer, peers map[string]awg.PeerStats) map[string]api.ClientTraffic {
	result := make(map[string]api.ClientTraffic, len(srv.clients))
	now := time.Now()
	for _, c := range srv.clients {
		p, ok := peers[c.publicKey]
		if !ok {
			p = awg.PeerStats{LastHandshake: "Never"}
		}
		result[c.id] = api.ClientTraffic{
			Received:      api.FormatBytes(float64(p.RXBytes)),
			Sent:          api.FormatBytes(float64(p.TXBytes)),
			LastHandshake: p.LastHandshake,
			Endpoint:      p.Endpoint,
			Online:        !p.HandshakeAt.IsZero() && now.Sub(p.HandshakeAt) < onlineWindow,
		}
	}
	return result
}

// isQuiet reports whether awg recently had nothing for this interface.
func (m *Manager) isQuiet(iface string) bool {
	m.quietMu.Lock()
	defer m.quietMu.Unlock()
	until, ok := m.quiet[iface]
	if !ok {
		return false
	}
	if time.Now().After(until) {
		delete(m.quiet, iface)
		return false
	}
	return true
}

// markQuiet keeps the next polls off an interface awg could not answer for.
func (m *Manager) markQuiet(iface string) {
	m.quietMu.Lock()
	defer m.quietMu.Unlock()
	if m.quiet == nil {
		m.quiet = map[string]time.Time{}
	}
	m.quiet[iface] = time.Now().Add(quietTTL)
}

// wake drops a quiet mark, so a server that was just started is asked about on
// the next poll rather than after the mark expires.
func (m *Manager) wake(iface string) {
	m.quietMu.Lock()
	defer m.quietMu.Unlock()
	delete(m.quiet, iface)
}
