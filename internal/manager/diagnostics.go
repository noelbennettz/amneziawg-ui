package manager

import (
	"fmt"
	"os"
	"strings"
	"time"

	"amneziawg-web-ui/internal/publicip"
	"amneziawg-web-ui/web-ui/api"
)

// The diagnostics page: what is wrong right now, expressed as rows with a
// severity and a sentence about what to do.
//
// It answers the question a self-hoster actually asks - "why can a client not
// connect?" - by checking the things that break in this panel and nowhere
// else: a missing tunnel device, a firewall script that could not write its
// rules, a public address that moved, an interface that was up and is gone.
// Everything it needs is already known to the manager; the expensive parts are
// one awg call and one iptables script per server, which is why the answer is
// cached for a moment.

const (
	// diagnosticsTTL is how long an answer stands. The page refreshes itself,
	// and each answer runs the firewall script once per server.
	diagnosticsTTL = 10 * time.Second
	// handshakeWindow is how long a running server with clients may go
	// without a handshake before the page says so. It is not proof of
	// anything - nobody may be using the tunnel - which is why it warns
	// instead of failing.
	handshakeWindow = 30 * time.Minute
	// Disk thresholds, as percentages of the volume's capacity.
	warnDiskPercent = 85
	failDiskPercent = 95
)

// Diagnostics returns the current answer, cached for diagnosticsTTL and with
// the proxy check added for this request: whether a forwarded header arrived
// is a property of the request, not of the panel.
func (m *Manager) Diagnostics(proxyHeader string) api.Diagnostics {
	m.diagMu.Lock()
	defer m.diagMu.Unlock()

	if m.diagAt.IsZero() || time.Since(m.diagAt) > diagnosticsTTL {
		m.diag = m.collectDiagnostics()
		m.diagAt = time.Now()
	}

	out := m.diag
	out.Checks = append(append([]api.DiagnosticCheck{}, m.diag.Checks...), proxyCheck(m.settings.TrustProxy, proxyHeader))
	return out
}

// collectDiagnostics runs every check. Caller holds diagMu.
func (m *Manager) collectDiagnostics() api.Diagnostics {
	now := time.Now()
	out := api.Diagnostics{
		GeneratedAt: float64(now.Unix()),
		Checks:      []api.DiagnosticCheck{},
		Servers:     []api.DiagnosticServer{},
		Host:        m.host.Metrics(),
		Events:      m.Events(0),
		Deliveries:  m.Deliveries(0),
	}

	if m.tools.Available() {
		out.Checks = append(out.Checks, diagCheck("tools", "ok",
			"amneziawg-tools", "awg and awg-quick are installed.", ""))
	} else {
		out.Checks = append(out.Checks, diagCheck("tools", "fail",
			"amneziawg-tools",
			"awg or awg-quick is missing from the container: servers can be configured, but none can be started.",
			"Use the project's image rather than a stripped-down base."))
	}

	if _, err := os.Stat("/dev/net/tun"); err == nil {
		out.Checks = append(out.Checks, diagCheck("tun", "ok",
			"Tunnel device", "/dev/net/tun is present.", ""))
	} else {
		out.Checks = append(out.Checks, diagCheck("tun", "fail",
			"Tunnel device",
			"/dev/net/tun is missing, so no tunnel can be created.",
			"Run the container with --device /dev/net/tun and --cap-add NET_ADMIN."))
	}

	if _, err := os.Stat(m.settings.FirstRunPasswordFile); err == nil {
		out.Checks = append(out.Checks, diagCheck("firstrun", "warn",
			"First-start password",
			"The password generated on the first start is still on the volume.",
			"Log in once: the file is deleted after the first successful login."))
	} else {
		out.Checks = append(out.Checks, diagCheck("firstrun", "ok",
			"First-start password", "There is no first-start password left on the volume.", ""))
	}

	if m.settings.TOTPSecret == "" {
		out.Checks = append(out.Checks, diagCheck("totp", "info",
			"Second factor",
			"No TOTP secret is configured, so the password alone opens the panel.",
			"Set WEB_UI_TOTP_SECRET to ask for a code as well."))
	} else {
		out.Checks = append(out.Checks, diagCheck("totp", "ok",
			"Second factor", "A TOTP code is required at login.", ""))
	}

	if m.settings.AuditLog {
		out.Checks = append(out.Checks, diagCheck("audit", "ok",
			"Audit log", "Logins and API changes are recorded.", ""))
	} else {
		out.Checks = append(out.Checks, diagCheck("audit", "info",
			"Audit log",
			"The audit log is off, so logins and changes are not recorded.",
			"Set WEB_UI_AUDIT_LOG=1 to keep them."))
	}

	out.Checks = append(out.Checks, diskCheck(out.Host.Storage))
	out.Checks = append(out.Checks, m.endpointCheck())
	out.Checks = append(out.Checks, m.dnsCheck())
	out.Checks = append(out.Checks, m.serversCheck(&out))
	return out
}

