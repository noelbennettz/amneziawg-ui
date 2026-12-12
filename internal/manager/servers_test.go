package manager

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/publicip"
)

// TestCreateServerRejectsAPortAnotherServerAlreadyUses covers the check that
// runs before anything is written: two interfaces on one UDP port would only
// fail much later, when the second one cannot bind.
func TestCreateServerRejectsAPortAnotherServerAlreadyUses(t *testing.T) {
	m, _ := newTestManager(t) // its one server, "srv", listens on 54844

	_, err := m.CreateServer(api.CreateServerRequest{Name: "second", Port: 54844, MTU: 1420})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("want ErrConflict, got %v", err)
	}
	if !strings.Contains(err.Error(), `"srv"`) {
		t.Fatalf("error should name the server holding the port, got %v", err)
	}
	if got := len(m.cfg.Servers); got != 1 {
		t.Fatalf("nothing should have been created, got %d servers", got)
	}
}

// The panel's own port counts as taken too: publishing one number for both
// the web UI and a tunnel is a trap even though TCP and UDP would coexist.
func TestCreateServerRejectsTheWebUIsOwnPort(t *testing.T) {
	m, _ := newTestManager(t)

	_, err := m.CreateServer(api.CreateServerRequest{Name: "second", Port: 54845, MTU: 1420})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("want ErrConflict, got %v", err)
	}
	if !strings.Contains(err.Error(), "web UI") {
		t.Fatalf("error should say what holds the port, got %v", err)
	}
}

// A port awg-quick cannot bind is a bad request: accepted, it would be saved
// and then fail only when the server is started.
func TestCreateServerRejectsAPortOutOfRange(t *testing.T) {
	m, _ := newTestManager(t)

	for _, port := range []int{-5, api.MaxPort + 1} {
		_, err := m.CreateServer(api.CreateServerRequest{Name: "second", Port: port, MTU: 1420})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("port %d: want ErrInvalid, got %v", port, err)
		}
	}
	if got := len(m.cfg.Servers); got != 1 {
		t.Fatalf("nothing should have been created, got %d servers", got)
	}
}

// A subnet sharing addresses with another server's is a conflict, whether it
// is the same block or one that contains or sits inside it.
func TestCreateServerRejectsAnOverlappingSubnet(t *testing.T) {
	m, _ := newTestManager(t) // "srv" holds 10.0.1.0/24

	for _, subnet := range []string{"10.0.1.0/24", "10.0.0.0/16", "10.0.1.128/25"} {
		_, err := m.CreateServer(api.CreateServerRequest{Name: "second", Port: 54846, Subnet: subnet, MTU: 1420})
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("subnet %s: want ErrConflict, got %v", subnet, err)
		}
		if !strings.Contains(err.Error(), `"srv"`) {
			t.Fatalf("subnet %s: error should name the server holding it, got %v", subnet, err)
		}
	}
	if got := len(m.cfg.Servers); got != 1 {
		t.Fatalf("nothing should have been created, got %d servers", got)
	}
}

// A subnet that is not an IPv4 block with room for a client is a bad request.
func TestCreateServerRejectsAMalformedSubnet(t *testing.T) {
	m, _ := newTestManager(t)

	for _, subnet := range []string{"abc", "10.0.2.0", "10.0.2.0/31", "fd00::/64"} {
		_, err := m.CreateServer(api.CreateServerRequest{Name: "second", Port: 54846, Subnet: subnet, MTU: 1420})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("subnet %q: want ErrInvalid, got %v", subnet, err)
		}
	}
}

// A DNS resolver is an address on either stack: a client on an IPv6-only
// network cannot reach 8.8.8.8 at all, and the panel used to refuse the v6
// form outright. The stored list is canonical, so two spellings of one
// address cannot look like two resolvers.
func TestCreateServerTakesADNSResolverOnEitherStack(t *testing.T) {
	m, _ := newTestManager(t)

	srv, err := m.CreateServer(api.CreateServerRequest{
		Name: "dns", Port: 54846, Subnet: "10.20.0.0/24", MTU: 1420,
		DNS: "9.9.9.9, 2606:4700:4700::1111 , 0:0:0:0:0:0:0:1",
	})
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}
	want := []string{"9.9.9.9", "2606:4700:4700::1111", "::1"}
	if strings.Join(srv.DNS, " ") != strings.Join(want, " ") {
		t.Fatalf("DNS = %v, want %v", srv.DNS, want)
	}

	// A name resolver is not something a client config can use before the
	// tunnel is up, and it stays a bad request.
	if _, err := m.CreateServer(api.CreateServerRequest{
		Name: "bad-dns", Port: 54847, MTU: 1420, DNS: "dns.google",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid for a host-name resolver, got %v", err)
	}
}

