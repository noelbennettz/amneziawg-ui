package manager

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/awg/awgtest"
)

func TestTrafficSnapshotJoinsPeersWithClients(t *testing.T) {
	m, run := newTestManager(t)
	seen, _, _ := m.AddClient("s1", api.AddClientRequest{Name: "seen"})
	quiet, _, _ := m.AddClient("s1", api.AddClientRequest{Name: "quiet"})

	// A peer the interface knows but the panel does not (added by hand to
	// the .conf) still counts towards the server's total. The dump listing is
	// asked for first and shares the prefix, so this test - which is about the
	// three-listing fallback - refuses it.
	run.Fail("/usr/bin/awg show wg-test-absent dump", awgtest.ErrNotInstalled)
	run.Stub("/usr/bin/awg show wg-test-absent",
		"interface: wg-test-absent\n\npeer: "+seen.ClientPublicKey+"\n  endpoint: 203.0.113.5:1\n\npeer: STRANGER\n")
	run.Stub("/usr/bin/awg show wg-test-absent transfer",
		seen.ClientPublicKey+"\t1024\t2048\nSTRANGER\t6\t8\n")
	run.Stub("/usr/bin/awg show wg-test-absent latest-handshakes",
		seen.ClientPublicKey+"\t"+strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10)+"\nSTRANGER\t0\n")

	snap := m.TrafficSnapshot()
	peers := snap.ClientTraffic["s1"]
	if peers[seen.ID].Received != "1.00 KB" || peers[seen.ID].Sent != "2.00 KB" || peers[seen.ID].Endpoint != "203.0.113.5:1" {
		t.Errorf("seen client = %+v", peers[seen.ID])
	}
	if !peers[seen.ID].Online || peers[quiet.ID].Online {
		t.Errorf("online: seen = %v, quiet = %v", peers[seen.ID].Online, peers[quiet.ID].Online)
	}
	if peers[quiet.ID].Received != "0 B" || peers[quiet.ID].LastHandshake != "Never" {
		t.Errorf("quiet client = %+v", peers[quiet.ID])
	}
	if _, ok := peers["STRANGER"]; ok || len(peers) != 2 {
		t.Errorf("client traffic = %+v, want only the panel's clients", peers)
	}
	got := snap.ServerTraffic["s1"]
	if got.UptimeSeconds < 0 {
		t.Errorf("uptime = %v, want a running counter", got.UptimeSeconds)
	}
	got.UptimeSeconds = 0
	if want := (api.InterfaceTraffic{RX: "1.01 KB", TX: "2.01 KB", RXBytes: 1030, TXBytes: 2056}); got != want {
		t.Errorf("server traffic = %+v, want %+v", got, want)
	}
}

// An interface that is up but has no peers yet is still reported, with
// zeros: the card shows a live server, not a stale one.
func TestTrafficSnapshotReportsAnEmptyInterface(t *testing.T) {
	m, run := newTestManager(t)
	run.Stub("/usr/bin/awg show wg-test-absent", "interface: wg-test-absent\n  listening port: 1\n")

	snap := m.TrafficSnapshot()
	got, ok := snap.ServerTraffic["s1"]
	if !ok || got.RX != "0 B" || got.RXBytes != 0 || len(snap.ClientTraffic) != 0 {
		t.Errorf("snapshot = %+v", snap)
	}
}

// The uptime counts from the moment the interface was seen coming up and
// survives the status cache expiring; a stop resets it.
func TestInterfaceUptimeCountsFromTheFirstSighting(t *testing.T) {
	m, _ := newTestManager(t)
	iface := m.cfg.Servers[0].Interface

	if got := m.interfaceUptime(iface); got != 0 {
		t.Errorf("uptime of an unseen interface = %v, want 0", got)
	}

	m.noteServerStatus(iface, "running")
	m.statusMu.Lock()
	seen := m.statuses[iface]
	seen.since = seen.since.Add(-time.Hour)
	seen.at = seen.at.Add(-time.Hour)
	m.statuses[iface] = seen
	m.statusMu.Unlock()

	m.noteServerStatus(iface, "running")
	if got := m.interfaceUptime(iface); got < 3600 {
		t.Errorf("uptime after a repeat sighting = %v, want the original hour kept", got)
	}

	m.noteServerStatus(iface, "stopped")
	if got := m.interfaceUptime(iface); got != 0 {
		t.Errorf("uptime of a stopped interface = %v, want 0", got)
	}
}

