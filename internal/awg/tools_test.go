package awg_test

import (
	"bytes"
	"crypto/ecdh"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"amneziawg-web-ui/internal/awg"
	"amneziawg-web-ui/internal/awg/awgtest"
)

const showOutput = `interface: wg-abc123
  public key: SRVPUB
  listening port: 54844

peer: PEER1
  endpoint: 203.0.113.5:51820
  allowed ips: 10.0.1.2/32
  latest handshake: 1 minute, 3 seconds ago
  transfer: 1.20 MiB received, 3.40 MiB sent

peer: PEER2
  allowed ips: 10.0.1.3/32
`

func TestParseShow(t *testing.T) {
	peers := awg.ParseShow(showOutput)
	if len(peers) != 2 {
		t.Fatalf("peers = %v", peers)
	}
	p1 := peers["PEER1"]
	if p1.Endpoint != "203.0.113.5:51820" || p1.LastHandshake != "1 minute, 3 seconds ago" {
		t.Errorf("PEER1 = %+v", p1)
	}
	p2 := peers["PEER2"]
	if p2.LastHandshake != "Never" || p2.Endpoint != "" {
		t.Errorf("PEER2 = %+v", p2)
	}
}

// The bytes come from the transfer listing, exact and for every peer, not
// from the rounded "1.20 MiB" of the plain one.
func TestShowPeersTakesBytesFromTheTransferListing(t *testing.T) {
	// The dump listing is asked for first and the stub below shares its
	// prefix, so it has to be refused explicitly for the fallback path to be
	// the thing under test.
	run := awgtest.New().
		Fail("/usr/bin/awg show wg-up dump", awgtest.ErrNotInstalled).
		Stub("/usr/bin/awg show wg-up", showOutput).
		Stub("/usr/bin/awg show wg-up transfer", "PEER1\t1258291\t3565158\nPEER2\t0\t0\nbroken line\n")
	tools := awg.New(run)

	peers := tools.ShowPeers("wg-up")
	if p := peers["PEER1"]; p.RXBytes != 1258291 || p.TXBytes != 3565158 || p.Endpoint != "203.0.113.5:51820" {
		t.Errorf("PEER1 = %+v", p)
	}
	if p := peers["PEER2"]; p.RXBytes != 0 || p.TXBytes != 0 || p.LastHandshake != "Never" {
		t.Errorf("PEER2 = %+v", p)
	}
	if len(peers) != 2 {
		t.Errorf("peers = %v, want the two of the listing", peers)
	}
	if !peers["PEER1"].HandshakeAt.IsZero() {
		t.Errorf("PEER1 handshake = %v, want zero without the listing", peers["PEER1"].HandshakeAt)
	}
	if tools.ShowPeers("wg-down") != nil {
		t.Error("a down interface reported peers")
	}
}

// A zero timestamp is a peer that never shook hands, not the Unix epoch.
func TestParseLatestHandshakes(t *testing.T) {
	got := awg.ParseLatestHandshakes("PEER1\t1700000000\nPEER2\t0\nbroken\nPEER3\tsoon\n")
	if len(got) != 1 || got["PEER1"].Unix() != 1700000000 {
		t.Errorf("handshakes = %v, want only PEER1", got)
	}
}

func TestInterfaceUpAsksTheKernel(t *testing.T) {
	run := awgtest.New().Stub("ip link show wg-up", "5: wg-up: <POINTOPOINT,NOARP,UP,LOWER_UP> state UNKNOWN")
	tools := awg.New(run)

	if !tools.InterfaceUp("wg-up") {
		t.Error("an interface the kernel lists was reported down")
	}
	if tools.InterfaceUp("wg-down") || tools.InterfaceUp("") {
		t.Error("a missing interface was reported up")
	}
}

