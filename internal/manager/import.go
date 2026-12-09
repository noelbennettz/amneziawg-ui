package manager

// This file imports a server .conf written by another installation. What makes
// it worth having is that it keeps the interface's own parameters: the
// obfuscation values decide the exact shape of every packet, so a client that
// already holds a config only keeps working if the server is brought back up
// with the same numbers.

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/awg"
	"amneziawg-web-ui/internal/netutil"
	"amneziawg-web-ui/internal/wgconf"
)

// ImportServer takes a .conf from another installation: the interface block
// becomes a server with the same keys, port, addresses and parameters, and
// every [Peer] becomes a client with the public key and address it had. The
// panel never had those clients' private keys, so their configs cannot be
// handed out again - they already have them.
func (m *Manager) ImportServer(req api.ImportServerRequest) (*api.Server, error) {
	imported, err := wgconf.ParseServerConf(req.Config)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	name := wgconf.SanitizeName(req.Name, "Imported server")
	port := imported.ListenPort
	if port < api.MinPort || port > api.MaxPort {
		return nil, fmt.Errorf("%w: ListenPort %d is outside %d-%d", ErrInvalid, port, api.MinPort, api.MaxPort)
	}
	if holder, ok := m.portInUse(port); ok {
		return nil, fmt.Errorf("port %d is already used by %s: %w", port, holder, ErrConflict)
	}

	subnet, serverIP, subnetV6, serverIPV6, err := importAddresses(imported.Addresses)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if holder, ok := m.subnetInUse(subnet); ok {
		return nil, fmt.Errorf("subnet %s overlaps %s: %w", subnet, holder, ErrConflict)
	}
	if subnetV6 != "" {
		if holder, ok := m.subnetInUse(subnetV6); ok {
			return nil, fmt.Errorf("IPv6 subnet %s overlaps %s: %w", subnetV6, holder, ErrConflict)
		}
	}

	mtu := imported.MTU
	if mtu == 0 {
		mtu = m.settings.DefaultMTU
	}
	if mtu < api.MinMTU || mtu > api.MaxMTU {
		return nil, fmt.Errorf("%w: MTU must be between %d and %d, got %d", ErrInvalid, api.MinMTU, api.MaxMTU, mtu)
	}
	if imported.Obfuscation != nil {
		if err := validateObfuscationParams(imported.Obfuscation, mtu); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}

	publicKey, err := awg.PublicKey(imported.PrivateKey)
	if err != nil {
		return nil, fmt.Errorf("%w: PrivateKey: %w", ErrInvalid, err)
	}

	clients, err := importPeers(imported.Peers, subnet, serverIP, subnetV6, serverIPV6)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	// Every client config is rendered from the server's parameters, so the
	// peers carry a copy of them; without it a client added later would be
	// the only one with the right values.
	for i := range clients {
		clients[i].ObfuscationEnabled = imported.Obfuscation != nil
		clients[i].ObfuscationParams = cloneObfuscationParams(imported.Obfuscation)
	}

	autoStart := m.settings.AutoStart
	if req.AutoStart != nil {
		autoStart = *req.AutoStart
	}

	m.mu.Lock()

	if holder, ok := m.portInUseLocked(port); ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("port %d is already used by %s: %w", port, holder, ErrConflict)
	}
	if holder, ok := m.subnetInUseLocked(subnet); ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("subnet %s overlaps %s: %w", subnet, holder, ErrConflict)
	}
	if subnetV6 != "" {
		if holder, ok := m.subnetInUseLocked(subnetV6); ok {
			m.mu.Unlock()
			return nil, fmt.Errorf("IPv6 subnet %s overlaps %s: %w", subnetV6, holder, ErrConflict)
		}
	}

	serverID := uuid.New().String()[:6]
	ifaceName := "wg-" + serverID
	configPath := filepath.Join(m.settings.WireguardConfigDir, ifaceName+".conf")

	if err := wgconf.WriteServerConf(configPath, wgconf.ServerInterface{
		PrivateKey:  imported.PrivateKey,
		Address:     serverIP + prefixOf(subnet),
		AddressV6:   addressV6(serverIPV6, subnetV6),
		ListenPort:  port,
		MTU:         mtu,
		Obfuscation: imported.Obfuscation,
	}); err != nil {
		m.mu.Unlock()
		return nil, err
	}

	for i := range clients {
		clients[i].ID = m.nextClientID()
		if err := wgconf.AppendPeer(configPath, &clients[i], wgconf.PeerAllowedIPs(&clients[i])); err != nil {
			m.mu.Unlock()
			return nil, err
		}
	}

	srv := api.Server{
		ID:                 serverID,
		Name:               name,
		Protocol:           "wireguard",
		Port:               port,
		Status:             "stopped",
		Interface:          ifaceName,
		ConfigPath:         configPath,
		ServerPublicKey:    publicKey,
		ServerPrivateKey:   imported.PrivateKey,
		Subnet:             subnet,
		ServerIP:           serverIP,
		SubnetV6:           subnetV6,
		ServerIPV6:         serverIPV6,
		MTU:                mtu,
		PublicIP:           m.publicIP,
		ObfuscationEnabled: imported.Obfuscation != nil,
		ObfuscationParams:  imported.Obfuscation,
		AutoStart:          autoStart,
		DNS:                m.settings.DNSServers,
		DNSViaServer:       true,
		Clients:            clients,
		UnboundNATIPs:      []string{},
		UnboundNATIPsV6:    []string{},
		CreatedAt:          float64(time.Now().Unix()),
	}

	m.cfg.Servers = append(m.cfg.Servers, srv)
	m.mu.Unlock()

	m.saveOrLog("imported server")

	if autoStart {
		fmt.Printf("Auto-starting imported server: %s\n", name)
		if err := m.StartServer(serverID); err != nil {
			fmt.Printf("Auto-start failed for %s: %v\n", name, err)
		}
	}

	return &srv, nil
}

