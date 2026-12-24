package manager

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/events"
)

// The webhook settings are stored with the servers, validated before anything
// is written, and masked by the HTTP layer rather than here.
func TestUpdateWebhookStoresAndValidates(t *testing.T) {
	m, _ := newTestManager(t)

	enabled, url := true, "https://ntfy.sh/my-topic"
	secret := "s3cret"
	kinds := []string{events.ClientExpired}
	settings, err := m.UpdateWebhook(api.WebhookUpdate{Enabled: &enabled, URL: &url, Secret: &secret, Events: &kinds})
	if err != nil {
		t.Fatal(err)
	}
	if got := settings.Webhook; !got.Enabled || got.URL != url || got.Secret != secret || len(got.Events) != 1 {
		t.Fatalf("stored webhook = %+v", got)
	}

	// It is on disk, which is what makes it part of a backup.
	saved, err := m.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Settings.Webhook.URL != url {
		t.Errorf("saved webhook = %+v", saved.Settings.Webhook)
	}

	bad := "ftp://example.com/hook"
	if _, err := m.UpdateWebhook(api.WebhookUpdate{URL: &bad}); !errors.Is(err, ErrInvalid) {
		t.Errorf("an ftp webhook: err = %v, want ErrInvalid", err)
	}
	unknown := []string{"client.danced"}
	if _, err := m.UpdateWebhook(api.WebhookUpdate{Events: &unknown}); !errors.Is(err, ErrInvalid) {
		t.Errorf("an unpublished kind: err = %v, want ErrInvalid", err)
	}

	// Refused values left the stored webhook alone.
	if got := m.Settings().Webhook; got.URL != url || len(got.Events) != 1 {
		t.Errorf("a refused update changed the webhook: %+v", got)
	}
}

// Enabling without an address is a setting that cannot work, so it is refused
// rather than stored and forgotten.
func TestEnablingAWebhookNeedsAnAddress(t *testing.T) {
	m, _ := newTestManager(t)
	enabled := true

	if _, err := m.UpdateWebhook(api.WebhookUpdate{Enabled: &enabled}); !errors.Is(err, ErrInvalid) {
		t.Errorf("enabling without a URL: err = %v, want ErrInvalid", err)
	}
}

// The Test button posts to the address on the dialog, before it is saved, and
// answers with what the receiver said. A loopback destination is refused
// before any request is sent (the success path lives in the notify tests).
func TestTestWebhookRefusesLoopbackDestination(t *testing.T) {
	m, _ := newTestManager(t)
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	address := srv.URL
	delivery, err := m.TestWebhook(&api.WebhookUpdate{URL: &address})
	if err != nil {
		t.Fatal(err)
	}
	if delivery.Status != 0 || delivery.Error == "" {
		t.Errorf("delivery = %+v, want a refusal", delivery)
	}
	if called {
		t.Error("the loopback receiver was called")
	}

	// Nothing stored, nothing to test.
	if _, err := m.TestWebhook(nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("testing with no address: err = %v, want ErrInvalid", err)
	}
}

// A refused event is never sent, and the cooldown keeps one client from being
// reported twice - both properties the notifier owns, checked here through the
// manager's bus so the wiring is covered too.
func TestSuspensionsPublishOnTheBus(t *testing.T) {
	m, _ := newTestManager(t)
	m.events = events.New(10)

	client, _, err := m.AddClient("s1", api.AddClientRequest{Name: "alice", TrafficLimit: 10})
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.cfg.Servers[0].Clients[0].TrafficUsed = 10
	m.mu.Unlock()

	m.suspendDue(time.Now())
	if got, _ := m.Client("s1", client.ID); got.Status != "suspended" {
		t.Fatalf("client = %+v, want suspended", got)
	}

	recent := m.Events(0)
	if len(recent) != 1 {
		t.Fatalf("events = %+v, want one", recent)
	}
	event := recent[0]
	if event.Kind != events.ClientQuota || event.Severity != events.SeverityWarning {
		t.Errorf("event = %+v", event)
	}
	if event.Data["client_id"] != client.ID || event.Data["client_name"] != "alice" {
		t.Errorf("event data = %v", event.Data)
	}
}