// A server whose interface is down contributes nothing rather than zeros, so
// the page keeps showing the last counters it had.
func TestTrafficSnapshotSkipsDownInterfaces(t *testing.T) {
	m, _ := newTestManager(t)
	snap := m.TrafficSnapshot()
	if len(snap.ClientTraffic) != 0 || len(snap.ServerTraffic) != 0 {
		t.Errorf("down interface reported traffic: %+v", snap)
	}
}

// The host gauges ride along in the same poll. What exactly they read is the
// sysinfo package's business; here it is enough that the real procfs gets
// through to the response.
func TestTrafficSnapshotCarriesSystemMetrics(t *testing.T) {
	m, _ := newTestManager(t)
	sys := m.TrafficSnapshot().System
	if sys.CPU.Cores == 0 || sys.CPU.TotalSeconds == 0 || sys.Memory.Total == 0 {
		t.Errorf("system metrics = %+v", sys)
	}
}

// Requests read the same published snapshot instead of each running awg over
// every server. The snapshot is produced by the background sampler in
// production; a manager that never called Start collects once lazily and
// shares that answer from then on.
func TestTrafficSnapshotIsSharedForAMoment(t *testing.T) {
	m, run := newTestManager(t)
	run.Stub("/usr/bin/awg show wg-test-absent dump", "")

	m.TrafficSnapshot()
	m.TrafficSnapshot()

	if len(run.Commands) != 1 {
		t.Errorf("ran %d commands, want 1: %v", len(run.Commands), run.Commands)
	}
}

// A panel with more than one server asks awg once for all of them: the kernel
// dumps every peer table either way, so the poll costs one process instead of
// one per server, every few seconds, for every open tab.
func TestTrafficSnapshotAsksOnceForEveryInterface(t *testing.T) {
	m, run := newTestManager(t)
	alice, _, err := m.AddClient("s1", api.AddClientRequest{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.Servers = append(m.cfg.Servers, api.Server{
		ID: "s2", Name: "srv2", Interface: "wg-second", ConfigPath: m.cfg.Servers[0].ConfigPath,
		Subnet: "10.0.2.0/24", ServerIP: "10.0.2.1", MTU: 1280, Port: 54846, Clients: []api.Client{},
	})

	handshake := strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10)
	run.Commands = nil
	run.Stub("/usr/bin/awg show all dump", strings.Join([]string{
		"wg-test-absent\tPRIV1\tPUB1\t54844\toff",
		"wg-test-absent\t" + alice.ClientPublicKey + "\t(none)\t203.0.113.5:1\t10.0.1.2/32\t" + handshake + "\t1024\t2048\toff",
		"wg-second\tPRIV2\tPUB2\t54846\toff",
	}, "\n"))

	snap := m.TrafficSnapshot()

	if got := snap.ClientTraffic["s1"][alice.ID]; got.Received != "1.00 KB" || got.Sent != "2.00 KB" || !got.Online {
		t.Errorf("alice = %+v", got)
	}
	// The second interface has no peers: it is still up, and reported with
	// zeros rather than left out.
	if _, ok := snap.ServerTraffic["s2"]; !ok {
		t.Errorf("server traffic = %+v, want an entry for s2", snap.ServerTraffic)
	}
	if len(run.Commands) != 1 {
		t.Errorf("ran %d commands, want 1: %v", len(run.Commands), run.Commands)
	}
}

// A server that is down has no counters, and asking awg about it costs two
// processes per poll: the dump call fails, and the listing it falls back to
// fails as well. The quiet mark keeps the next polls off it for a while.
func TestStoppedServerIsNotAskedAgainForAWhile(t *testing.T) {
	m, run := newTestManager(t)
	run.Fail("/usr/bin/awg show wg-test-absent", awgtest.ErrNotInstalled)

	for range 3 {
		if snap := m.collectTraffic(); len(snap.ServerTraffic) != 0 {
			t.Fatalf("a stopped server reported traffic: %+v", snap.ServerTraffic)
		}
	}

	// Two commands for the first attempt (dump, then the fallback) and none
	// for the two polls after it.
	if len(run.Commands) != 2 {
		t.Errorf("ran %d commands, want 2: %v", len(run.Commands), run.Commands)
	}

	// Starting it clears the mark: the next poll asks again.
	m.wake("wg-test-absent")
	m.collectTraffic()
	if len(run.Commands) != 4 {
		t.Errorf("after a wake, %d commands in total, want 4: %v", len(run.Commands), run.Commands)
	}
}