// `awg show all dump` carries every interface's peers in one answer, with the
// interface name in front of each field group: one process for the whole
// traffic poll instead of one per server.
func TestParseAllPeerDump(t *testing.T) {
	now := time.Unix(1_700_000_100, 0)
	output := strings.Join([]string{
		"wg-1\tPRIV1\tPUB1\t51820\toff",
		"wg-1\tPEER1\t(none)\t203.0.113.5:1\t10.0.1.2/32\t1700000040\t1024\t2048\toff",
		"wg-2\tPRIV2\tPUB2\t51821\toff",
	}, "\n")

	peers, ok := awg.ParseAllPeerDump(output, now)
	if !ok {
		t.Fatalf("the batch dump was refused: %q", output)
	}
	if len(peers) != 2 {
		t.Fatalf("interfaces = %d, want 2: %v", len(peers), peers)
	}
	got := peers["wg-1"]["PEER1"]
	if got.RXBytes != 1024 || got.TXBytes != 2048 || got.Endpoint != "203.0.113.5:1" {
		t.Errorf("PEER1 = %+v", got)
	}
	if want := "1 minute, 0 seconds ago"; got.LastHandshake != want {
		t.Errorf("PEER1 handshake = %q, want %q", got.LastHandshake, want)
	}
	// An interface with no peers is up, not missing: the card shows a live
	// server with zeros.
	if empty, ok := peers["wg-2"]; !ok || len(empty) != 0 {
		t.Errorf("wg-2 = %v, want an interface with no peers", peers["wg-2"])
	}
}

// A dump that is not the format above must not be reported as traffic: the
// caller asks per interface instead of inventing counters.
func TestParseAllPeerDumpRefusesAnotherFormat(t *testing.T) {
	if _, ok := awg.ParseAllPeerDump("wg-1 alternative-format\tline", time.Now()); ok {
		t.Error("an unknown line shape was accepted as a peer dump")
	}
}

func TestShowPeersAllAnswersInOneCommand(t *testing.T) {
	run := awgtest.New().Stub("/usr/bin/awg show all dump",
		"wg-1\tPRIV1\tPUB1\t51820\toff\n"+
			"wg-1\tPEER1\t(none)\t(none)\t10.0.1.2/32\t0\t7\t9\toff\n"+
			"wg-2\tPRIV2\tPUB2\t51821\toff")
	tools := awg.New(run)

	peers, ok := tools.ShowPeersAll()
	if !ok {
		t.Fatal("the batch dump was refused")
	}
	if peers["wg-1"]["PEER1"].RXBytes != 7 || peers["wg-1"]["PEER1"].TXBytes != 9 {
		t.Errorf("wg-1 peers = %v", peers["wg-1"])
	}
	if len(peers["wg-2"]) != 0 {
		t.Errorf("wg-2 peers = %v, want none", peers["wg-2"])
	}
	if len(run.Commands) != 1 {
		t.Errorf("ran %d commands, want 1: %v", len(run.Commands), run.Commands)
	}
}

// An awg without the batch form is asked once, not on every poll: tools change
// with the image, and a probe per poll would be a failing process every few
// seconds.
func TestShowPeersAllRemembersARefusal(t *testing.T) {
	run := awgtest.New().Fail("/usr/bin/awg show all dump", awgtest.ErrNotInstalled)
	tools := awg.New(run)

	for range 3 {
		if _, ok := tools.ShowPeersAll(); ok {
			t.Fatal("an unsupported batch dump was reported as an answer")
		}
	}
	if len(run.Commands) != 1 {
		t.Errorf("ran %d commands, want 1: %v", len(run.Commands), run.Commands)
	}
}

// Without the binaries the fallback keys must still be well-formed, so the
// config can be written and read back on a development machine.
func TestKeyGenerationFallsBackToRandomKeys(t *testing.T) {
	tools := awg.New(awgtest.New())

	pair := tools.GenerateKeyPair()
	for _, k := range []string{pair.Private, pair.Public, tools.GeneratePresharedKey()} {
		raw, err := base64.StdEncoding.DecodeString(k)
		if err != nil || len(raw) != 32 {
			t.Errorf("fallback key %q: %d bytes, %v", k, len(raw), err)
		}
	}
	if pair.Private == pair.Public {
		t.Error("the fallback handed out one key twice")
	}
}

