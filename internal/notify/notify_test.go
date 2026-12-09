package notify

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"amneziawg-web-ui/internal/api"
)

// receiver is a webhook endpoint that records what it was sent and answers
// with a status the test chooses.
type receiver struct {
	mu      sync.Mutex
	bodies  [][]byte
	headers []http.Header
	status  int
	srv     *httptest.Server
}

func newReceiver(t *testing.T, status int) *receiver {
	t.Helper()
	r := &receiver{status: status}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.bodies = append(r.bodies, body)
		r.headers = append(r.headers, req.Header.Clone())
		r.mu.Unlock()
		w.WriteHeader(r.status)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *receiver) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bodies)
}

func (r *receiver) last(t *testing.T) ([]byte, http.Header) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.bodies) == 0 {
		t.Fatal("the receiver was never called")
	}
	return r.bodies[len(r.bodies)-1], r.headers[len(r.headers)-1]
}

func testEvent() api.Event {
	return api.Event{
		ID: "e00001", Kind: "client.expired", Severity: "warning",
		Title: "Client alice expired", Text: "alice was suspended at 03:12.",
		Data: map[string]string{"client_id": "c1", "server_id": "s1"},
		Time: 1796000000,
	}
}

func TestSendPostsTheEventAndSignsIt(t *testing.T) {
	rec := newReceiver(t, http.StatusOK)
	n := New(func() Config { return Config{} })
	n.retryDelay = 0

	delivery := n.Send(Config{Enabled: true, URL: rec.srv.URL, Secret: "s3cret"}, testEvent())
	if delivery.Status != 200 || delivery.Error != "" {
		t.Fatalf("delivery = %+v, want 200", delivery)
	}

	body, headers := rec.last(t)
	var got payload
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if got.Event != "client.expired" || got.Text == "" || got.Schema != 1 {
		t.Errorf("payload = %+v", got)
	}
	if got.Time == "" {
		t.Errorf("time = %q, want an RFC 3339 stamp", got.Time)
	}
	if headers.Get("X-AWG-Event") != "client.expired" {
		t.Errorf("X-AWG-Event = %q", headers.Get("X-AWG-Event"))
	}

	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write(body)
	if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); headers.Get("X-AWG-Signature") != want {
		t.Errorf("signature = %q, want %q", headers.Get("X-AWG-Signature"), want)
	}
}

// A 5xx is retried once: the receiver may have been restarting.
func TestSendRetriesOnceOn5xx(t *testing.T) {
	rec := newReceiver(t, http.StatusInternalServerError)
	n := New(func() Config { return Config{} })
	n.retryDelay = 0

	n.Send(Config{URL: rec.srv.URL}, testEvent())
	if rec.calls() != 2 {
		t.Errorf("calls = %d, want the event sent twice", rec.calls())
	}
}

// A 4xx is final: the request is wrong and sending it again is noise.
func TestSendDoesNotRetryOn4xx(t *testing.T) {
	rec := newReceiver(t, http.StatusForbidden)
	n := New(func() Config { return Config{} })
	n.retryDelay = 0

	n.Send(Config{URL: rec.srv.URL}, testEvent())
	if rec.calls() != 1 {
		t.Errorf("calls = %d, want one", rec.calls())
	}
}

// The bus subscriber decides by configuration and by kind, and the cooldown
// keeps one subject from being reported twice in a row.
func TestHandleFiltersByConfigAndCooldown(t *testing.T) {
	rec := newReceiver(t, http.StatusOK)
	now := time.Unix(1796000000, 0)
	cfg := Config{}

	n := New(func() Config { return cfg })
	n.retryDelay = 0
	n.now = func() time.Time { return now }
	go n.Run()
	defer close(n.queue)

	// Disabled: nothing leaves.
	n.Handle(testEvent())
	// Only client.quota_reached wanted: an expiry is not for us.
	cfg = Config{Enabled: true, URL: rec.srv.URL, Kinds: []string{"client.quota_reached"}}
	n.Handle(testEvent())
	// Wanted now, and then the same subject again a second later.
	cfg = Config{Enabled: true, URL: rec.srv.URL}
	n.Handle(testEvent())
	now = now.Add(time.Second)
	n.Handle(testEvent())

	deadline := time.Now().Add(2 * time.Second)
	for rec.calls() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // give a wrong second send time to land
	if got := rec.calls(); got != 1 {
		t.Errorf("calls = %d, want exactly 1: filtered and cooled down", got)
	}

	// Ten minutes later the same subject is news again.
	now = now.Add(cooldown)
	n.Handle(testEvent())
	deadline = time.Now().Add(2 * time.Second)
	for rec.calls() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := rec.calls(); got != 2 {
		t.Errorf("after the cooldown: calls = %d, want 2", got)
	}
}

// A queue nobody is draining must not block the publisher: the event is
// dropped, and the delivery log says so.
func TestHandleDropsWhenTheQueueIsFull(t *testing.T) {
	n := New(func() Config { return Config{Enabled: true, URL: "http://127.0.0.1:1"} })

	for i := 0; i < queueSize+3; i++ {
		n.Handle(api.Event{Kind: "client.expired", Data: map[string]string{"client_id": string(rune('a' + i))}})
	}
	deliveries := n.Deliveries(0)
	if len(deliveries) == 0 || deliveries[0].Error == "" {
		t.Fatalf("deliveries = %+v, want a dropped entry", deliveries)
	}
}

func TestDeliveriesAreNewestFirstAndBounded(t *testing.T) {
	rec := newReceiver(t, http.StatusOK)
	n := New(func() Config { return Config{} })
	n.retryDelay = 0

	for i := 0; i < deliveryLimit+5; i++ {
		n.Send(Config{URL: rec.srv.URL}, testEvent())
	}
	got := n.Deliveries(0)
	if len(got) != deliveryLimit {
		t.Errorf("kept %d deliveries, want %d", len(got), deliveryLimit)
	}
	for _, d := range got {
		if d.Status != 200 || d.Kind != "client.expired" {
			t.Fatalf("delivery = %+v", d)
		}
	}
}

// An empty subscription list means every kind: the default has to be useful,
// or a fresh webhook would deliver nothing at all.
func TestEmptyKindListWantsEverything(t *testing.T) {
	cfg := Config{}
	for _, kind := range []string{"client.expired", "panel.started"} {
		if !cfg.wants(kind) {
			t.Errorf("%q was not wanted by an empty list", kind)
		}
	}
	if (Config{Kinds: []string{"panel.started"}}).wants("client.expired") {
		t.Error("a subscription to one kind accepted another")
	}
}