// diskCheck reads the volume's free space: a panel whose disk is full cannot
// write a client into a config, and that failure looks like a bug everywhere
// else.
func diskCheck(storage api.UsageMetrics) api.DiagnosticCheck {
	if storage.Total == 0 {
		return diagCheck("disk", "info", "Storage", "The volume's capacity could not be read.", "")
	}
	percent := int(storage.Used * 100 / storage.Total)
	switch {
	case percent >= failDiskPercent:
		return diagCheck("disk", "fail", "Storage",
			fmt.Sprintf("The disk is %d%% full (%s free).", percent, api.FormatBytes(float64(storage.Total-storage.Used))),
			"Free space on the host, or move the volume.")
	case percent >= warnDiskPercent:
		return diagCheck("disk", "warn", "Storage",
			fmt.Sprintf("The disk is %d%% full (%s free).", percent, api.FormatBytes(float64(storage.Total-storage.Used))),
			"Free space before it fills: a full volume cannot write configs.")
	default:
		return diagCheck("disk", "ok", "Storage",
			fmt.Sprintf("%d%% of %s used.", percent, api.FormatBytes(float64(storage.Total))), "")
	}
}

// endpointCheck compares what clients are told to dial with what detection
// found. An endpoint that differs on purpose - a host name - is fine; an
// address that could not be detected at all is not, because every config
// handed out carries the placeholder and none of them can connect.
func (m *Manager) endpointCheck() api.DiagnosticCheck {
	detected := m.PublicIP()
	if detected == "" || detected == publicip.Unknown {
		return diagCheck("endpoint", "fail", "Public address",
			"No public address could be detected, so new client configs carry "+publicip.Unknown+", which no client can connect to.",
			"Set the server's endpoint by hand, or give the host a public address and press Refresh IP.")
	}

	var custom []string
	for _, srv := range m.copyServers() {
		if srv.Endpoint != "" && srv.Endpoint != detected && srv.Endpoint != srv.PublicIP {
			custom = append(custom, fmt.Sprintf("%s dials %s", srv.Name, srv.Endpoint))
		}
	}
	if len(custom) > 0 {
		return diagCheck("endpoint", "info", "Public address",
			fmt.Sprintf("Detected %s. %s.", detected, strings.Join(custom, "; ")), "")
	}
	return diagCheck("endpoint", "ok", "Public address",
		fmt.Sprintf("Detected %s, and every server hands that address to its clients.", detected), "")
}

