package main

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// portOf is the port an httptest server listens on, as the string the
// environment carries.
func portOf(t *testing.T, serverURL string) string {
	t.Helper()

	_, port, err := net.SplitHostPort(strings.TrimPrefix(strings.TrimPrefix(serverURL, "https://"), "http://"))
	if err != nil {
		t.Fatalf("split %q: %v", serverURL, err)
	}

	return port
}

// The health check asks the panel's own /status, and what it prints is what the
// endpoint answered.
func TestHealthcheckAsksThePanel(t *testing.T) {
	var asked string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		w.Write([]byte("Container Uptime: 0d 0h 0m 1s"))
	}))
	defer server.Close()

	t.Setenv("WEB_UI_PORT", portOf(t, server.URL))
	t.Setenv("WEB_UI_TLS_MODE", "")

	var out bytes.Buffer
	if err := healthcheck(&out); err != nil {
		t.Fatalf("healthcheck: %v", err)
	}
	if asked != "/status" {
		t.Errorf("the check asked for %q, want /status", asked)
	}
	if !strings.Contains(out.String(), "Container Uptime") {
		t.Errorf("the check printed %q", out.String())
	}
}

// With TLS on, the check speaks TLS. The certificate is not verified - it is a
// self-signed one here and a public one in production, and either way the
// connection is to loopback - so this passes against httptest's own pair.
func TestHealthcheckSpeaksTLSWhenTLSIsOn(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("up"))
	}))
	defer server.Close()

	t.Setenv("WEB_UI_PORT", portOf(t, server.URL))
	t.Setenv("WEB_UI_TLS_MODE", "cert")

	if err := healthcheck(io.Discard); err != nil {
		t.Fatalf("healthcheck over TLS: %v", err)
	}
}

func TestHealthcheckFailsWhenThePanelIsUnhealthy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	defer server.Close()

	t.Setenv("WEB_UI_PORT", portOf(t, server.URL))
	t.Setenv("WEB_UI_TLS_MODE", "")

	if err := healthcheck(io.Discard); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("healthcheck = %v, want an error naming the status", err)
	}
}

func TestHealthcheckRejectsABadPort(t *testing.T) {
	t.Setenv("WEB_UI_PORT", "not-a-port")

	if err := healthcheck(io.Discard); err == nil || !strings.Contains(err.Error(), "WEB_UI_PORT") {
		t.Errorf("healthcheck = %v, want an error naming WEB_UI_PORT", err)
	}
}