func TestKeyGenerationUsesAwgWhenPresent(t *testing.T) {
	run := awgtest.New().Stub("awg genkey", "PRIV").Stub("echo 'PRIV' | awg pubkey", "PUB").Stub("awg genpsk", "PSK")
	tools := awg.New(run)

	if pair := tools.GenerateKeyPair(); pair.Private != "PRIV" || pair.Public != "PUB" {
		t.Errorf("GenerateKeyPair = %+v", pair)
	}
	if psk := tools.GeneratePresharedKey(); psk != "PSK" {
		t.Errorf("GeneratePresharedKey = %q", psk)
	}
}

// A server with no NAT is up, answers handshakes and forwards nothing, and
// its clients report "connected, no internet". The caller can only say
// something useful about that if the firewall step speaks up: a script that is
// not deployed and a script that fails are the same silence otherwise.
func TestIPTablesScriptsReportWhenNotDeployed(t *testing.T) {
	run := awgtest.New()
	tools := awg.New(run)
	tools.ScriptsDir = t.TempDir()

	_, err := tools.SetupIPTables("wg-x", "10.0.1.0/24", "fd42:ab12::/64")
	if err == nil || !strings.Contains(err.Error(), "not deployed") {
		t.Errorf("SetupIPTables = %v, want an error saying the script is missing", err)
	}
	if err := tools.CleanupIPTables("wg-x", "10.0.1.0/24", ""); err == nil {
		t.Error("CleanupIPTables reported success with no script")
	}
	if len(run.Commands) != 0 {
		t.Errorf("scripts that do not exist were run: %v", run.Commands)
	}
}

// A start that fell back to userspace and then had its .conf rejected: what
// reaches the user is the rejection, not awg-quick's trace and banner.
func TestQuickUpReportsTheFailingStep(t *testing.T) {
	stderr := "[#] ip link add wg-1 type amneziawg\n" +
		"Error: Unknown device type.\n" +
		"[!] Missing WireGuard (Amnezia VPN) kernel module. Falling back to slow userspace implementation.\n" +
		"[#] proxy wg-1\n" +
		"┌────┐\n│  Running amneziawg-go is not required  │\n| https://github.com/amnezia-vpn/amneziawg-linux-kernel-module │\n└────┘\n" +
		"[#] awg setconf wg-1 /dev/fd/63\n" +
		"Line unrecognized: `BogusKey=42'\n" +
		"Configuration parsing error\n" +
		"[#] ip link delete dev wg-1"
	run := awgtest.New().Fail("/usr/bin/awg-quick up", &awg.ExitError{Err: errors.New("exit status 1"), Stderr: stderr})

	err := awg.New(run).QuickUp("wg-1")
	want := "awg-quick up wg-1: exit status 1: Line unrecognized: `BogusKey=42'\nConfiguration parsing error"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %q, want %q", err, want)
	}
}

// Without the "[#]" trace there is nothing to cut, and stderr goes out whole.
func TestQuickUpKeepsUntracedStderr(t *testing.T) {
	run := awgtest.New().Fail("/usr/bin/awg-quick up", &awg.ExitError{Err: errors.New("exit status 1"), Stderr: "awg-quick: `wg-1' already exists"})

	err := awg.New(run).QuickUp("wg-1")
	if want := "awg-quick up wg-1: exit status 1: awg-quick: `wg-1' already exists"; err == nil || err.Error() != want {
		t.Fatalf("err = %q, want %q", err, want)
	}
}