// serversCheck walks the servers: their interfaces, the firewall rules behind
// them, and whether anything has reached them lately.
func (m *Manager) serversCheck(out *api.Diagnostics) api.DiagnosticCheck {
	servers := m.copyServers()
	if len(servers) == 0 {
		return diagCheck("servers", "info", "Servers", "No servers are configured yet.", "")
	}

	now := time.Now()
	running, clients := 0, 0
	newestHandshake := time.Duration(-1)
	var firewallProblems []string

	for i := range servers {
		srv := &servers[i]
		status := m.serverStatus(srv.Interface)
		fact := api.DiagnosticServer{
			ID: srv.ID, Name: srv.Name, Interface: srv.Interface,
			Status: status, Endpoint: m.endpointFor(srv), Detected: m.PublicIP(),
			Clients: len(srv.Clients), LastHandshake: -1,
		}
		if status == "running" {
			running++
			clients += len(srv.Clients)
			if peers := m.tools.ShowPeers(srv.Interface); peers != nil {
				for _, c := range srv.Clients {
					peer, ok := peers[c.ClientPublicKey]
					if !ok || peer.HandshakeAt.IsZero() {
						continue
					}
					age := now.Sub(peer.HandshakeAt)
					if fact.LastHandshake < 0 || age.Seconds() < fact.LastHandshake {
						fact.LastHandshake = age.Seconds()
					}
					if newestHandshake < 0 || age < newestHandshake {
						newestHandshake = age
					}
				}
			}
		}
		out.Servers = append(out.Servers, fact)

		if test, err := m.IPTablesCheck(srv.ID); err == nil {
			for _, nat := range []struct {
				name  string
				state string
			}{{"IPv4", test.NAT4.State}, {"IPv6", test.NAT6.State}} {
				if problem := natProblem(nat.state); problem != "" {
					firewallProblems = append(firewallProblems, fmt.Sprintf("%s %s on %s", nat.name, problem, srv.Name))
				}
			}
		}
	}

	severity, detail := "ok", fmt.Sprintf("%d of %d servers running, %d clients.", running, len(servers), clients)
	action := ""
	if running < len(servers) && running > 0 {
		severity = "warn"
		action = "Start the stopped servers, or check why they are down."
	}
	if running == 0 {
		severity = "warn"
		detail = fmt.Sprintf("None of the %d servers is running.", len(servers))
		action = "Start a server: no client can connect while every interface is down."
	}

	switch {
	case len(firewallProblems) > 0:
		return diagCheck("servers", "fail", "Servers",
			detail+" Firewall: "+strings.Join(firewallProblems, "; ")+".",
			"Check the NAT rules - without them clients connect and reach nothing.")
	case running > 0 && clients > 0 && (newestHandshake < 0 || newestHandshake > handshakeWindow):
		when := "never"
		if newestHandshake >= 0 {
			when = fmt.Sprintf("%s ago", newestHandshake.Round(time.Second))
		}
		return diagCheck("servers", "warn", "Servers",
			fmt.Sprintf("%s The last handshake on any running server was %s.", detail, when),
			"If somebody is trying to connect, the UDP port is probably not reachable from outside.")
	}
	return diagCheck("servers", severity, "Servers", detail, action)
}

// natProblem words what the firewall script decided, or "" when it is fine.
func natProblem(state string) string {
	switch state {
	case "", "ok":
		return ""
	case "ula-only":
		return "has no public address (clients get IPv6 with no route out)"
	case "no-route":
		return "has no default route"
	case "no-address":
		return "has no address to masquerade onto"
	case "unavailable":
		return "cannot be managed (ip6tables is missing)"
	case "failed":
		return "rejected its rules"
	default:
		return "is in an unknown state"
	}
}

// proxyCheck compares what the operator configured with what arrived.
func proxyCheck(trustProxy bool, forwarded string) api.DiagnosticCheck {
	hasHeader := strings.TrimSpace(forwarded) != ""
	switch {
	case hasHeader && !trustProxy:
		return diagCheck("proxy", "warn", "Reverse proxy",
			"Requests arrive with X-Forwarded-For, but WEB_UI_TRUST_PROXY is off: every login counts against the proxy's address, so one attacker can lock everybody out, and failed logins are recorded against the proxy.",
			"Set WEB_UI_TRUST_PROXY=1 if every request really does come through that proxy.")
	case hasHeader && trustProxy:
		return diagCheck("proxy", "ok", "Reverse proxy",
			"Requests come through a proxy and their forwarded address is used.", "")
	case trustProxy:
		return diagCheck("proxy", "warn", "Reverse proxy",
			"WEB_UI_TRUST_PROXY is on, but this request carried no X-Forwarded-For: either nothing is in front of the panel, or the proxy does not set it. Addresses are then read from the connection and the limiter counts the wrong thing.",
			"Turn WEB_UI_TRUST_PROXY off when the panel is reached directly.")
	}
	return diagCheck("proxy", "ok", "Reverse proxy",
		"The panel is reached directly; the connection address is used.", "")
}

// diagCheck is the one constructor, so every row is shaped the same way.
func diagCheck(id, severity, title, detail, action string) api.DiagnosticCheck {
	return api.DiagnosticCheck{ID: id, Severity: severity, Title: title, Detail: detail, Action: action}
}
