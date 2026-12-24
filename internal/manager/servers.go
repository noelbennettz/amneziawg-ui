package manager

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/awg"
	"amneziawg-web-ui/internal/netutil"
	"amneziawg-web-ui/internal/wgconf"
)

// Servers returns all servers with their current live status.
//
// Status is filled in from the kernel rather than read out of the config: the
// stored field is only the last thing this process observed, and the
// interface can go up or down without it. The lookups happen between the two
// locks, not under one - this is what every dashboard poll calls, and holding
// the write lock across a shell command per server would stall every other
// request for as long as that takes.
func (m *Manager) Servers() []api.Server {
	servers := m.copyServers()

	for i := range servers {
		servers[i].Status = m.serverStatus(servers[i].Interface)
	}

	m.storeServerStatuses(servers)
	return servers
}

// storeServerStatuses keeps the config's echo of the status current, in
// memory only. It is not persisted: the kernel is asked on every read anyway,
// so writing an observation to disk would rewrite a file full of private keys
// on a plain dashboard poll and still tell the next reader nothing it can
// trust.
func (m *Manager) storeServerStatuses(observed []api.Server) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for i := range observed {
		if srv := m.findServer(observed[i].ID); srv != nil {
			srv.Status = observed[i].Status
		}
	}
}

// ServerInfo is the detailed view of one server: its fields, its clients and
// the head of its .conf.
func (m *Manager) ServerInfo(id string) (api.ServerInfo, error) {
	srv, ok := m.Server(id)
	if !ok {
		return api.ServerInfo{}, serverNotFound(id)
	}

	status := m.serverStatus(srv.Interface)
	clients := m.Clients(id)

	return api.ServerInfo{
		ID:                 srv.ID,
		Name:               srv.Name,
		Protocol:           srv.Protocol,
		Port:               srv.Port,
		Status:             status,
		Interface:          srv.Interface,
		ConfigPath:         srv.ConfigPath,
		PublicIP:           srv.PublicIP,
		ServerIP:           srv.ServerIP,
		Subnet:             srv.Subnet,
		SubnetV6:           srv.SubnetV6,
		ServerIPV6:         srv.ServerIPV6,
		MTU:                srv.MTU,
		Endpoint:           m.endpointFor(&srv),
		ObfuscationEnabled: srv.ObfuscationEnabled,
		ObfuscationParams:  srv.ObfuscationParams,
		ClientsCount:       len(clients),
		Clients:            clients,
		CreatedAt:          srv.CreatedAt,
		PublicKey:          srv.ServerPublicKey,
		DNS:                m.effectiveDNS(&srv),
		DNSViaServer:       srv.DNSViaServer,
		DefaultISettings:   wgconf.DefaultISettings(),
	}, nil
}

// ServerConfig is a server's .conf as it sits on disk, with its identity.
func (m *Manager) ServerConfig(id string) (api.ServerConfig, error) {
	srv, ok := m.Server(id)
	if !ok {
		return api.ServerConfig{}, serverNotFound(id)
	}
	data, err := os.ReadFile(srv.ConfigPath)
	if err != nil {
		return api.ServerConfig{}, fmt.Errorf("config file %s: %w", srv.ConfigPath, ErrNotFound)
	}
	return api.ServerConfig{
		ServerID:      id,
		ServerName:    srv.Name,
		ConfigPath:    srv.ConfigPath,
		ConfigContent: string(data),
		Interface:     srv.Interface,
		PublicKey:     srv.ServerPublicKey,
	}, nil
}

