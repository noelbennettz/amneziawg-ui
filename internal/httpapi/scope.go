package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/auth"
)

// Read-side server scope. The authorization middleware refuses a scoped
// account on another server's named routes; these helpers do the other half:
// list, traffic and diagnostics answers carry only the servers in scope.

// scopeSet returns the server IDs an account is restricted to. The bool is
// false for the built-in administrator, an unrestricted account, and unit
// tests that call the handlers without the guard.
func scopeSet(c fiber.Ctx) (map[string]bool, bool) {
	principal, ok := auth.Principal(c)
	if !ok || principal.AllServers() {
		return nil, false
	}
	set := make(map[string]bool, len(principal.ServerIDs))
	for _, id := range principal.ServerIDs {
		set[id] = true
	}
	return set, true
}

func filterServers(c fiber.Ctx, servers []api.Server) []api.Server {
	scope, restricted := scopeSet(c)
	if !restricted {
		return servers
	}
	out := make([]api.Server, 0, len(servers))
	for _, server := range servers {
		if scope[server.ID] {
			out = append(out, server)
		}
	}
	return out
}

func filterClients(c fiber.Ctx, clients []api.Client) []api.Client {
	scope, restricted := scopeSet(c)
	if !restricted {
		return clients
	}
	out := make([]api.Client, 0, len(clients))
	for _, client := range clients {
		if scope[client.ServerID] {
			out = append(out, client)
		}
	}
	return out
}

func filterTraffic(c fiber.Ctx, snapshot api.TrafficSnapshot) api.TrafficSnapshot {
	scope, restricted := scopeSet(c)
	if !restricted {
		return snapshot
	}
	clientTraffic := make(map[string]map[string]api.ClientTraffic, len(snapshot.ClientTraffic))
	for id, perClient := range snapshot.ClientTraffic {
		if scope[id] {
			clientTraffic[id] = perClient
		}
	}
	serverTraffic := make(map[string]api.InterfaceTraffic, len(snapshot.ServerTraffic))
	for id, traffic := range snapshot.ServerTraffic {
		if scope[id] {
			serverTraffic[id] = traffic
		}
	}
	snapshot.ClientTraffic = clientTraffic
	snapshot.ServerTraffic = serverTraffic
	return snapshot
}

// filterDiagnostics keeps the checks and data that describe the servers this
// account may see. Installation-wide summaries and the two checks that name
// servers outside the scope are dropped rather than filtered by text.
func filterDiagnostics(c fiber.Ctx, report api.Diagnostics) api.Diagnostics {
	scope, restricted := scopeSet(c)
	if !restricted {
		return report
	}
	servers := make([]api.DiagnosticServer, 0, len(report.Servers))
	for _, server := range report.Servers {
		if scope[server.ID] {
			servers = append(servers, server)
		}
	}
	report.Servers = servers

	// Only events about a server in scope: installation-wide events can
	// carry counts or addresses of servers this account may not see.
	events := make([]api.Event, 0, len(report.Events))
	for _, event := range report.Events {
		if id := event.Data["server_id"]; id != "" && scope[id] {
			events = append(events, event)
		}
	}
	report.Events = events

	checks := make([]api.DiagnosticCheck, 0, len(report.Checks))
	for _, check := range report.Checks {
		switch check.ID {
		case "servers", "dns", "endpoint":
			// These three aggregate server names across the installation.
			continue
		}
		checks = append(checks, check)
	}
	report.Checks = checks
	return report
}

// scopedStatus trims the installation counts to the account's server scope.
func (h *Handlers) scopedStatus(c fiber.Ctx, status api.SystemStatus) api.SystemStatus {
	scope, restricted := scopeSet(c)
	if !restricted {
		return status
	}
	servers, clients, active := 0, 0, 0
	for _, server := range h.mgr.Servers() {
		if !scope[server.ID] {
			continue
		}
		servers++
		clients += len(server.Clients)
		if server.Status == "running" {
			active++
		}
	}
	status.TotalServers = servers
	status.TotalClients = clients
	status.ActiveServers = active
	return status
}