// The dump listing carries everything ShowPeers needs, so a poll costs one
// awg process instead of three - each of which made the kernel dump the whole
// peer table again.
func TestShowPeersTakesTheDumpListingInOneCommand(t *testing.T) {
	handshake := strconv.FormatInt(time.Now().Add(-63*time.Second).Unix(), 10)
	run := awgtest.New().Stub("/usr/bin/awg show wg-up dump",
		"PEER1\tPSK1\t203.0.113.5:51820\t10.0.0.2/32\t"+handshake+"\t1258291\t3565158\t25\n"+
			"PEER2\tPSK2\t(none)\t10.0.0.3/32\t0\t0\t0\toff\n")

	peers := awg.New(run).ShowPeers("wg-up")

	if len(run.Commands) != 1 {
		t.Errorf("ran %d commands, want 1: %v", len(run.Commands), run.Commands)
	}
	if p := peers["PEER1"]; p.RXBytes != 1258291 || p.TXBytes != 3565158 || p.Endpoint != "203.0.113.5:51820" {
		t.Errorf("PEER1 = %+v", p)
	}
	// The age is worded the way the plain listing words it, from the
	// timestamp the dump carries.
	if got := peers["PEER1"].LastHandshake; got != "1 minute, 3 seconds ago" {
		t.Errorf("PEER1 handshake = %q", got)
	}
	if !peers["PEER1"].HandshakeAt.After(time.Now().Add(-2 * time.Minute)) {
		t.Errorf("PEER1 handshake time = %v", peers["PEER1"].HandshakeAt)
	}
	if p := peers["PEER2"]; p.Endpoint != "" || p.LastHandshake != "Never" || !p.HandshakeAt.IsZero() {
		t.Errorf("PEER2 = %+v, want no endpoint and no handshake", p)
	}
}

// A server with no NAT is up, answers handshakes and forwards nothing, and
// its clients report "connected, no internet". A script that fails is the same
// silence as a script that is not there unless the firewall step says so.
func TestSetupIPTablesReportsAScriptThatFails(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "setup_iptables.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := awgtest.New().Fail(script, errors.New("iptables: permission denied"))
	tools := awg.New(run)
	tools.ScriptsDir = dir

	_, err := tools.SetupIPTables("wg-abc123", "10.0.1.0/24", "")
	if err == nil {
		t.Fatal("a failing setup_iptables.sh was reported as success")
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("error should carry what the script said, got %v", err)
	}
	if !run.Ran(script + " wg-abc123 10.0.1.0/24 ") {
		t.Errorf("the script was not run with the interface and subnet: %v", run.Commands)
	}
}

// The wording has to match awg's own, because the panel shows it verbatim.
func TestFormatHandshakeAge(t *testing.T) {
	cases := map[time.Duration]string{
		0:                             "0 seconds ago",
		time.Second:                   "1 second ago",
		63 * time.Second:              "1 minute, 3 seconds ago",
		2*time.Minute + 1*time.Second: "2 minutes, 1 second ago",
		3*time.Hour + 4*time.Minute + 5*time.Second: "3 hours, 4 minutes, 5 seconds ago",
		26 * time.Hour:       "1 day, 2 hours, 0 seconds ago",
		400 * 24 * time.Hour: "1 year, 35 days, 0 seconds ago",
	}
	for age, want := range cases {
		if got := awg.FormatHandshakeAge(age); got != want {
			t.Errorf("FormatHandshakeAge(%v) = %q, want %q", age, got, want)
		}
	}
}

// The fallback pair has to be usable: a public key drawn independently of the
// private one makes a config that reads back cleanly and can never handshake.
func TestKeyGenerationFallbackPairsTheKeys(t *testing.T) {
	// No awg at all.
	assertPairMatches(t, awg.New(awgtest.New()).GenerateKeyPair())

	// genkey works, pubkey does not: the private key still has no public half
	// to hand out, so the whole pair is redrawn rather than half of it kept.
	partial := awg.New(awgtest.New().Stub("awg genkey", "PRIVKEYFROMTOOL"))
	assertPairMatches(t, partial.GenerateKeyPair())
}

func assertPairMatches(t *testing.T, pair awg.KeyPair) {
	t.Helper()

	priv, err := base64.StdEncoding.DecodeString(pair.Private)
	if err != nil || len(priv) != 32 {
		t.Fatalf("private key %q is not 32 base64 bytes: %v", pair.Private, err)
	}
	pub, err := base64.StdEncoding.DecodeString(pair.Public)
	if err != nil || len(pub) != 32 {
		t.Fatalf("public key %q is not 32 base64 bytes: %v", pair.Public, err)
	}
	key, err := ecdh.X25519().NewPrivateKey(priv)
	if err != nil {
		t.Fatalf("private key is not a Curve25519 key: %v", err)
	}
	if !bytes.Equal(key.PublicKey().Bytes(), pub) {
		t.Errorf("public key %q does not belong to private key %q", pair.Public, pair.Private)
	}
}