// CreateServer creates a new WireGuard server configuration.
func (m *Manager) CreateServer(req api.CreateServerRequest) (*api.Server, error) {
	name := wgconf.SanitizeName(req.Name, "New Server")
	port := req.Port
	if port == 0 {
		port = m.settings.DefaultPort
	}
	if port < api.MinPort || port > api.MaxPort {
		return nil, fmt.Errorf("port must be between %d and %d, got %d: %w", api.MinPort, api.MaxPort, port, ErrInvalid)
	}
	if holder, ok := m.portInUse(port); ok {
		return nil, fmt.Errorf("port %d is already used by %s: %w", port, holder, ErrConflict)
	}
	subnet := strings.TrimSpace(req.Subnet)
	if subnet == "" {
		subnet = m.settings.DefaultSubnet
	}
	parsed, err := api.ParseSubnet(subnet)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	subnet = parsed.String()
	if holder, ok := m.subnetInUse(subnet); ok {
		return nil, fmt.Errorf("subnet %s overlaps %s: %w", subnet, holder, ErrConflict)
	}

	// A caller that names an IPv6 subnet gets that one; everyone else gets a
	// free ULA /64 below, once the server has an ID to name it after.
	subnetV6 := strings.TrimSpace(req.SubnetV6)
	if subnetV6 != "" {
		parsedV6, err := api.ParseSubnetV6(subnetV6)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		subnetV6 = parsedV6.String()
		if holder, ok := m.subnetInUse(subnetV6); ok {
			return nil, fmt.Errorf("IPv6 subnet %s overlaps %s: %w", subnetV6, holder, ErrConflict)
		}
	}
	mtu := req.MTU
	if mtu == 0 {
		mtu = m.settings.DefaultMTU
	}
	if mtu < api.MinMTU || mtu > api.MaxMTU {
		return nil, fmt.Errorf("MTU must be between %d and %d, got %d: %w", api.MinMTU, api.MaxMTU, mtu, ErrInvalid)
	}

	// An empty endpoint is not "the detected address, frozen": it is left
	// empty in the config, and endpointFor falls back to the public IP the
	// backend detected last - which RefreshPublicIP keeps current. Copying
	// the detected address in here made the copy outrank the live one, so a
	// host whose IP changed (or whose first start could not reach the
	// internet) kept handing out the old address for good.
	endpoint := strings.TrimSpace(req.Endpoint)
	if endpoint != "" {
		// The endpoint is a host and nothing else: the server's own port is
		// appended wherever the line is written, so a port here would end up
		// in the config twice, and an unbracketed IPv6 literal would come
		// out as one long address no client can dial.
		host, err := api.ParseEndpoint(endpoint)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		endpoint = host
	}

	// A new server uses the resolver the container already has unless the
	// caller says otherwise. The custom list is still stored, so turning the
	// switch off later needs no retyping.
	dnsViaServer := true
	if req.DNSViaServer != nil {
		dnsViaServer = *req.DNSViaServer
	}

	dnsServers := parseDNS(req.DNS)
	if len(dnsServers) == 0 {
		dnsServers = m.settings.DNSServers
	}
	if !dnsViaServer && len(dnsServers) == 0 {
		return nil, fmt.Errorf("%w: at least one DNS server is required when the server does not answer DNS itself", ErrInvalid)
	}
	normalizedDNS, err := normalizeDNS(dnsServers)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	dnsServers = normalizedDNS

	enableObfuscation := m.settings.EnableObfuscation
	if req.Obfuscation != nil {
		enableObfuscation = *req.Obfuscation
	}

	autoStart := m.settings.AutoStart
	if req.AutoStart != nil {
		autoStart = *req.AutoStart
	}

	// AmneziaWG 1.0/1.5/2.0-only modes are no longer supported: enabling
	// obfuscation always means the full AmneziaWG 3.x parameter set,
	// including mandatory header protection.
	var obfParams *api.ObfuscationParams
	if enableObfuscation {
		if req.ObfuscationParams != nil {
			// A form that filled in some fields and left the rest alone
			// sends the set without them, and every missing number reads
			// back as zero. Complete it from a generated set rather than
			// handing awg(8) zeros it refuses.
			completed := completeObfuscationParams(req.ObfuscationParams, generateObfuscationParams(mtu), mtu)
			obfParams = &completed
		} else {
			p := generateObfuscationParams(mtu)
			obfParams = &p
		}
		if obfParams.HeaderProtectionKey == "" {
			obfParams.HeaderProtectionKey = awg.RandomKey()
		}
		if err := validateObfuscationParams(obfParams, mtu); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}

	// Key generation shells out to awg three times; it happens before the
	// lock, so a create does not stall every other request behind it.
	keys := m.tools.GenerateKeyPair()

	network, prefix := netutil.SplitCIDR(subnet)
	serverIP := netutil.ServerIP(network)
	if serverIP == "" {
		return nil, fmt.Errorf("%w: subnet %s has no usable server address", ErrInvalid, subnet)
	}

	// The checks and the insert are one critical section. Checking the port
	// and the subnet first and inserting later let two creates that arrived
	// together pass the same check, and the panel then held two servers whose
	// interfaces could not both bind the port or route the subnet.
	m.mu.Lock()

	// Pick the ID under the write lock so two creates cannot claim the same
	// interface/config file.
	serverID := m.nextServerIDLocked()
	ifaceName := "wg-" + serverID
	configPath := filepath.Join(m.settings.WireguardConfigDir, ifaceName+".conf")

	if holder, ok := m.portInUseLocked(port); ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("port %d is already used by %s: %w", port, holder, ErrConflict)
	}
	if holder, ok := m.subnetInUseLocked(subnet); ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("subnet %s overlaps %s: %w", subnet, holder, ErrConflict)
	}

	// The ULA /64 is named after the server ID, so an operator reading the
	// configs can tell which server an address belongs to; a collision with a
	// server that already holds that group moves on to the next one. It is
	// picked under the lock for the same reason the checks are.
	if subnetV6 == "" {
		subnetV6 = api.NextFreeSubnetV6(serverID, func(candidate string) bool {
			_, taken := m.subnetInUseLocked(candidate)
			return taken
		})
		if subnetV6 == "" {
			m.mu.Unlock()
			return nil, fmt.Errorf("no free IPv6 subnet left: %w", ErrConflict)
		}
	} else if holder, ok := m.subnetInUseLocked(subnetV6); ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("IPv6 subnet %s overlaps %s: %w", subnetV6, holder, ErrConflict)
	}

	networkV6, prefixV6 := netutil.SplitCIDR(subnetV6)
	serverIPV6 := netutil.ServerIPV6(networkV6)
	if serverIPV6 == "" {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: IPv6 subnet %s has no usable server address", ErrInvalid, subnetV6)
	}

	if err := wgconf.WriteServerConf(configPath, wgconf.ServerInterface{
		PrivateKey:  keys.Private,
		Address:     serverIP + "/" + prefix,
		AddressV6:   serverIPV6 + "/" + prefixV6,
		ListenPort:  port,
		MTU:         mtu,
		Obfuscation: obfParams,
	}); err != nil {
		m.mu.Unlock()
		return nil, err
	}

	srv := api.Server{
		ID:                 serverID,
		Name:               name,
		Protocol:           "wireguard",
		Port:               port,
		Status:             "stopped",
		Interface:          ifaceName,
		ConfigPath:         configPath,
		ServerPublicKey:    keys.Public,
		ServerPrivateKey:   keys.Private,
		Subnet:             subnet,
		ServerIP:           serverIP,
		SubnetV6:           subnetV6,
		ServerIPV6:         serverIPV6,
		MTU:                mtu,
		PublicIP:           m.publicIP,
		Endpoint:           endpoint,
		ObfuscationEnabled: enableObfuscation,
		ObfuscationParams:  obfParams,
		AutoStart:          autoStart,
		DNS:                dnsServers,
		DNSViaServer:       dnsViaServer,
		Clients:            []api.Client{},
		UnboundNATIPs:      []string{},
		UnboundNATIPsV6:    []string{},
		CreatedAt:          float64(time.Now().Unix()),
	}

	m.cfg.Servers = append(m.cfg.Servers, srv)
	m.mu.Unlock()

	m.saveOrLog("new server")

	if autoStart {
		fmt.Printf("Auto-starting new server: %s\n", name)
		if err := m.StartServer(serverID); err != nil {
			fmt.Printf("Auto-start failed for %s: %v\n", name, err)
		}
	}

	return &srv, nil
}

