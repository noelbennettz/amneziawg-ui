package manager

import (
	"strconv"
	"testing"
	"time"

	"amneziawg-web-ui/internal/api"
)

// peerDumpLine is one peer line of `awg show <iface> dump` for a client, with
// the given cumulative counters.
func peerDumpLine(c api.Client, rx, tx uint64) string {
	return c.ClientPublicKey + "\tPSK\t(none)\t10.0.1.2/32\t0\t" +
		strconv.FormatUint(rx, 10) + "\t" + strconv.FormatUint(tx, 10) + "\t0\n"
}

// The quota is a total the panel owns: the counters are cumulative, so the
// first reading only becomes the baseline and the ones after it are added.
func TestQuotaCountsTrafficBetweenSamples(t *testing.T) {
	m, run := newTestManager(t)
	client, _, err := m.AddClient("s1", api.AddClientRequest{Name: "c", TrafficLimit: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}

	run.Stub("/usr/bin/awg show wg-test-absent dump", peerDumpLine(*client, 1000, 500))
	if !m.accrueTraffic() {
		t.Fatal("the first sample should have been recorded")
	}
	if got, _ := m.Client("s1", client.ID); got.TrafficUsed != 0 {
		t.Errorf("after the first sample: used = %d, want 0 - it is the baseline", got.TrafficUsed)
	}

	run.Stub("/usr/bin/awg show wg-test-absent dump", peerDumpLine(*client, 3000, 1500))
	m.accrueTraffic()
	got, _ := m.Client("s1", client.ID)
	if want := uint64(2000 + 1000); got.TrafficUsed != want {
		t.Errorf("used = %d, want %d (the deltas of rx and tx)", got.TrafficUsed, want)
	}
	if got.TrafficRXBase != 3000 || got.TrafficTXBase != 1500 || got.TrafficBaseAt == 0 {
		t.Errorf("sample = %d/%d at %v, want 3000/1500 and a time", got.TrafficRXBase, got.TrafficTXBase, got.TrafficBaseAt)
	}

	// A counter that fell back is a peer that was re-created, not negative
	// traffic: the total stands and the new reading is the baseline.
	run.Stub("/usr/bin/awg show wg-test-absent dump", peerDumpLine(*client, 100, 50))
	m.accrueTraffic()
	if got, _ := m.Client("s1", client.ID); got.TrafficUsed != 3000 || got.TrafficRXBase != 100 {
		t.Errorf("after the counters reset: used = %d, base = %d, want 3000 and 100", got.TrafficUsed, got.TrafficRXBase)
	}
}

// Reaching the limit suspends the client on the pass that counted the traffic
// that reached it, and the row can say why.
func TestSuspendDueSuspendsAClientThatUsedItsQuota(t *testing.T) {
	m, run := newTestManager(t)
	client, _, err := m.AddClient("s1", api.AddClientRequest{Name: "c", TrafficLimit: 1000})
	if err != nil {
		t.Fatal(err)
	}

	run.Stub("/usr/bin/awg show wg-test-absent dump", peerDumpLine(*client, 600, 600))
	m.suspendDue(time.Now())
	if got, _ := m.Client("s1", client.ID); got.Status != "active" {
		t.Fatalf("status = %q after the first sample, want active: it is only the baseline", got.Status)
	}

	run.Stub("/usr/bin/awg show wg-test-absent dump", peerDumpLine(*client, 1200, 1200))
	m.suspendDue(time.Now())
	got, _ := m.Client("s1", client.ID)
	if got.Status != "suspended" || got.SuspendReason != "quota" || got.TrafficUsed != 1200 {
		t.Errorf("client = %+v, want suspended for quota after 1200 bytes", got)
	}
}

// Activating a client that ran out hands it a fresh allowance, so it does not
// go straight back down on the next pass.
func TestActivatingAQuotaSuspensionResetsTheCounter(t *testing.T) {
	m, run := newTestManager(t)
	client, _, err := m.AddClient("s1", api.AddClientRequest{Name: "c", TrafficLimit: 1000})
	if err != nil {
		t.Fatal(err)
	}

	run.Stub("/usr/bin/awg show wg-test-absent dump", peerDumpLine(*client, 0, 0))
	m.suspendDue(time.Now())
	run.Stub("/usr/bin/awg show wg-test-absent dump", peerDumpLine(*client, 2000, 0))
	m.suspendDue(time.Now())
	if got, _ := m.Client("s1", client.ID); got.Status != "suspended" {
		t.Fatalf("status = %q, want suspended", got.Status)
	}

	if _, err := m.ActivateClient("s1", client.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := m.Client("s1", client.ID)
	if got.Status != "active" || got.TrafficUsed != 0 || got.SuspendReason != "" {
		t.Fatalf("after activating: %+v, want active with a zeroed counter", got)
	}

	// The peer came back with its counters at zero, and the pass after that
	// must not charge the client for them again.
	run.Stub("/usr/bin/awg show wg-test-absent dump", peerDumpLine(*client, 0, 0))
	m.suspendDue(time.Now())
	if got, _ := m.Client("s1", client.ID); got.Status != "active" || got.TrafficUsed != 0 {
		t.Errorf("after the pass following activation: %+v, want active and unused", got)
	}
}

// A server whose clients carry no limit is not polled at all: the accounting
// should cost nothing on a deployment that does not use it.
func TestQuotaLeavesUnlimitedServersAlone(t *testing.T) {
	m, run := newTestManager(t)
	if _, _, err := m.AddClient("s1", api.AddClientRequest{Name: "c"}); err != nil {
		t.Fatal(err)
	}

	if m.accrueTraffic() {
		t.Error("a pass over clients without limits reported a change")
	}
	if run.Ran("/usr/bin/awg show") {
		t.Error("the interface was read although no client carries a limit")
	}
}

// Setting the quota through the editor's request, and resetting the counter,
// both reach the stored client.
func TestUpdateAndResetTheTrafficCounter(t *testing.T) {
	m, _ := newTestManager(t)
	client, _, err := m.AddClient("s1", api.AddClientRequest{Name: "c"})
	if err != nil {
		t.Fatal(err)
	}

	limit, used := uint64(5<<20), uint64(1<<20)
	if _, _, err := m.UpdateClient("s1", client.ID, api.UpdateClientRequest{TrafficLimit: &limit, TrafficUsed: &used}); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Client("s1", client.ID); got.TrafficLimit != limit || got.TrafficUsed != used {
		t.Errorf("client = %+v, want limit %d and %d used", got, limit, used)
	}

	got, msg, err := m.ResetClientTraffic("s1", client.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.TrafficUsed != 0 || got.TrafficLimit != limit || msg == "" {
		t.Errorf("after the reset: %+v (%q), want the counter only", got, msg)
	}
}

// A client created with an expiry carries it, and one created with a
// malformed expiry is refused rather than stored without one.
func TestAddClientTakesAnExpiryAndALimit(t *testing.T) {
	m, _ := newTestManager(t)
	when := time.Now().Add(time.Hour).Format(time.RFC3339)

	client, _, err := m.AddClient("s1", api.AddClientRequest{Name: "c", SuspendAt: &when, TrafficLimit: 4096})
	if err != nil {
		t.Fatal(err)
	}
	if client.SuspendAt == nil || client.TrafficLimit != 4096 {
		t.Errorf("client = %+v, want the expiry and the limit", client)
	}

	if _, _, err := m.AddClient("s1", api.AddClientRequest{Name: "d", SuspendAt: new("not-a-time")}); err == nil {
		t.Error("a malformed expiry was accepted")
	}
}

// A quota pass over two servers reads both interfaces in one call, the way the
// traffic poll does: the minute that books the traffic should not cost a
// process per server on top of the one the poll already ran.
func TestQuotaPassAsksOnceForEveryInterface(t *testing.T) {
	m, run := newTestManager(t)
	first, _, err := m.AddClient("s1", api.AddClientRequest{Name: "a", TrafficLimit: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.Servers = append(m.cfg.Servers, api.Server{
		ID: "s2", Name: "srv2", Interface: "wg-second", ConfigPath: m.cfg.Servers[0].ConfigPath,
		Subnet: "10.0.2.0/24", ServerIP: "10.0.2.1", MTU: 1280, Port: 54846,
		Clients: []api.Client{{ID: "c2", Name: "b", ClientPublicKey: "PUBSECOND", TrafficLimit: 1 << 20}},
	})

	run.Commands = nil
	run.Stub("/usr/bin/awg show all dump",
		"wg-test-absent\tPRIV1\tPUB1\t54844\toff\n"+
			"wg-test-absent\t"+first.ClientPublicKey+"\t(none)\t(none)\t10.0.1.2/32\t0\t1000\t500\toff\n"+
			"wg-second\tPRIV2\tPUB2\t54846\toff\n"+
			"wg-second\tPUBSECOND\t(none)\t(none)\t10.0.2.2/32\t0\t70\t30\toff")

	if !m.accrueTraffic() {
		t.Fatal("the first sample of both servers should have been recorded")
	}
	if len(run.Commands) != 1 {
		t.Errorf("ran %d commands, want 1: %v", len(run.Commands), run.Commands)
	}

	// Both baselines were taken from that one answer, so the second reading
	// is a difference against it.
	run.Stub("/usr/bin/awg show all dump",
		"wg-test-absent\tPRIV1\tPUB1\t54844\toff\n"+
			"wg-test-absent\t"+first.ClientPublicKey+"\t(none)\t(none)\t10.0.1.2/32\t0\t1600\t900\toff\n"+
			"wg-second\tPRIV2\tPUB2\t54846\toff\n"+
			"wg-second\tPUBSECOND\t(none)\t(none)\t10.0.2.2/32\t0\t270\t130\toff")
	m.accrueTraffic()

	if got, _ := m.Client("s1", first.ID); got.TrafficUsed != 1000 {
		t.Errorf("first client used = %d, want 1000", got.TrafficUsed)
	}
	if got, _ := m.Client("s2", "c2"); got.TrafficUsed != 300 {
		t.Errorf("second client used = %d, want 300", got.TrafficUsed)
	}
}
