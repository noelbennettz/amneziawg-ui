package wgconf

import (
	"strings"
	"testing"

	"amneziawg-web-ui/internal/awg"
)

// key is a real 32-byte base64 key, which is what the parser checks for.
func key() string { return awg.RandomKey() }

// conf3 is a fully obfuscated config of the shape this panel writes, with two
// peers - the second without a preshared key, which imported peers may well
// have.
func conf3() string {
	return `# AmneziaWG
[Interface]
PrivateKey = ` + key() + `
Address = 10.9.0.1/24, fd42:454::1/64
ListenPort = 54844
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
HeaderProtectionKey = ` + key() + `
RandomTrailers = on

# alice laptop
[Peer]
PublicKey = ` + key() + `
PresharedKey = ` + key() + `
AllowedIPs = 10.9.0.2/32, fd42:454::2/128

[Peer]
PublicKey = ` + key() + `
AllowedIPs = 10.9.0.3/32
`
}

func TestParseServerConf(t *testing.T) {
	imported, err := ParseServerConf(conf3())
	if err != nil {
		t.Fatalf("ParseServerConf: %v", err)
	}

	if len(imported.Addresses) != 2 || imported.Addresses[0] != "10.9.0.1/24" {
		t.Errorf("Addresses = %v", imported.Addresses)
	}
	if imported.ListenPort != 54844 || imported.MTU != 1420 {
		t.Errorf("port/MTU = %d/%d", imported.ListenPort, imported.MTU)
	}
	if imported.PrivateKey == "" {
		t.Error("no private key")
	}
	if imported.Obfuscation == nil {
		t.Fatal("obfuscation was dropped")
	}
	p := imported.Obfuscation
	if p.S1 != 24 || p.S2 != 30 || p.H1 != 1000000 || p.HeaderProtectionKey == "" || !p.RandomTrailers {
		t.Errorf("obfuscation = %+v", p)
	}
	if len(imported.Peers) != 2 {
		t.Fatalf("%d peers, want 2", len(imported.Peers))
	}
	if imported.Peers[0].Name != "alice laptop" {
		t.Errorf("the comment above the first peer was not taken as its name: %q", imported.Peers[0].Name)
	}
	if imported.Peers[0].PresharedKey == "" || imported.Peers[1].PresharedKey != "" {
		t.Errorf("preshared keys = %q / %q", imported.Peers[0].PresharedKey, imported.Peers[1].PresharedKey)
	}
	if got := imported.Peers[1].AllowedIPs; len(got) != 1 || got[0] != "10.9.0.3/32" {
		t.Errorf("second peer's AllowedIPs = %v", got)
	}
}

// A plain WireGuard config is an import the panel can serve; it is just not
// obfuscated.
func TestParsePlainWireGuard(t *testing.T) {
	imported, err := ParseServerConf(`[Interface]
PrivateKey = ` + key() + `
Address = 10.9.0.1/24
ListenPort = 54844
`)
	if err != nil {
		t.Fatalf("ParseServerConf: %v", err)
	}
	if imported.Obfuscation != nil {
		t.Error("a config without parameters came back obfuscated")
	}
	if len(imported.Peers) != 0 {
		t.Errorf("%d peers, want none", len(imported.Peers))
	}
}

func TestParseServerConfRefuses(t *testing.T) {
	base := `[Interface]
PrivateKey = ` + key() + `
Address = 10.9.0.1/24
ListenPort = 54844
`

	cases := map[string]struct {
		config string
		want   string
	}{
		"no interface": {
			config: "[Peer]\nPublicKey = " + key() + "\nAllowedIPs = 10.9.0.2/32\n",
			want:   "[Peer] before [Interface]",
		},
		"script that runs as root": {
			config: base + "PostUp = iptables -F\n",
			want:   "PostUp would change how the interface runs",
		},
		"unknown key": {
			config: base + "Frobnicate = 3\n",
			want:   "Frobnicate is not a key this panel understands",
		},
		"unknown section": {
			config: base + "[Peer]\nPublicKey = " + key() + "\nAllowedIPs = 10.9.0.2/32\n[WireGuard]\n",
			want:   "not a section this panel understands",
		},
		"no address": {
			config: "[Interface]\nPrivateKey = " + key() + "\nListenPort = 54844\n",
			want:   "no Address",
		},
		"no port": {
			config: "[Interface]\nPrivateKey = " + key() + "\nAddress = 10.9.0.1/24\n",
			want:   "no ListenPort",
		},
		"short key": {
			config: "[Interface]\nPrivateKey = abc\nAddress = 10.9.0.1/24\nListenPort = 54844\n",
			want:   "not a 32-byte base64 key",
		},
		"amnezia 2.0": {
			config: base + "Jc = 5\nJmin = 50\nJmax = 1000\nS1 = 24\nS2 = 30\nS3 = 40\nS4 = 20\n",
			want:   "HeaderProtectionKey",
		},
		"half a parameter set": {
			config: base + "HeaderProtectionKey = " + key() + "\nS1 = 24\n",
			want:   "no Jc",
		},
		"two interfaces": {
			config: base + base,
			want:   "a second [Interface] section",
		},
		"line without an equals sign": {
			config: base + "nonsense\n",
			want:   "is not a key = value line",
		},
	}

	for name, tc := range cases {
		_, err := ParseServerConf(tc.config)
		if err == nil {
			t.Errorf("%s: parsed without an error", name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %q, want it to mention %q", name, err, tc.want)
		}
	}
}

// The line number is part of the message: the operator has to be able to find
// the offending line in the file they pasted.
func TestParseServerConfNamesTheLine(t *testing.T) {
	_, err := ParseServerConf("[Interface]\nPrivateKey = " + key() + "\nPostUp = true\n")
	if err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Errorf("error = %v, want it to name line 3", err)
	}
}

// MaxImportedPeers is a limit, not a suggestion.
func TestParseServerConfBoundsThePeers(t *testing.T) {
	config := "[Interface]\nPrivateKey = " + key() + "\nAddress = 10.9.0.1/24\nListenPort = 54844\n"
	peer := "[Peer]\nPublicKey = " + key() + "\nAllowedIPs = 10.9.0.2/32\n"
	if _, err := ParseServerConf(config + strings.Repeat(peer, MaxImportedPeers+1)); err == nil {
		t.Errorf("a config with %d peers was accepted", MaxImportedPeers+1)
	}
}