// UpdateServer applies the editable settings of a server that already exists.
// The subnet, the port and the keys are not in the request: changing any of
// them invalidates every config already handed out, which is what deleting and
// recreating the server is for.
func (m *Manager) UpdateServer(serverID string, req api.UpdateServerRequest) (*api.Server, error) {
	srv, ok := m.Server(serverID)
	if !ok {
		return nil, serverNotFound(serverID)
	}

	var endpoint *string
	if req.Endpoint != nil {
		value := strings.TrimSpace(*req.Endpoint)
		if value != "" {
			host, err := api.ParseEndpoint(value)
			if err != nil {
				return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
			}
			value = host
		}
		endpoint = &value
	}

	dnsViaServer := srv.DNSViaServer
	if req.DNSViaServer != nil {
		dnsViaServer = *req.DNSViaServer
	}

	var dns []string
	if req.DNS != nil {
		normalized, err := normalizeDNS(*req.DNS)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		if len(normalized) == 0 && !dnsViaServer {
			return nil, fmt.Errorf("%w: at least one DNS server is required", ErrInvalid)
		}
		dns = normalized
	}
	// Turning the switch off on a server that has no custom list would leave
	// its clients with no resolver at all.
	if req.DNSViaServer != nil && !dnsViaServer && req.DNS == nil && len(srv.DNS) == 0 {
		return nil, fmt.Errorf("%w: at least one DNS server is required before the server can stop answering DNS itself", ErrInvalid)
	}

	mtu := srv.MTU
	if req.MTU != nil {
		mtu = *req.MTU
		if mtu < api.MinMTU || mtu > api.MaxMTU {
			return nil, fmt.Errorf("%w: MTU must be between %d and %d, got %d", ErrInvalid, api.MinMTU, api.MaxMTU, mtu)
		}
		if mtu != srv.MTU && srv.ObfuscationEnabled && srv.ObfuscationParams != nil {
			if err := validateObfuscationParams(srv.ObfuscationParams, mtu); err != nil {
				return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
			}
		}
	}

	// The MTU is the one field that changes the interface itself, and a
	// running interface cannot be re-created without going down. The answer
	// comes from the kernel, so it is asked outside the lock.
	if mtu != srv.MTU && m.serverStatus(srv.Interface) == "running" {
		return nil, fmt.Errorf("stop server %s before changing its MTU: %w", srv.Name, ErrConflict)
	}

	m.mu.Lock()
	current := m.findServer(serverID)
	if current == nil {
		m.mu.Unlock()
		return nil, serverNotFound(serverID)
	}

	if mtu != current.MTU {
		_, prefix := netutil.SplitCIDR(current.Subnet)
		iface := wgconf.ServerInterface{
			PrivateKey: current.ServerPrivateKey,
			Address:    current.ServerIP + "/" + prefix,
			ListenPort: current.Port,
			MTU:        mtu,
		}
		if current.SubnetV6 != "" && current.ServerIPV6 != "" {
			_, prefixV6 := netutil.SplitCIDR(current.SubnetV6)
			iface.AddressV6 = current.ServerIPV6 + "/" + prefixV6
		}
		if current.ObfuscationEnabled {
			iface.Obfuscation = current.ObfuscationParams
		}
		// The peers are the part of the file the model does not describe;
		// RewriteInterface replaces the [Interface] section and keeps them.
		if err := wgconf.RewriteInterface(current.ConfigPath, iface); err != nil {
			m.mu.Unlock()
			return nil, err
		}
		current.MTU = mtu
		if current.ObfuscationParams != nil {
			current.ObfuscationParams.MTU = mtu
		}
	}

	if endpoint != nil {
		current.Endpoint = *endpoint
	}
	if dns != nil {
		current.DNS = dns
	}
	if req.DNSViaServer != nil {
		current.DNSViaServer = *req.DNSViaServer
	}
	if req.AutoStart != nil {
		current.AutoStart = *req.AutoStart
	}
	m.mu.Unlock()

	m.saveOrLog("server update")
	// A toggle changes a running server without restarting it: start or stop
	// its proxy now rather than waiting for the next start.
	m.reconcileDNSForwarders()

	updated, ok := m.Server(serverID)
	if !ok {
		return nil, serverNotFound(serverID)
	}
	return &updated, nil
}

