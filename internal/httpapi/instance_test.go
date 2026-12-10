package httpapi

import (
	"net/http"
	"slices"
	"testing"
)

// The token's scope is a table, and this is what it says: the calls a central
// panel makes to run a fleet, and none of the installation's own controls.
func TestControllerAllowedCoversTheTunnelAndNothingOfTheInstallation(t *testing.T) {
	allowed := []struct{ method, path string }{
		{http.MethodGet, "/api/instance"},
		{http.MethodGet, "/api/servers"},
		{http.MethodPost, "/api/servers"},
		{http.MethodPost, "/api/servers/import"},
		{http.MethodPut, "/api/servers/s1"},
		{http.MethodDelete, "/api/servers/s1"},
		{http.MethodPost, "/api/servers/s1/start"},
		{http.MethodPost, "/api/servers/s1/stop"},
		{http.MethodGet, "/api/servers/s1/info"},
		{http.MethodGet, "/api/servers/s1/config"},
		{http.MethodGet, "/api/clients"},
		{http.MethodPost, "/api/servers/s1/clients"},
		{http.MethodPut, "/api/servers/s1/clients/c1"},
		{http.MethodDelete, "/api/servers/s1/clients/c1"},
		{http.MethodPut, "/api/servers/s1/clients/c1/allowed-ips"},
		{http.MethodPut, "/api/servers/s1/clients/c1/suspend-time"},
		{http.MethodGet, "/api/servers/s1/clients/c1/link"},
		{http.MethodPost, "/api/servers/s1/clients/c1/suspend"},
		{http.MethodPost, "/api/servers/s1/clients/c1/reset-traffic"},
		{http.MethodGet, "/api/traffic"},
		{http.MethodGet, "/api/system/status"},
		{http.MethodGet, "/api/system/diagnostics"},
		// Fiber ignores a trailing slash when it matches a route, and so
		// does this table.
		{http.MethodGet, "/api/servers/"},
	}
	for _, call := range allowed {
		if !ControllerAllowed(call.method, call.path) {
			t.Errorf("%s %s is outside the token's scope", call.method, call.path)
		}
	}

	refused := []struct{ method, path string }{
		// The installation's own controls: settings, the security log, the
		// archive of every key.
		{http.MethodGet, "/api/settings"},
		{http.MethodPut, "/api/settings"},
		{http.MethodPost, "/api/settings/webhook/test"},
		{http.MethodPost, "/api/backup"},
		{http.MethodPost, "/api/backup/restore"},
		{http.MethodGet, "/api/system/audit-log"},
		{http.MethodPost, "/api/system/refresh-ip"},
		{http.MethodGet, "/api/version"},
		{http.MethodGet, "/api/default-i-settings"},
		{http.MethodGet, "/api/obfuscation-params"},
		// The same route with a method it does not take is a different call.
		{http.MethodDelete, "/api/servers/s1/start"},
		{http.MethodGet, "/api/servers/s1/start"},
		// A path that only looks like one in the table.
		{http.MethodGet, "/api/instance/extra"},
		{http.MethodGet, "/api/servers/s1/config/extra"},
		// The panel itself is not an API the token may drive.
		{http.MethodGet, "/login"},
	}
	for _, call := range refused {
		if ControllerAllowed(call.method, call.path) {
			t.Errorf("%s %s is inside the token's scope", call.method, call.path)
		}
	}
}

// The scope names are what the instance document reports, so they are part of
// the contract: listed once each, in the table's order.
func TestControllerScopesAreListedOnceEach(t *testing.T) {
	got := ControllerScopes()
	want := []string{"instance", "servers", "clients", "traffic", "diagnostics"}
	if !slices.Equal(got, want) {
		t.Errorf("ControllerScopes() = %v, want %v", got, want)
	}
}
