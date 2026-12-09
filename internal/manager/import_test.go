package manager

import (
	"errors"
	"os"
	"strings"
	"testing"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/awg"
)

// importedConf is what another installation's server .conf looks like: its own
// private key, its own addresses, its own obfuscation values and two peers -
// one with a preshared key, one without.
func importedConf(t *testing.T) string {
	t.Helper()

	return `# moved here from the old box
[Interface]
PrivateKey = ` + awg.RandomKey() + `
Address = 10.20.0.1/24, fd42:1234::1/64
ListenPort = 54900
SaveConfig = false
MTU = 1420
Jc = 5
Jmin = 50
Jmax = 1000
S1 = 24
S2 = 30
S3 = 40
S4 = 20
H1 = 1000000
H2 = 1000001
H3 = 1000002
H4 = 1000003
HeaderProtectionKey = ` + awg.RandomKey() + `
RandomTrailers = on

# alice
[Peer]
PublicKey = ` + awg.RandomKey() + `
PresharedKey = ` + awg.RandomKey() + `
AllowedIPs = 10.20.0.2/32, fd42:1234::2/128

[Peer]
PublicKey = ` + awg.RandomKey() + `
AllowedIPs = 10.20.0.3/32
`
}

// The parameters are kept, not re-rolled: a client that already holds a config
// only keeps working if the interface comes back with the numbers it had.
func TestImportServerKeepsTheInterfaceAndItsPeers(t *testing.T) {
	m, _ := newTestManager(t)

	srv, err := m.ImportServer(api.ImportServerRequest{Name: "old box", Config: importedConf(t)})
	if err != nil {
		t.Fatalf("ImportServer: %v", err)
	}

	if srv.Name != "old box" || srv.Port != 54900 || srv.MTU != 1420 {
		t.Errorf("name/port/MTU = %q/%d/%d", srv.Name, srv.Port, srv.MTU)
	}
	if srv.Subnet != "10.20.0.0/24" || srv.ServerIP != "10.20.0.1" {
		t.Errorf("subnet/address = %s/%s", srv.Subnet, srv.ServerIP)
	}
	if srv.SubnetV6 != "fd42:1234::/64" || srv.ServerIPV6 != "fd42:1234::1" {
		t.Errorf("ipv6 subnet/address = %s/%s", srv.SubnetV6, srv.ServerIPV6)
	}
	if !srv.ObfuscationEnabled || srv.ObfuscationParams == nil {
		t.Fatal("the imported server is not obfuscated")
	}
	if p := srv.ObfuscationParams; p.S1 != 24 || p.H1 != 1000000 || !p.RandomTrailers || p.HeaderProtectionKey == "" {
		t.Errorf("obfuscation = %+v", p)
	}
	public, err := awg.PublicKey(srv.ServerPrivateKey)
	if err != nil || srv.ServerPublicKey != public {
		t.Errorf("ServerPublicKey = %q, want the one derived from the imported private key (%v)", srv.ServerPublicKey, err)
	}

	if len(srv.Clients) != 2 {
		t.Fatalf("%d clients, want the two peers", len(srv.Clients))
	}
	alice, second := srv.Clients[0], srv.Clients[1]
	if alice.Name != "alice" || alice.ClientIP != "10.20.0.2" || alice.ClientIPV6 != "fd42:1234::2" {
		t.Errorf("first peer = %+v", alice)
	}
	if !alice.Imported || !second.Imported {
		t.Error("imported peers are not marked as such")
	}
	if alice.PresharedKey == "" || second.PresharedKey != "" {
		t.Errorf("preshared keys = %q / %q", alice.PresharedKey, second.PresharedKey)
	}
	if second.ClientIP != "10.20.0.3" || second.Name != "peer 2" {
		t.Errorf("second peer = %+v", second)
	}

	// The .conf on disk is the one the interface will be started from: the
	// imported parameters and a peer block that does not carry an empty
	// PresharedKey line, which awg would refuse.
	data, err := os.ReadFile(srv.ConfigPath)
	if err != nil {
		t.Fatalf("read the config: %v", err)
	}
	conf := string(data)
	for _, want := range []string{"ListenPort = 54900", "S1 = 24", "H1 = 1000000", "RandomTrailers = on", "# Client: alice"} {
		if !strings.Contains(conf, want) {
			t.Errorf("the config has no %q:\n%s", want, conf)
		}
	}
	if strings.Contains(conf, "PresharedKey = \n") {
		t.Errorf("the config carries an empty PresharedKey line, which awg refuses:\n%s", conf)
	}

	// The peers' private keys were never here, so their configs cannot be
	// handed out again.
	if _, err := m.ClientConfig(srv.ID, alice.ID, true); !errors.Is(err, ErrNoKey) {
		t.Errorf("ClientConfig on an imported peer = %v, want ErrNoKey", err)
	}
}

// What the panel cannot represent faithfully is refused rather than imported
// with a guess.
func TestImportServerRefusesWhatItCannotKeep(t *testing.T) {
	m, _ := newTestManager(t)

	cases := map[string]struct {
		config string
		want   error
	}{
		"a port another server holds": {
			config: strings.Replace(importedConf(t), "ListenPort = 54900", "ListenPort = 54844", 1),
			want:   ErrConflict,
		},
		"a subnet another server holds": {
			config: strings.Replace(importedConf(t), "Address = 10.20.0.1/24", "Address = 10.0.1.1/24", 1),
			want:   ErrConflict,
		},
		"a peer that routes a subnet": {
			config: strings.Replace(importedConf(t), "AllowedIPs = 10.20.0.3/32", "AllowedIPs = 10.20.3.0/24", 1),
			want:   ErrInvalid,
		},
		"a peer outside the subnet": {
			config: strings.Replace(importedConf(t), "AllowedIPs = 10.20.0.3/32", "AllowedIPs = 10.30.0.3/32", 1),
			want:   ErrInvalid,
		},
		"amnezia 2.0": {
			config: `[Interface]
PrivateKey = ` + awg.RandomKey() + `
Address = 10.20.0.1/24
ListenPort = 54900
Jc = 5
Jmin = 50
Jmax = 1000
S1 = 24
S2 = 30
S3 = 40
S4 = 20
`,
			want: ErrInvalid,
		},
	}

	for name, tc := range cases {
		_, err := m.ImportServer(api.ImportServerRequest{Config: tc.config})
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: ImportServer = %v, want %v", name, err, tc.want)
		}
	}
}