// parseDNS reads the DNS field of a create request, which the form sends as
// a comma separated string and an API caller may send as a list.
func parseDNS(raw any) []string {
	var out []string
	switch v := raw.(type) {
	case string:
		for d := range strings.SplitSeq(v, ",") {
			if s := strings.TrimSpace(d); s != "" {
				out = append(out, s)
			}
		}
	case []any:
		for _, d := range v {
			if s, ok := d.(string); ok {
				if t := strings.TrimSpace(s); t != "" {
					out = append(out, t)
				}
			}
		}
	}
	return out
}

// normalizeDNS canonicalises the resolvers written into a client config.
//
// Both stacks are allowed: a client on an IPv6-only network cannot reach
// 8.8.8.8 any more than a v4-only one can reach 2001:4860:4860::8888, and
// refusing the v6 form left those clients without a working resolver at all.
// Canonical spelling matters for the same reason it does in subnets - two
// spellings of one address would otherwise look like two resolvers, and the
// configs would stop lining up with what the panel shows. Which strings are
// addresses at all is api.CanonicalIPAddress, the same rule the create form
// applies, so a value the form lets through cannot fail here on a technicality
// and a value it refuses cannot quietly reach a config.
func normalizeDNS(servers []string) ([]string, error) {
	out := make([]string, 0, len(servers))
	for _, server := range servers {
		canonical, ok := api.CanonicalIPAddress(server)
		if !ok {
			return nil, fmt.Errorf("invalid DNS server IP %s", server)
		}
		out = append(out, canonical)
	}
	return out, nil
}