// importAddresses splits the Address line into the subnet and the address the
// server takes in it. The panel's model is one IPv4 subnet per server, so two
// IPv4 addresses are refused rather than merged into something the source
// config never said.
func importAddresses(entries []string) (subnet, serverIP, subnetV6, serverIPV6 string, err error) {
	for _, entry := range entries {
		ip, network, parseErr := net.ParseCIDR(entry)
		if parseErr != nil {
			return "", "", "", "", fmt.Errorf("address %q is not a CIDR", entry)
		}
		if ip.To4() != nil {
			if subnet != "" {
				return "", "", "", "", errors.New("the Address line carries two IPv4 addresses; a server has one IPv4 subnet")
			}
			parsed, parseErr := api.ParseSubnet(network.String())
			if parseErr != nil {
				return "", "", "", "", parseErr
			}
			subnet, serverIP = parsed.String(), ip.String()
			continue
		}
		if subnetV6 != "" {
			return "", "", "", "", errors.New("the Address line carries two IPv6 addresses; a server has one IPv6 subnet")
		}
		parsed, parseErr := api.ParseSubnetV6(network.String())
		if parseErr != nil {
			return "", "", "", "", parseErr
		}
		subnetV6, serverIPV6 = parsed.String(), ip.String()
	}

	if subnet == "" {
		return "", "", "", "", errors.New("the Address line has no IPv4 address, and this panel gives every client one in the server's subnet")
	}
	if serverIP == subnet || strings.HasSuffix(serverIP, ".0") || strings.HasSuffix(serverIP, ".255") {
		return "", "", "", "", fmt.Errorf("the server address %s is the network or broadcast address of %s", serverIP, subnet)
	}

	return subnet, serverIP, subnetV6, serverIPV6, nil
}

// importPeers turns the [Peer] blocks into the clients the panel manages. The
// address a peer has is the address the panel will keep routing to it; a peer
// whose AllowedIPs route a subnet rather than name itself is refused, because
// this model is one address per client per stack.
func importPeers(peers []wgconf.ImportedPeer, subnet, serverIP, subnetV6, serverIPV6 string) ([]api.Client, error) {
	clients := make([]api.Client, 0, len(peers))
	used4 := map[string]bool{serverIP: true}
	used6 := map[string]bool{serverIPV6: true}

	for i, peer := range peers {
		if peer.PublicKey == "" {
			return nil, fmt.Errorf("peer %d has no PublicKey", i+1)
		}
		client := api.Client{
			Name:            wgconf.SanitizeName(peer.Name, fmt.Sprintf("peer %d", i+1)),
			Status:          "active",
			CreatedAt:       float64(time.Now().Unix()),
			ClientPublicKey: peer.PublicKey,
			PresharedKey:    peer.PresharedKey,
			AllowedIPs:      wgconf.DefaultAllowedIPs,
			Imported:        true,
		}
		if len(peer.AllowedIPs) == 0 {
			return nil, fmt.Errorf("peer %s has no AllowedIPs", client.Name)
		}

		for _, entry := range peer.AllowedIPs {
			ip, network, err := net.ParseCIDR(entry)
			if err != nil {
				return nil, fmt.Errorf("peer %s: AllowedIPs %q is not a CIDR", client.Name, entry)
			}
			if _, bits := network.Mask.Size(); bits != 32 && bits != 128 {
				return nil, fmt.Errorf("peer %s: AllowedIPs %q is not an IPv4 or IPv6 address", client.Name, entry)
			}
			if ip.To4() != nil {
				if ones, _ := network.Mask.Size(); ones != 32 {
					return nil, fmt.Errorf("peer %s routes %s; this panel gives each client a single address and cannot keep a routed subnet", client.Name, entry)
				}
				address := ip.String()
				if !netutil.IPInSubnet(address, subnet) {
					return nil, fmt.Errorf("peer %s has address %s, which is outside the server's subnet %s", client.Name, address, subnet)
				}
				if used4[address] {
					return nil, fmt.Errorf("address %s is used twice", address)
				}
				used4[address] = true
				client.ClientIP = address
				continue
			}

			if ones, _ := network.Mask.Size(); ones != 128 {
				return nil, fmt.Errorf("peer %s routes %s; this panel gives each client a single address and cannot keep a routed subnet", client.Name, entry)
			}
			if subnetV6 == "" {
				return nil, fmt.Errorf("peer %s has IPv6 address %s but the interface has no IPv6 subnet", client.Name, entry)
			}
			address := ip.String()
			if !netutil.IPInSubnet(address, subnetV6) {
				return nil, fmt.Errorf("peer %s has address %s, which is outside the server's IPv6 subnet %s", client.Name, address, subnetV6)
			}
			if used6[address] {
				return nil, fmt.Errorf("address %s is used twice", address)
			}
			used6[address] = true
			client.ClientIPV6 = address
		}

		if client.ClientIP == "" {
			return nil, fmt.Errorf("peer %s has no IPv4 address, and this panel gives every client one", client.Name)
		}
		clients = append(clients, client)
	}

	return clients, nil
}

// prefixOf is the "/24" half of a subnet, for the Address line.
func prefixOf(subnet string) string {
	_, prefix := netutil.SplitCIDR(subnet)

	return "/" + prefix
}

// addressV6 is the server's IPv6 address with its prefix, or "" for an
// interface without IPv6.
func addressV6(serverIPV6, subnetV6 string) string {
	if serverIPV6 == "" {
		return ""
	}

	return serverIPV6 + prefixOf(subnetV6)
}
