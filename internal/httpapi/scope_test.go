package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/accounts"
	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/auth"
)

// scopedResponse runs one handler with a principal attached the way the guard
// attaches it, and decodes the JSON answer.
func scopedResponse[T any](t *testing.T, principal accounts.Principal, handler func(fiber.Ctx) any) T {
	t.Helper()
	app := fiber.New()
	app.Get("/test", func(c fiber.Ctx) error {
		c.Locals(auth.PrincipalLocalKey, principal)
		return c.JSON(handler(c))
	})
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/test", nil))
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decoding %s: %v", data, err)
	}
	return out
}

func TestFilterTrafficKeepsOnlyScopedServers(t *testing.T) {
	snapshot := api.TrafficSnapshot{
		Timestamp: 10,
		ClientTraffic: map[string]map[string]api.ClientTraffic{
			"s1": {"c1": {Online: true}},
			"s2": {"c2": {Online: true}},
		},
		ServerTraffic: map[string]api.InterfaceTraffic{
			"s1": {RX: "1 B", TX: "2 B"},
			"s2": {RX: "3 B", TX: "4 B"},
		},
	}
	scoped := scopedResponse[api.TrafficSnapshot](t, accounts.Principal{ServerIDs: []string{"s1"}}, func(c fiber.Ctx) any {
		return filterTraffic(c, snapshot)
	})
	if len(scoped.ClientTraffic) != 1 || scoped.ClientTraffic["s1"] == nil || scoped.ClientTraffic["s2"] != nil {
		t.Errorf("scoped client traffic = %+v, want only s1", scoped.ClientTraffic)
	}
	if len(scoped.ServerTraffic) != 1 || scoped.ServerTraffic["s2"].RX != "" {
		t.Errorf("scoped server traffic = %+v, want only s1", scoped.ServerTraffic)
	}
	if scoped.Timestamp != snapshot.Timestamp {
		t.Errorf("timestamp = %v, want %v", scoped.Timestamp, snapshot.Timestamp)
	}
	// The input maps are shared with the manager's cache: filtering must not
	// delete another server's entry out of the snapshot it was handed.
	if len(snapshot.ServerTraffic) != 2 || len(snapshot.ClientTraffic) != 2 {
		t.Error("filterTraffic mutated the snapshot maps")
	}

	// No server scope (and no principal at all, as in handler unit tests)
	// leaves the snapshot whole.
	all := scopedResponse[api.TrafficSnapshot](t, accounts.Principal{}, func(c fiber.Ctx) any {
		return filterTraffic(c, snapshot)
	})
	if len(all.ServerTraffic) != 2 || len(all.ClientTraffic) != 2 {
		t.Errorf("unrestricted traffic = %+v, want both servers", all)
	}
}

func TestFilterClientsKeepsOnlyScopedServers(t *testing.T) {
	clients := []api.Client{
		{ID: "c1", ServerID: "s1"},
		{ID: "c2", ServerID: "s2"},
		{ID: "c3", ServerID: "s1"},
	}
	scoped := scopedResponse[[]api.Client](t, accounts.Principal{ServerIDs: []string{"s1"}}, func(c fiber.Ctx) any {
		return filterClients(c, clients)
	})
	if len(scoped) != 2 || scoped[0].ID != "c1" || scoped[1].ID != "c3" {
		t.Errorf("scoped clients = %+v, want c1 and c3", scoped)
	}
	if len(clients) != 3 {
		t.Error("filterClients mutated the caller's slice")
	}
}

func TestFilterDiagnosticsDropsOtherServersAndGlobalSummaries(t *testing.T) {
	report := api.Diagnostics{
		Servers: []api.DiagnosticServer{{ID: "s1", Name: "one"}, {ID: "s2", Name: "two"}},
		Events: []api.Event{
			{Title: "s1 event", Data: map[string]string{"server_id": "s1"}},
			{Title: "s2 event", Data: map[string]string{"server_id": "s2"}},
			{Title: "global event"},
		},
		Checks: []api.DiagnosticCheck{
			{ID: "servers"}, {ID: "dns"}, {ID: "endpoint"}, {ID: "disk"}, {ID: "tools"},
		},
		Deliveries: []api.Delivery{{Kind: "client.expired", Status: 200}},
	}
	scoped := scopedResponse[api.Diagnostics](t, accounts.Principal{ServerIDs: []string{"s1"}}, func(c fiber.Ctx) any {
		return filterDiagnostics(c, report)
	})
	if len(scoped.Servers) != 1 || scoped.Servers[0].ID != "s1" {
		t.Errorf("scoped diagnostics servers = %+v, want only s1", scoped.Servers)
	}
	if len(scoped.Events) != 1 || scoped.Events[0].Title != "s1 event" {
		t.Errorf("scoped diagnostics events = %+v, want only the s1 event", scoped.Events)
	}
	if len(scoped.Checks) != 2 || scoped.Checks[0].ID != "disk" || scoped.Checks[1].ID != "tools" {
		t.Errorf("scoped diagnostics checks = %+v, want disk and tools only", scoped.Checks)
	}
	if len(scoped.Deliveries) != 1 {
		t.Errorf("scoped diagnostics deliveries = %+v, want the delivery log kept", scoped.Deliveries)
	}
	if len(report.Servers) != 2 || len(report.Events) != 3 || len(report.Checks) != 5 {
		t.Error("filterDiagnostics mutated the report it was handed")
	}
}