// portInUse names whatever already holds this port - another server, or the
// web UI's own listener - if anything does. Two interfaces cannot share a
// port: the second one comes up only to have awg-quick fail on bind, long
// after the create request was answered, so the clash is worth catching up
// front. The panel's port is reserved along with them: it is TCP rather than
// UDP and would technically coexist, but a deployment that publishes one
// number for two different things is a trap, not a feature.
func (m *Manager) portInUse(port int) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.portInUseLocked(port)
}

// portInUseLocked is portInUse for a caller that already holds mu - the
// create path, which has to check and insert in one critical section.
func (m *Manager) portInUseLocked(port int) (string, bool) {
	if m.settings.WebUIPort == port {
		return "the web UI", true
	}
	for i := range m.cfg.Servers {
		if m.cfg.Servers[i].Port == port {
			return fmt.Sprintf("server %q", m.cfg.Servers[i].Name), true
		}
	}
	return "", false
}

// subnetInUse names the server whose subnet shares addresses with this one,
// if any does - on either stack. Overlapping subnets would route one client
// address to two interfaces, and the kernel settles that by sending it to only
// one of them. The families never overlap each other, so one loop covers both.
func (m *Manager) subnetInUse(subnet string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.subnetInUseLocked(subnet)
}

// subnetInUseLocked is subnetInUse for a caller that already holds mu.
func (m *Manager) subnetInUseLocked(subnet string) (string, bool) {
	for i := range m.cfg.Servers {
		srv := &m.cfg.Servers[i]
		if api.SubnetsOverlap(subnet, srv.Subnet) {
			return fmt.Sprintf("%s of server %q", srv.Subnet, srv.Name), true
		}
		if srv.SubnetV6 != "" && api.SubnetsOverlap(subnet, srv.SubnetV6) {
			return fmt.Sprintf("%s of server %q", srv.SubnetV6, srv.Name), true
		}
	}
	return "", false
}

// DeleteServer stops and removes a server and its clients.
func (m *Manager) DeleteServer(serverID string) error {
	srv, ok := m.Server(serverID)
	if !ok {
		return serverNotFound(serverID)
	}

	// The stored Status is only the last observation; the interface may have
	// been brought up or down since - including by a restart of this process
	// - and deleting a server whose interface is still up would leave it and
	// its iptables rules behind.
	if m.serverStatus(srv.Interface) == "running" {
		if err := m.StopServer(serverID); err != nil {
			return fmt.Errorf("stopping the server first: %w", err)
		}
	}
	// A proxy can outlive the status field in a hand-edited config; removing
	// the server must not leave a listener on an address that is about to
	// stop existing.
	m.stopDNSForwarder(srv.Interface)

	if !m.removeServerLocked(serverID) {
		return serverNotFound(serverID)
	}
	m.forgetServerStatus(srv.Interface)
	// The traffic poll marked this interface quiet when it stopped; the
	// interface is about to stop existing, so its mark must not outlive it.
	m.wake(srv.Interface)
	m.saveOrLog("server removal")
	return nil
}

