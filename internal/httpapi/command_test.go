package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"amneziawg-web-ui/internal/api"
)

// A command goes through the same handlers a browser does: this is the write a
// push-mode panel makes when it has no way in.
func TestExecuteCommandRunsTheOrdinaryHandlers(t *testing.T) {
	app, m, _ := newTestAPIWith(t, nil)

	status, body, err := ExecuteCommand(app, "secret", http.MethodPost, "/api/servers/s1/clients", []byte(`{"name":"carol"}`))
	if err != nil {
		t.Fatalf("ExecuteCommand: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("POST /api/servers/s1/clients over the link: %d %s", status, body)
	}

	// The handler ran for real, so the client is in the manager.
	found := false
	for _, client := range m.Clients("s1") {
		if client.Name == "carol" {
			found = true
		}
	}
	if !found {
		t.Error("the command did not reach the manager: carol is not there")
	}

	// A read comes back as the handler answered it.
	status, body, err = ExecuteCommand(app, "secret", http.MethodGet, "/api/servers", nil)
	if err != nil {
		t.Fatalf("ExecuteCommand: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("GET /api/servers over the link: %d %s", status, body)
	}
	var servers []api.Server
	if err := json.Unmarshal(body, &servers); err != nil {
		t.Fatalf("the answer is not the server list: %v (%s)", err, body)
	}
}

// Outside the scope table a command never reaches a handler, and the refusal
// says which call it was: settings, the audit log and backup are not things a
// panel gets to touch through the channel.
func TestExecuteCommandRefusesWhatTheTokenCouldNotCall(t *testing.T) {
	app, _, _ := newTestAPIWith(t, nil)

	for _, call := range []struct{ method, path string }{
		{http.MethodGet, "/api/settings"},
		{http.MethodPost, "/api/backup"},
		{http.MethodGet, "/api/system/audit-log"},
		{http.MethodGet, "/api/version"},
	} {
		status, body, err := ExecuteCommand(app, "secret", call.method, call.path, nil)
		if err != nil {
			t.Fatalf("ExecuteCommand: %v", err)
		}
		if status != http.StatusForbidden {
			t.Errorf("%s %s: %d, want 403", call.method, call.path, status)
		}
		if !strings.Contains(string(body), "may not call") {
			t.Errorf("%s %s: refusal = %s", call.method, call.path, body)
		}
	}
}
