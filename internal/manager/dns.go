package manager

import (
	"fmt"
	"slices"
	"strings"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/dnsproxy"
)

// The DNS half of a server: what a client config gets, and the forwarder that
// makes it work. A server with DNSViaServer on hands out its own tunnel
// address, so a client never needs to know which public resolver the network
// it is sitting in happens to allow.

// effectiveDNS is what a client config carries. The custom list is kept while
// the switch is on, so turning it off needs no retyping.
func (m *Manager) effectiveDNS(srv *api.Server) []string {
	if srv.DNSViaServer {
		if addresses := serverDNSAddresses(srv); len(addresses) > 0 {
			return addresses
		}
	}
	return slices.Clone(srv.DNS)
}

// serverDNSAddresses is the server's own addresses on its tunnel, in the
// order a resolver list should try them: IPv4 first, then IPv6.
func serverDNSAddresses(srv *api.Server) []string {
	out := make([]string, 0, 2)
	if srv.ServerIP != "" {
		out = append(out, srv.ServerIP)
	}
	if srv.ServerIPV6 != "" {
		out = append(out, srv.ServerIPV6)
	}
	return out
}

// startDNSForwarder brings up the proxy for one server. Callers must not hold
// m.mu: binding a listener is a host operation, and a server can be started
// while another request is reading the config.
func (m *Manager) startDNSForwarder(srv api.Server) {
	m.forwardersOpMu.Lock()
	defer m.forwardersOpMu.Unlock()
	m.startDNSForwarderLocked(srv)
}

func (m *Manager) startDNSForwarderLocked(srv api.Server) {
	if m.forwarders == nil || !srv.DNSViaServer {
		return
	}
	addresses := serverDNSAddresses(&srv)
	if len(addresses) == 0 {
		fmt.Printf("Server %s: DNS via server is on, but the server has no tunnel address to listen on\n", srv.Name)
		return
	}

	forwarder := dnsproxy.New(addresses, dnsproxy.Options{})
	if err := forwarder.Start(); err != nil {
		fmt.Printf("Server %s: DNS forwarder: %v\n", srv.Name, err)
	}
	if len(forwarder.ListenAddresses()) == 0 {
		forwarder.Stop()
		return
	}

	m.forwardersMu.Lock()
	old := m.forwarders[srv.Interface]
	m.forwarders[srv.Interface] = forwarder
	m.forwardersMu.Unlock()
	if old != nil {
		old.Stop()
	}

	fmt.Printf("Server %s: clients use it as DNS on %s, forwarded to %s\n",
		srv.Name,
		strings.Join(forwarder.ListenAddresses(), ", "),
		strings.Join(forwarder.Upstreams(), ", "))
}

// stopDNSForwarder tears one down. It is safe when there is none.
func (m *Manager) stopDNSForwarder(iface string) {
	m.forwardersOpMu.Lock()
	defer m.forwardersOpMu.Unlock()
	m.stopDNSForwarderLocked(iface)
}

func (m *Manager) stopDNSForwarderLocked(iface string) {
	if m.forwarders == nil {
		return
	}
	m.forwardersMu.Lock()
	forwarder := m.forwarders[iface]
	delete(m.forwarders, iface)
	m.forwardersMu.Unlock()
	if forwarder != nil {
		forwarder.Stop()
	}
}

// reconcileDNSForwarders makes the running proxies match the servers: one for
// every running server with the switch on, none for the rest. It is what a
// toggle and a panel restart use, so a server that was already up when the
// process started gets its proxy too.
func (m *Manager) reconcileDNSForwarders() {
	m.forwardersOpMu.Lock()
	defer m.forwardersOpMu.Unlock()
	if m.forwarders == nil {
		return
	}

	desired := map[string]bool{}
	for _, srv := range m.copyServers() {
		if !srv.DNSViaServer || m.serverStatus(srv.Interface) != "running" {
			continue
		}
		desired[srv.Interface] = true
		if !m.dnsForwarderListening(srv.Interface) {
			m.startDNSForwarderLocked(srv)
		}
	}

	m.forwardersMu.Lock()
	var stale []string
	for iface := range m.forwarders {
		if !desired[iface] {
			stale = append(stale, iface)
		}
	}
	m.forwardersMu.Unlock()
	for _, iface := range stale {
		m.stopDNSForwarderLocked(iface)
	}
}

// dnsForwarderListening reports whether the proxy for an interface has at
// least one listener. A forwarder that exists but bound nothing is not a
// working one.
func (m *Manager) dnsForwarderListening(iface string) bool {
	if m.forwarders == nil {
		return false
	}
	m.forwardersMu.Lock()
	defer m.forwardersMu.Unlock()
	forwarder := m.forwarders[iface]
	return forwarder != nil && len(forwarder.ListenAddresses()) > 0
}

// dnsCheck is the diagnostics row for the DNS proxy: whether clients are
// pointed at the server, whether the server has an upstream to forward to,
// and whether every running server actually has a listener.
func (m *Manager) dnsCheck() api.DiagnosticCheck {
	servers := m.copyServers()
	enabled := 0
	answering := 0
	for i := range servers {
		if !servers[i].DNSViaServer {
			continue
		}
		enabled++
		if m.serverStatus(servers[i].Interface) == "running" {
			answering++
		}
	}
	if enabled == 0 {
		return diagCheck("dns", "info", "DNS",
			"Clients use the resolver list stored on each server.",
			"Turn on \"Use this server as DNS\" when the network blocks the public resolvers a config would otherwise carry.")
	}

	upstreams := dnsproxy.Nameservers("/etc/resolv.conf")
	if len(upstreams) == 0 {
		return diagCheck("dns", "fail", "DNS",
			"Servers hand their tunnel address to clients, but no nameserver could be read from /etc/resolv.conf.",
			"Give the container a resolver; Docker normally writes one there, or set the service's dns: entry.")
	}

	var missing []string
	for i := range servers {
		srv := &servers[i]
		if srv.DNSViaServer && m.serverStatus(srv.Interface) == "running" && !m.dnsForwarderListening(srv.Interface) {
			missing = append(missing, srv.Name)
		}
	}
	if len(missing) > 0 {
		return diagCheck("dns", "warn", "DNS",
			fmt.Sprintf("No DNS listener is answering on %s.", strings.Join(missing, ", ")),
			"Restart the server, and check the container log for a bind error on port 53.")
	}

	return diagCheck("dns", "ok", "DNS",
		fmt.Sprintf("%d running server(s) answer DNS on their tunnel address and forward to %s.", answering, strings.Join(upstreams, ", ")),
		"")
}