// An IPv6 endpoint is stored in its canonical form and written bracketed, so
// the config a client downloads carries an address it can actually dial.
func TestCreateServerKeepsAnIPv6EndpointDialable(t *testing.T) {
	m, _ := newTestManager(t)

	srv, err := m.CreateServer(api.CreateServerRequest{
		Name: "v6", Port: 54846, Subnet: "10.21.0.0/24", MTU: 1420, Endpoint: " [2001:0db8::1] ",
	})
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}
	if srv.Endpoint != "2001:db8::1" {
		t.Fatalf("endpoint = %q, want the canonical 2001:db8::1", srv.Endpoint)
	}

	client, _, err := m.AddClient(srv.ID, api.AddClientRequest{Name: "alice"})
	if err != nil {
		t.Fatalf("AddClient: %v", err)
	}
	conf, err := m.ClientConfig(srv.ID, client.ID, false)
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}
	if !strings.Contains(conf, "Endpoint = [2001:db8::1]:54846\n") {
		t.Fatalf("client config does not carry a bracketed IPv6 endpoint:\n%s", conf)
	}

	// The name case keeps working, and the port the operator might paste in
	// is refused instead of ending up in the config twice.
	named, err := m.CreateServer(api.CreateServerRequest{Name: "named", Port: 54848, Subnet: "10.22.0.0/24", MTU: 1420, Endpoint: "vpn.example.com"})
	if err != nil {
		t.Fatalf("CreateServer with a host name: %v", err)
	}
	if named.Endpoint != "vpn.example.com" {
		t.Fatalf("endpoint = %q, want vpn.example.com", named.Endpoint)
	}
	if _, err := m.CreateServer(api.CreateServerRequest{
		Name: "bad-endpoint", Port: 54849, Subnet: "10.23.0.0/24", MTU: 1420, Endpoint: "vpn.example.com:54846",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid for an endpoint carrying a port, got %v", err)
	}
}

func TestPortInUse(t *testing.T) {
	m, _ := newTestManager(t)

	if holder, ok := m.portInUse(54844); !ok || holder != `server "srv"` {
		t.Errorf(`portInUse(54844) = %q, %v; want server "srv", true`, holder, ok)
	}
	if holder, ok := m.portInUse(54845); !ok || holder != "the web UI" {
		t.Errorf(`portInUse(54845) = %q, %v; want the web UI, true`, holder, ok)
	}
	if holder, ok := m.portInUse(54846); ok {
		t.Errorf("portInUse(54846) = %q, %v; want the port to be free", holder, ok)
	}
}

// A created server gets a .conf whose [Interface] carries the same
// obfuscation lines its clients will, and is brought up when asked.
func TestCreateServerWritesTheConfAndAutoStarts(t *testing.T) {
	m, run := newTestManager(t)
	run.Stub("awg genkey", "SPRIV").Stub("echo 'SPRIV' | awg pubkey", "SPUB")
	run.Stub("/usr/bin/awg-quick up wg-", "")
	yes := true

	srv, err := m.CreateServer(api.CreateServerRequest{Name: "second", Port: 54846, Subnet: "10.0.2.0/24", AutoStart: &yes})
	if err != nil {
		t.Fatal(err)
	}
	if srv.ServerPublicKey != "SPUB" || srv.ServerIP != "10.0.2.1" || !srv.ObfuscationEnabled {
		t.Errorf("server = %+v", srv)
	}

	conf, err := os.ReadFile(srv.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"PrivateKey = SPRIV", "Address = 10.0.2.1/24", "ListenPort = 54846", "HeaderProtectionKey = "} {
		if !strings.Contains(string(conf), line) {
			t.Errorf("conf missing %q:\n%s", line, conf)
		}
	}

	if !run.Ran("/usr/bin/awg-quick up " + srv.Interface) {
		t.Errorf("the server was not brought up: %v", run.Commands)
	}
	if got := m.serverStatus(srv.Interface); got != "running" {
		t.Errorf("status after auto-start = %q", got)
	}
}

