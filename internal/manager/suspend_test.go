package manager

import (
	"testing"
	"time"

	"amneziawg-web-ui/internal/api"
)

// The suspender suspends exactly the active clients whose time has passed.
func TestSuspendDueSuspendsOnlyOverdueActiveClients(t *testing.T) {
	m, _ := newTestManager(t)
	past := float64(time.Now().Add(-time.Minute).Unix())
	future := float64(time.Now().Add(time.Hour).Unix())

	overdue, _, _ := m.AddClient("s1", api.AddClientRequest{Name: "overdue"})
	later, _, _ := m.AddClient("s1", api.AddClientRequest{Name: "later"})
	already, _, _ := m.AddClient("s1", api.AddClientRequest{Name: "already"})
	for _, c := range []struct {
		id string
		at *float64
	}{{overdue.ID, &past}, {later.ID, &future}, {already.ID, &past}} {
		if _, _, err := m.UpdateClientSuspendTime("s1", c.id, c.at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.SuspendClient("s1", already.ID); err != nil {
		t.Fatal(err)
	}

	m.suspendDue(time.Now())

	want := map[string]string{overdue.ID: "suspended", later.ID: "active", already.ID: "suspended"}
	for _, c := range m.Clients("s1") {
		if c.Status != want[c.ID] {
			t.Errorf("client %s: status = %q, want %q", c.Name, c.Status, want[c.ID])
		}
	}
}

// A scheduled time fires once: it is cleared when it suspends the client, so
// switching the client back on by hand is not undone on the next tick.
func TestSuspendDueFiresOnce(t *testing.T) {
	m, _ := newTestManager(t)
	past := float64(time.Now().Add(-time.Minute).Unix())

	client, _, _ := m.AddClient("s1", api.AddClientRequest{Name: "c"})
	if _, _, err := m.UpdateClientSuspendTime("s1", client.ID, &past); err != nil {
		t.Fatal(err)
	}

	m.suspendDue(time.Now())
	c := m.Clients("s1")[0]
	if c.Status != "suspended" || c.SuspendAt != nil {
		t.Fatalf("after the time: status = %q, suspend_at = %v, want suspended and cleared", c.Status, c.SuspendAt)
	}

	if _, err := m.ActivateClient("s1", client.ID); err != nil {
		t.Fatal(err)
	}
	m.suspendDue(time.Now())
	if c := m.Clients("s1")[0]; c.Status != "active" {
		t.Errorf("after activating by hand: status = %q, want active", c.Status)
	}
}

// A client written by a release that had no status field is active, so a
// scheduled suspension it already carries still fires; the migration fills the
// field in at load, and this covers a config the schema has already stamped
// but somebody edited by hand.
func TestSuspendDueTreatsAMissingStatusAsActive(t *testing.T) {
	m, _ := newTestManager(t)
	past := float64(time.Now().Add(-time.Minute).Unix())

	client, _, err := m.AddClient("s1", api.AddClientRequest{Name: "old"})
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.cfg.Servers[0].Clients[0].Status = ""
	m.mu.Unlock()

	if _, _, err := m.UpdateClientSuspendTime("s1", client.ID, &past); err != nil {
		t.Fatal(err)
	}
	m.suspendDue(time.Now())

	if got, _ := m.Client("s1", client.ID); got.Status != "suspended" {
		t.Errorf("status = %q, want the overdue client suspended", got.Status)
	}
}

// An expiry that fires is recorded as the reason, and so is a suspension the
// operator asked for: the row says why the client went down, not just that it
// did.
func TestSuspensionsRecordTheirReason(t *testing.T) {
	m, _ := newTestManager(t)
	past := float64(time.Now().Add(-time.Minute).Unix())

	expired, _, err := m.AddClient("s1", api.AddClientRequest{Name: "expired"})
	if err != nil {
		t.Fatal(err)
	}
	manual, _, err := m.AddClient("s1", api.AddClientRequest{Name: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.UpdateClientSuspendTime("s1", expired.ID, &past); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SuspendClient("s1", manual.ID); err != nil {
		t.Fatal(err)
	}

	m.suspendDue(time.Now())

	if got, _ := m.Client("s1", expired.ID); got.Status != "suspended" || got.SuspendReason != "expiry" || got.SuspendAt != nil {
		t.Errorf("expired client = %+v, want suspended for expiry with the time cleared", got)
	}
	if got, _ := m.Client("s1", manual.ID); got.SuspendReason != "manual" {
		t.Errorf("manually suspended client = %+v, want the reason recorded", got)
	}
}