// removeServerLocked removes the server config file and all associated data.
func (m *Manager) removeServerLocked(serverID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	idx := -1
	for i, s := range m.cfg.Servers {
		if s.ID == serverID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	srv := &m.cfg.Servers[idx]

	// A suspended client's peer block is parked next to the .conf, in a
	// directory every server shares. Left there, it is not inert: it holds a
	// public key and a preshared key, and activation reads it back by client
	// ID. The server is going away, so the blocks go with it.
	for i := range srv.Clients {
		if err := wgconf.ForgetPeer(srv.ConfigPath, srv.Clients[i].ID); err != nil {
			fmt.Printf("Deleting %s: the parked peer of %s stays: %v\n", srv.Name, srv.Clients[i].ID, err)
		}
	}
	// Only removes it when nothing else is in it - another server's parked
	// peers, or an orphan left by a reconcile.
	os.Remove(wgconf.SuspendedDir(srv.ConfigPath))

	if err := os.Remove(srv.ConfigPath); err != nil && !os.IsNotExist(err) {
		fmt.Printf("Deleting %s: the config file stays at %s: %v\n", srv.Name, srv.ConfigPath, err)
	}

	// The server owns its clients, so dropping it drops them with it.
	m.cfg.Servers = append(m.cfg.Servers[:idx], m.cfg.Servers[idx+1:]...)
	return true
}

// StartServer brings up a WireGuard interface.
func (m *Manager) StartServer(serverID string) error {
	srv, ok := m.Server(serverID)
	if !ok {
		return serverNotFound(serverID)
	}

	// awg-quick has nothing to do on an interface that is already up: it
	// fails with "File exists", which is a conflict, not a broken server.
	if m.serverStatus(srv.Interface) == "running" {
		return fmt.Errorf("server %s is already running: %w", serverID, ErrConflict)
	}

	if err := m.tools.QuickUp(srv.Interface); err != nil {
		fmt.Printf("Failed to start server %s: %v\n", srv.Name, err)
		return err
	}

	// A missing or failing script leaves a tunnel that answers handshakes and
	// forwards nothing. The server is up either way, so this is a warning and
	// not a failed start - but it is loud, because the client's symptom is
	// "connected, no internet" and nothing else in the panel would say why.
	status, err := m.tools.SetupIPTables(srv.Interface, srv.Subnet, srv.SubnetV6)
	if err != nil {
		fmt.Printf("Server %s is up, but its NAT rules were not applied: %v\n", srv.Name, err)
		fmt.Printf("Clients on %s can connect and will have no internet until that is fixed.\n", srv.Interface)
	}
	reportNAT(srv, status)
	m.setServerStatus(serverID, "running")
	// The address exists once awg-quick has brought the interface up, so
	// this is the first moment the DNS proxy can bind to it. A proxy that
	// fails is logged and shown on the diagnostics page; the tunnel itself
	// stays up rather than a start failing after the interface is already
	// there.
	m.startDNSForwarder(srv)
	// The traffic poll may have marked this interface quiet while it was
	// down; a server that just came up should not wait out that mark before
	// its first numbers appear.
	m.wake(srv.Interface)
	m.noteServerStatus(srv.Interface, "running")
	m.saveOrLog("server start")

	fmt.Printf("Server %s started\n", srv.Name)
	return nil
}

// reportNAT repeats what the firewall script decided about each family, in
// the terms an operator with a client on the phone needs: whether that
// family's traffic leaves the host, and if not, what is missing. A bridge
// container has no routable IPv6 address and a host with no IPv4 uplink has
// no IPv4 route; from the client both look the same - the tunnel is up and
// nothing beyond it.
func reportNAT(srv api.Server, status awg.FirewallStatus) {
	reportFamilyNAT(srv, 4, status.V4)
	reportFamilyNAT(srv, 6, status.V6)
}

func reportFamilyNAT(srv api.Server, family int, st awg.NATStatus) {
	switch st.State {
	case "ok":
		fmt.Printf("Server %s: IPv%d NAT is in place (uplink %s, source %s)\n",
			srv.Name, family, st.Uplink, st.Source)
	case "ula-only":
		fmt.Printf("Server %s: IPv%d has no routable source: %s carries %s, a unique local address, so clients get the tunnel and no IPv%d internet\n",
			srv.Name, family, st.Uplink, st.Source, family)
	case "no-route":
		fmt.Printf("Server %s: IPv%d has no default route, so no NAT rules were written and clients get no IPv%d internet\n",
			srv.Name, family, family)
	case "no-address":
		fmt.Printf("Server %s: IPv%d uplink %s has no address to masquerade onto, so clients get no IPv%d internet\n",
			srv.Name, family, st.Uplink, family)
	case "unavailable":
		fmt.Printf("Server %s: IPv%d has no ip6tables, so clients get the tunnel and no IPv%d internet\n",
			srv.Name, family, family)
	case "failed":
		fmt.Printf("Server %s: IPv%d NAT rules were rejected, so clients get the tunnel and no IPv%d internet\n",
			srv.Name, family, family)
	}
}

// StopServer tears down a WireGuard interface.
func (m *Manager) StopServer(serverID string) error {
	srv, ok := m.Server(serverID)
	if !ok {
		return serverNotFound(serverID)
	}

	if m.serverStatus(srv.Interface) != "running" {
		return fmt.Errorf("server %s is not running: %w", serverID, ErrConflict)
	}

	// Stop answering DNS before the address disappears, so a client that
	// asks during the transition gets a closed socket rather than a query
	// routed into a tunnel that is on its way down.
	m.stopDNSForwarder(srv.Interface)

	if err := m.tools.CleanupIPTables(srv.Interface, srv.Subnet, srv.SubnetV6); err != nil {
		// Worse than on the way up: the interface is going down with rules
		// still pointing at it, and they will collide with the next server
		// that takes the same subnet.
		fmt.Printf("Stopping %s: its NAT rules could not be removed: %v\n", srv.Name, err)
	}

	if err := m.tools.QuickDown(srv.Interface); err != nil {
		fmt.Printf("Failed to stop server %s: %v\n", srv.Name, err)
		return err
	}

	m.setServerStatus(serverID, "stopped")
	m.noteServerStatus(srv.Interface, "stopped")
	m.saveOrLog("server stop")

	fmt.Printf("Server %s stopped\n", srv.Name)
	return nil
}

// nextServerIDLocked draws a server ID no existing server or config file
// already uses. Caller holds mu.
func (m *Manager) nextServerIDLocked() string {
	for {
		id := uuid.New().String()[:6]
		if m.findServer(id) != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(m.settings.WireguardConfigDir, "wg-"+id+".conf")); err == nil {
			continue
		}
		return id
	}
}

// setServerStatus locks and updates the status field of a server.
func (m *Manager) setServerStatus(id, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if srv := m.findServer(id); srv != nil {
		srv.Status = status
	}
}

// autoStartServers brings up every server marked for it whose interface is
// not already up - after a restart of this process the kernel may still
// have them.
func (m *Manager) autoStartServers() {
	fmt.Println("Checking for existing servers to auto-start...")
	for _, srv := range m.copyServers() {
		if !srv.AutoStart {
			continue
		}
		if _, err := os.Stat(srv.ConfigPath); err != nil {
			continue
		}
		if m.serverStatus(srv.Interface) != "stopped" {
			continue
		}
		fmt.Printf("Auto-starting server: %s\n", srv.Name)
		if err := m.StartServer(srv.ID); err != nil {
			fmt.Printf("Auto-start failed for %s: %v\n", srv.Name, err)
		}
	}
}