// A create request that carries only part of the set - what the form sends
// when an operator filled in one field and left the rest blank - gets the
// rest from the generator instead of the zeroes awg(8) refuses.
func TestCreateServerCompletesAPartialParameterSet(t *testing.T) {
	m, run := newTestManager(t)
	run.Stub("awg genkey", "SPRIV").Stub("echo 'SPRIV' | awg pubkey", "SPUB")

	jmin, s1 := 9, 200
	srv, err := m.CreateServer(api.CreateServerRequest{
		Name: "partial", Port: 54849, Subnet: "10.31.0.0/24", MTU: 1280,
		ObfuscationParams: &api.ObfuscationRequest{Jmin: &jmin, S1: &s1},
	})
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}
	if srv.ObfuscationParams == nil {
		t.Fatal("the server was stored without parameters")
	}
	if srv.ObfuscationParams.Jmin != jmin || srv.ObfuscationParams.S1 != s1 {
		t.Errorf("the supplied values were replaced: %+v", srv.ObfuscationParams)
	}
	if problems := srv.ObfuscationParams.Validate(srv.MTU); len(problems) > 0 {
		t.Fatalf("the stored set is not legal: %v", problems)
	}

	conf, err := os.ReadFile(srv.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"Jmin = 9", "S1 = 200", "Jmax = ", "H1 = ", "H4 = "} {
		if !strings.Contains(string(conf), line) {
			t.Errorf("conf missing %q:\n%s", line, conf)
		}
	}
}

func TestDeleteServerStopsARunningInterfaceFirst(t *testing.T) {
	m, run := newTestManager(t)
	run.Stub("ip link show wg-test-absent", "wg-test-absent: state UNKNOWN")
	run.Stub("/usr/bin/awg-quick down wg-test-absent", "")
	confPath := m.cfg.Servers[0].ConfigPath

	if err := m.DeleteServer("s1"); err != nil {
		t.Fatal(err)
	}
	if !run.Ran("/usr/bin/awg-quick down wg-test-absent") {
		t.Errorf("the interface was left up: %v", run.Commands)
	}
	if _, err := os.Stat(confPath); !os.IsNotExist(err) {
		t.Errorf("the .conf was left behind (err %v)", err)
	}
	if _, ok := m.Server("s1"); ok {
		t.Error("the server is still listed")
	}
}

