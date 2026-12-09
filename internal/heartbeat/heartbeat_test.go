package heartbeat

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"amneziawg-web-ui/internal/config"
	"amneziawg-web-ui/web-ui/api"
)

const testToken = "0f6a2c1d4e8b7a90c3d5e2f1a4b6c8d0"

func testDocument() api.InstanceInfo {
	return api.InstanceInfo{
		InstanceID:    "6f1c44a2-0000-4000-8000-000000000000",
		APIVersion:    api.ControllerAPIVersion,
		TotalServers:  2,
		TotalClients:  7,
		UptimeSeconds: 90,
		Timestamp:     1234,
	}
}

// testConfig is a push-mode installation: the switch, the panel's URL and the
// token it issued. Pull mode is a different switch, so nothing here publishes.
func testConfig(url string) config.Controller {
	return config.Controller{Push: true, Token: testToken, URL: url, Interval: time.Minute}
}

// One beat is one POST: the instance document as JSON, to the receiver's own
// endpoint, with the shared token in the Authorization header so a receiver can
// tell a beat from a stranger.
func TestBeatPostsTheDocument(t *testing.T) {
	var method, path, authorization, contentType string
	var document api.InstanceInfo

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		authorization = r.Header.Get("Authorization")
		contentType = r.Header.Get("Content-Type")
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &document); err != nil {
			t.Errorf("the beat is not JSON: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	sender := New(testConfig(server.URL+"/instances/heartbeat"), testDocument)
	if sender == nil {
		t.Fatal("New returned nil for a configured sender")
	}
	sender.beat()

	if method != http.MethodPost {
		t.Errorf("method = %s, want POST", method)
	}
	if path != "/instances/heartbeat" {
		t.Errorf("path = %s, want the receiver's own endpoint", path)
	}
	if contentType != "application/json" {
		t.Errorf("Content-Type = %q", contentType)
	}
	if want := "Bearer " + testToken; authorization != want {
		t.Errorf("Authorization = %q, want %q", authorization, want)
	}
	if document.InstanceID != "6f1c44a2-0000-4000-8000-000000000000" ||
		document.TotalServers != 2 || document.TotalClients != 7 || document.Timestamp != 1234 {
		t.Errorf("the beat carried %+v", document)
	}
}

// A receiver that refuses, or one that is not there at all, costs a log line
// and nothing else: the next beat is the retry and the panel keeps running.
func TestBeatSurvivesARefusingOrMissingReceiver(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not today", http.StatusForbidden)
	}))
	New(testConfig(refusing.URL), testDocument).beat()
	refusing.Close()

	gone := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	address := gone.URL
	gone.Close()
	New(testConfig(address), testDocument).beat()
}

// New is nil - and Run a no-op - exactly when there is no panel to register
// with: the push switch off, or no URL. The interval is a separate setting.
func TestNewIsNilWhenHeartbeatsAreOff(t *testing.T) {
	cases := map[string]config.Controller{
		"push off":       {Token: testToken, URL: "https://panel.example.com/beat", Interval: time.Minute},
		"no URL":         {Push: true, Token: testToken, Interval: time.Minute},
		"nothing at all": {},
	}
	for name, cfg := range cases {
		if New(cfg, testDocument) != nil {
			t.Errorf("%s: New returned a sender", name)
		}
	}

	var stopped *Sender
	stopped.Run()

	// The switch is the registration, so a sender exists even with the
	// recurring reports paused.
	paused := testConfig("https://panel.example.com/beat")
	paused.Interval = 0
	if New(paused, testDocument) == nil {
		t.Error("New returned nil for push mode with the interval at 0: registration still happens")
	}
}

// With the interval at 0 the sender registers once and stops: the switch and
// the cadence are separate settings, and 0 silences the repeat, not the
// introduction.
func TestRunRegistersOnceWithTheReportsPaused(t *testing.T) {
	var beats int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&beats, 1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	cfg := testConfig(server.URL)
	cfg.Interval = 0
	sender := New(cfg, testDocument)
	if sender == nil {
		t.Fatal("New returned nil for push mode with the interval at 0")
	}

	done := make(chan struct{})
	go func() {
		sender.Run()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run kept running with the interval at 0")
	}

	if got := atomic.LoadInt32(&beats); got != 1 {
		t.Errorf("beats = %d, want exactly the one that registers", got)
	}
}