// The resolvers in a client config are written canonically, by the same rule
// the create form applies: both stacks, no port, no zone. A value the form
// refuses must not reach a config, and one it accepts must not fail here.
func TestNormalizeDNSWritesCanonicalResolvers(t *testing.T) {
	got, err := normalizeDNS([]string{" 8.8.8.8 ", "0:0:0:0:0:0:0:1", "::ffff:1.1.1.1"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"8.8.8.8", "::1", "1.1.1.1"}
	if !slices.Equal(got, want) {
		t.Errorf("normalizeDNS = %q, want %q", got, want)
	}

	for _, in := range []string{"dns.google", "8.8.8.8:53", "fe80::1%eth0", "::1/128"} {
		if _, err := normalizeDNS([]string{in}); err == nil {
			t.Errorf("normalizeDNS(%q) accepted it", in)
		}
	}
}

// A created server's endpoint is set only when the operator gave one. An empty
// field means "whatever the backend detected last", which is what lets Refresh
// IP reach the configs already handed out. Copying the detected address into
// Endpoint at creation froze it: the stored copy outranked PublicIP, so a host
// whose address changed went on handing out the old one.
func TestCreateServerLeavesTheEndpointToThePublicIP(t *testing.T) {
	m, _ := newTestManager(t)
	m.setPublicIP("203.0.113.5")

	srv, err := m.CreateServer(api.CreateServerRequest{Name: "auto", Port: 54846, Subnet: "10.0.2.0/24", MTU: 1280})
	if err != nil {
		t.Fatal(err)
	}
	if srv.Endpoint != "" {
		t.Errorf("Endpoint = %q, want it empty for a server with none of its own", srv.Endpoint)
	}

	// What RefreshPublicIP does when the host's address changes.
	m.setPublicIP("203.0.113.9")
	m.mu.Lock()
	m.cfg.Servers[len(m.cfg.Servers)-1].PublicIP = "203.0.113.9"
	m.mu.Unlock()

	client, _, err := m.AddClient(srv.ID, api.AddClientRequest{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	conf, err := m.ClientConfig(srv.ID, client.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(conf, "Endpoint = 203.0.113.9:54846") {
		t.Errorf("a refreshed public IP did not reach the client config:\n%s", conf)
	}
}

// A name the operator typed is theirs: it survives a public IP change.
func TestCreateServerKeepsANamedEndpoint(t *testing.T) {
	m, _ := newTestManager(t)
	m.setPublicIP("203.0.113.5")

	srv, err := m.CreateServer(api.CreateServerRequest{
		Name: "named", Port: 54846, Subnet: "10.0.2.0/24", MTU: 1280, Endpoint: "vpn.example.com",
	})
	if err != nil {
		t.Fatal(err)
	}

	client, _, err := m.AddClient(srv.ID, api.AddClientRequest{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	conf, err := m.ClientConfig(srv.ID, client.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(conf, "Endpoint = vpn.example.com:54846") {
		t.Errorf("the named endpoint was not used:\n%s", conf)
	}
}

// A subnet does not have to start on a /24 boundary: the server takes the
// first host inside it, and its clients the next ones, not an address outside
// the block.
func TestCreateServerStaysInsideANonZeroSubnet(t *testing.T) {
	m, _ := newTestManager(t)

	srv, err := m.CreateServer(api.CreateServerRequest{Name: "half", Port: 54846, Subnet: "10.9.0.128/25", MTU: 1280})
	if err != nil {
		t.Fatal(err)
	}
	if srv.ServerIP != "10.9.0.129" {
		t.Errorf("ServerIP = %q, want 10.9.0.129 (inside 10.9.0.128/25)", srv.ServerIP)
	}

	client, _, err := m.AddClient(srv.ID, api.AddClientRequest{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if client.ClientIP != "10.9.0.130" {
		t.Errorf("client IP = %q, want 10.9.0.130", client.ClientIP)
	}
}

// The port and subnet checks and the insert are one critical section, so
// creates that arrive together cannot both pass the same check. Before that,
// eight simultaneous requests could all see a free port and insert.
func TestConcurrentCreatesCannotShareAPortOrSubnet(t *testing.T) {
	for round := range 5 {
		m, _ := newTestManager(t)
		port := 55000 + round

		var succeeded atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range 8 {
			wg.Go(func() {
				<-start
				_, err := m.CreateServer(api.CreateServerRequest{
					Name: fmt.Sprintf("s%d", i), Port: port, Subnet: "10.20.0.0/24", MTU: 1280,
				})
				if err == nil {
					succeeded.Add(1)
				}
			})
		}
		close(start)
		wg.Wait()

		if got := succeeded.Load(); got != 1 {
			t.Fatalf("round %d: %d creates succeeded on one port and subnet, want exactly 1", round, got)
		}
	}
}

// A detection that fails must not replace a working address with the
// placeholder: every config generated afterwards would be useless.
func TestRefreshPublicIPKeepsTheLastGoodAddress(t *testing.T) {
	m, _ := newTestManager(t)
	m.setPublicIP("203.0.113.5")
	m.mu.Lock()
	m.cfg.Servers[0].PublicIP = "203.0.113.5"
	m.mu.Unlock()

	m.detect = func() string { return publicip.Unknown }
	ip, err := m.RefreshPublicIP()
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("RefreshPublicIP error = %v, want ErrUnavailable", err)
	}
	if ip != "203.0.113.5" {
		t.Errorf("returned %q, want the address already in force", ip)
	}
	if srv, _ := m.Server("s1"); srv.PublicIP != "203.0.113.5" {
		t.Errorf("the server address was overwritten with %q", srv.PublicIP)
	}

	m.detect = func() string { return "203.0.113.9" }
	ip, err = m.RefreshPublicIP()
	if err != nil || ip != "203.0.113.9" {
		t.Fatalf("RefreshPublicIP = %q, %v", ip, err)
	}
	if srv, _ := m.Server("s1"); srv.PublicIP != "203.0.113.9" {
		t.Errorf("the new address did not reach the server: %q", srv.PublicIP)
	}
}

// The settings that can change after creation: the endpoint clients dial, the
// resolvers new configs get, and whether the server comes up with the panel.
func TestUpdateServerChangesEndpointDNSAndAutoStart(t *testing.T) {
	m, _ := newTestManager(t)

	endpoint := "vpn.example.com"
	resolvers := []string{"1.1.1.1", "2606:4700:4700::1111"}
	start := true
	srv, err := m.UpdateServer("s1", api.UpdateServerRequest{
		Endpoint: &endpoint, DNS: &resolvers, AutoStart: &start,
	})
	if err != nil {
		t.Fatal(err)
	}
	if srv.Endpoint != endpoint || !slices.Equal(srv.DNS, resolvers) || !srv.AutoStart {
		t.Errorf("updated server = %+v", srv)
	}

	client, _, err := m.AddClient("s1", api.AddClientRequest{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	conf, err := m.ClientConfig("s1", client.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(conf, "Endpoint = vpn.example.com:54844") {
		t.Errorf("the new endpoint did not reach the client config:\n%s", conf)
	}

	// Clearing the endpoint hands the choice back to the detected address.
	empty := ""
	srv, err = m.UpdateServer("s1", api.UpdateServerRequest{Endpoint: &empty})
	if err != nil || srv.Endpoint != "" {
		t.Fatalf("clearing the endpoint = %q, %v", srv.Endpoint, err)
	}

	badEndpoint := "vpn.example.com:54844"
	if _, err := m.UpdateServer("s1", api.UpdateServerRequest{Endpoint: &badEndpoint}); !errors.Is(err, ErrInvalid) {
		t.Errorf("an endpoint carrying a port = %v, want ErrInvalid", err)
	}
	badDNS := []string{"dns.google"}
	if _, err := m.UpdateServer("s1", api.UpdateServerRequest{DNS: &badDNS}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a host name as a resolver = %v, want ErrInvalid", err)
	}
	if _, err := m.UpdateServer("nope", api.UpdateServerRequest{Endpoint: &endpoint}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown server = %v, want ErrNotFound", err)
	}
}

// Changing the MTU rewrites the [Interface] section and keeps every peer: the
// peers are the part of the file the model does not describe.
func TestUpdateServerRewritesTheInterfaceAndKeepsPeers(t *testing.T) {
	m, _ := newTestManager(t)
	m.mu.Lock()
	m.cfg.Servers[0].ServerPrivateKey = "SERVPRIV"
	m.cfg.Servers[0].ObfuscationParams = &api.ObfuscationParams{
		Jc: 8, Jmin: 8, Jmax: 80, S1: 15, S2: 15, S3: 15, S4: 15,
		H1: 1, H2: 2, H3: 3, H4: 4, MTU: 1280,
	}
	m.mu.Unlock()

	client, _, err := m.AddClient("s1", api.AddClientRequest{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	confPath := m.cfg.Servers[0].ConfigPath

	mtu := 1400
	if _, err := m.UpdateServer("s1", api.UpdateServerRequest{MTU: &mtu}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(confPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"MTU = 1400", "PrivateKey = SERVPRIV", "# Client: alice [id:" + client.ID + "]"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("rewritten conf missing %q:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), "MTU = 1280") {
		t.Errorf("the old MTU is still in the conf:\n%s", data)
	}

	// A padding that no longer fits under a wider MTU is refused before any
	// write, so a failed update leaves the file exactly as it was.
	before := string(data)
	wide := api.MaxMTU
	if _, err := m.UpdateServer("s1", api.UpdateServerRequest{MTU: &wide}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("MTU %d with S4 15 = %v, want ErrInvalid", wide, err)
	}
	after, err := os.ReadFile(confPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != before {
		t.Errorf("a refused MTU update rewrote the conf:\n%s", after)
	}
}

// A running interface cannot be re-created under a different MTU without
// going down first, and saying so is better than a broken tunnel.
func TestUpdateServerRefusesAnMTUChangeWhileRunning(t *testing.T) {
	m, run := newTestManager(t)
	m.mu.Lock()
	m.cfg.Servers[0].ObfuscationParams = &api.ObfuscationParams{
		Jc: 8, Jmin: 8, Jmax: 80, S1: 15, S2: 15, S3: 15, S4: 15,
		H1: 1, H2: 2, H3: 3, H4: 4, MTU: 1280,
	}
	m.mu.Unlock()
	run.Stub("ip link show wg-test-absent", "wg-test-absent: state UNKNOWN")

	mtu := 1400
	if _, err := m.UpdateServer("s1", api.UpdateServerRequest{MTU: &mtu}); !errors.Is(err, ErrConflict) {
		t.Fatalf("running MTU change = %v, want ErrConflict", err)
	}
}

// A new server uses itself as the clients' resolver unless the request says
// otherwise: the client config carries the tunnel address, not the custom
// list that is still stored for the day the switch is turned off.
func TestCreateServerDefaultsToItselfAsDNS(t *testing.T) {
	m, _ := newTestManager(t)

	srv, err := m.CreateServer(api.CreateServerRequest{
		Name: "dns", Port: 54846, Subnet: "10.30.0.0/24", MTU: 1280,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !srv.DNSViaServer {
		t.Fatal("a new server did not default to DNS via itself")
	}
	if len(srv.DNS) == 0 {
		t.Fatal("the custom list was not kept for the switch to restore")
	}

	client, _, err := m.AddClient(srv.ID, api.AddClientRequest{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	conf, err := m.ClientConfig(srv.ID, client.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(conf, "DNS = "+srv.ServerIP) {
		t.Fatalf("client config does not carry the server's tunnel address:\n%s", conf)
	}
	if strings.Contains(conf, "DNS = "+strings.Join(srv.DNS, ", ")) {
		t.Fatalf("client config still carries the custom list:\n%s", conf)
	}
}

// Switching a running server between the custom list and itself changes what
// the next client config gets without recreating anything.
func TestUpdateServerTogglesDNSBetweenCustomAndServer(t *testing.T) {
	m, _ := newTestManager(t)

	no := false
	custom := []string{"9.9.9.9"}
	srv, err := m.CreateServer(api.CreateServerRequest{
		Name: "custom", Port: 54846, Subnet: "10.31.0.0/24", MTU: 1280,
		DNS: "9.9.9.9", DNSViaServer: &no,
	})
	if err != nil {
		t.Fatal(err)
	}
	if srv.DNSViaServer || !slices.Equal(srv.DNS, custom) {
		t.Fatalf("created server = %+v, want the custom list and the switch off", srv)
	}

	client, _, err := m.AddClient(srv.ID, api.AddClientRequest{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	conf, err := m.ClientConfig(srv.ID, client.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(conf, "DNS = 9.9.9.9") {
		t.Fatalf("custom resolver did not reach the config:\n%s", conf)
	}

	yes := true
	srv, err = m.UpdateServer(srv.ID, api.UpdateServerRequest{DNSViaServer: &yes})
	if err != nil {
		t.Fatal(err)
	}
	if !srv.DNSViaServer {
		t.Fatal("the switch did not turn on")
	}
	conf, err = m.ClientConfig(srv.ID, client.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(conf, "DNS = "+srv.ServerIP) {
		t.Fatalf("server address did not reach the config after the toggle:\n%s", conf)
	}

	srv, err = m.UpdateServer(srv.ID, api.UpdateServerRequest{DNSViaServer: &no})
	if err != nil {
		t.Fatal(err)
	}
	if srv.DNSViaServer {
		t.Fatal("the switch did not turn off")
	}
	conf, err = m.ClientConfig(srv.ID, client.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(conf, "DNS = 9.9.9.9") {
		t.Fatalf("the stored custom list did not come back:\n%s", conf)
	}
}
