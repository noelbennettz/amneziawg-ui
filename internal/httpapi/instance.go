package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/manager"
	"amneziawg-web-ui/internal/version"
)

// controllerRoute is one thing a controller token may call: the method, the
// route as fiber spells it, and the name of the area it belongs to. The names
// are what the instance document reports, so a controller can plan before it
// calls anything.
//
// The table is the whole of the token's scope, and it is kept by hand next to
// RegisterRoutes on purpose: a route added tomorrow is closed to the token
// until somebody deliberately opens it here. A controller token is a second
// administrator for the tunnels, not for the installation - the panel's own
// settings, its audit log and backup/restore are not on this list, and no route
// that carries them ever should be without a decision recorded in DOCS.md.
var controllerRoutes = []struct {
	method  string
	pattern string
	scope   string
}{
	{http.MethodGet, "/api/instance", "instance"},

	{http.MethodGet, "/api/servers", "servers"},
	{http.MethodPost, "/api/servers", "servers"},
	{http.MethodPost, "/api/servers/import", "servers"},
	{http.MethodPut, "/api/servers/:id", "servers"},
	{http.MethodDelete, "/api/servers/:id", "servers"},
	{http.MethodPost, "/api/servers/:id/start", "servers"},
	{http.MethodPost, "/api/servers/:id/stop", "servers"},
	{http.MethodGet, "/api/servers/:id/info", "servers"},
	{http.MethodGet, "/api/servers/:id/config", "servers"},
	{http.MethodGet, "/api/servers/:id/config/download", "servers"},

	{http.MethodGet, "/api/clients", "clients"},
	{http.MethodGet, "/api/servers/:id/clients", "clients"},
	{http.MethodPost, "/api/servers/:id/clients", "clients"},
	{http.MethodPut, "/api/servers/:id/clients/:clientId", "clients"},
	{http.MethodDelete, "/api/servers/:id/clients/:clientId", "clients"},
	{http.MethodPut, "/api/servers/:id/clients/:clientId/allowed-ips", "clients"},
	{http.MethodPut, "/api/servers/:id/clients/:clientId/i-settings", "clients"},
	{http.MethodGet, "/api/servers/:id/clients/:clientId/config", "clients"},
	{http.MethodGet, "/api/servers/:id/clients/:clientId/config-both", "clients"},
	{http.MethodGet, "/api/servers/:id/clients/:clientId/link", "clients"},
	{http.MethodPost, "/api/servers/:id/clients/:clientId/suspend", "clients"},
	{http.MethodPost, "/api/servers/:id/clients/:clientId/activate", "clients"},
	{http.MethodPost, "/api/servers/:id/clients/:clientId/reset-traffic", "clients"},
	{http.MethodPut, "/api/servers/:id/clients/:clientId/suspend-time", "clients"},

	{http.MethodGet, "/api/traffic", "traffic"},

	{http.MethodGet, "/api/system/status", "diagnostics"},
	{http.MethodGet, "/api/system/diagnostics", "diagnostics"},
}

// ControllerAllowed reports whether a controller token may make this request.
// main hands it to the guard, which is where the token is checked; the answer
// here is scope only, never identity.
func ControllerAllowed(method, path string) bool {
	for _, route := range controllerRoutes {
		if route.method == method && routePatternMatches(route.pattern, path) {
			return true
		}
	}
	return false
}

// ControllerScopes names the areas a controller token may use, in the order the
// table lists them and without repeats.
func ControllerScopes() []string {
	seen := make(map[string]bool, len(controllerRoutes))
	scopes := make([]string, 0, len(controllerRoutes))
	for _, route := range controllerRoutes {
		if seen[route.scope] {
			continue
		}
		seen[route.scope] = true
		scopes = append(scopes, route.scope)
	}
	return scopes
}

// routePatternMatches compares a fiber route with a request path segment by
// segment, treating ":name" as one segment. A trailing slash is ignored, which
// is what fiber does when it matches the route itself.
func routePatternMatches(pattern, path string) bool {
	want := strings.Split(strings.Trim(pattern, "/"), "/")
	got := strings.Split(strings.Trim(path, "/"), "/")
	if len(want) != len(got) {
		return false
	}
	for i := range want {
		if strings.HasPrefix(want[i], ":") {
			continue
		}
		if want[i] != got[i] {
			return false
		}
	}
	return true
}

// InstanceDocument is what GET /api/instance answers: this installation's
// identity, the build, the counts, and what a controller may do with it. It is
// composed in one place so that the answer and the beat cannot drift apart.
func InstanceDocument(m *manager.Manager) api.InstanceInfo {
	return instanceDocument(m, false)
}

// InstanceBeat is what a heartbeat carries: the same document, plus the
// inventory. The inventory rides only on the beat because it is only needed by
// a panel that cannot call in - pull mode reads /api/servers instead, and the
// answer to a call should not carry a list the caller can ask for.
func InstanceBeat(m *manager.Manager) api.InstanceInfo {
	return instanceDocument(m, true)
}

// instanceDocument composes both: one composer, so a field added to the
// document is in the answer and in the beat, and the two can never disagree
// about what this installation is.
func instanceDocument(m *manager.Manager, withInventory bool) api.InstanceInfo {
	status := m.SystemStatus()
	build := version.Current()
	controller := m.Controller()

	document := api.InstanceInfo{
		InstanceID:    status.InstanceID,
		APIVersion:    api.ControllerAPIVersion,
		Version:       build.Version,
		Commit:        build.Commit,
		TotalServers:  status.TotalServers,
		TotalClients:  status.TotalClients,
		ActiveServers: status.ActiveServers,
		UptimeSeconds: status.UptimeSeconds,
		Timestamp:     float64(time.Now().Unix()),
		Capabilities:  append([]string(nil), controllerCapabilities...),
		Controller: api.InstanceController{
			Enabled: controller.Publishes(),
			Mode:    controller.Mode(),
			// The token is an inbound credential only where the routes
			// are open; in push mode it is sent and nothing accepts it.
			TokenAuth: controller.Publishes() && controller.Token != "",
			Heartbeat: controller.Pushes(),
			// A push-mode installation takes work back with the beat and
			// runs it against its own API, so a panel that cannot call in
			// can still change things - which is the whole reason the
			// channel exists.
			RPC:    controller.Pushes(),
			Scopes: ControllerScopes(),
		},
	}
	if withInventory {
		document.Inventory = instanceInventory(m)
	}
	return document
}

// instanceInventory is the server and client list projected into the beat's
// shape. It goes through api.Inventory* rather than marshalling api.Server, so
// there is nowhere to put a private key: the omission is the type, not a
// cleanup step somebody has to remember.
func instanceInventory(m *manager.Manager) *api.InstanceInventory {
	servers := m.Servers()
	inventory := &api.InstanceInventory{Servers: make([]api.InventoryServer, 0, len(servers))}

	for _, server := range servers {
		entry := api.InventoryServer{
			ID:           server.ID,
			Name:         server.Name,
			Protocol:     server.Protocol,
			Status:       server.Status,
			PublicIP:     server.PublicIP,
			Endpoint:     server.Endpoint,
			Port:         server.Port,
			Subnet:       server.Subnet,
			ClientsCount: len(server.Clients),
			Clients:      make([]api.InventoryClient, 0, len(server.Clients)),
		}
		for _, client := range server.Clients {
			entry.Clients = append(entry.Clients, api.InventoryClient{
				ID:            client.ID,
				Name:          client.Name,
				Status:        client.Status,
				ClientIP:      client.ClientIP,
				AllowedIPs:    client.AllowedIPs,
				CreatedAt:     client.CreatedAt,
				TrafficUsed:   client.TrafficUsed,
				TrafficLimit:  client.TrafficLimit,
				SuspendAt:     client.SuspendAt,
				SuspendReason: client.SuspendReason,
				Imported:      client.Imported,
			})
		}
		inventory.Servers = append(inventory.Servers, entry)
	}
	return inventory
}

// controllerCapabilities is what the instance document advertises: one entry
// per area of the REST API. It is kept by hand for the same reason the route
// table above is - a capability that appears before its routes would make a
// controller call something this build does not serve, and the point of the
// document is to be believed.
var controllerCapabilities = []string{
	"servers",
	"clients",
	"traffic",
	"settings",
	"diagnostics",
	"backup",
}

// getInstance answers the instance document: the stable ID, the build, the
// counts, and what a central control panel may plan against.
//
// WEB_UI_CONTROLLER is the operator's opt-in, and it is the pull mode's switch:
// without it the route answers 403 rather than pretending the installation is
// not there, because a controller that enrolled an instance by mistake should
// be told why - and told which of the two ways in it forgot.
func (h *Handlers) getInstance(c fiber.Ctx) error {
	if !h.mgr.Controller().Publishes() {
		return respond(c, fiber.StatusForbidden, api.ErrorResponse{
			Error: "controller mode is off: start the panel with WEB_UI_CONTROLLER=true to publish this instance, or set WEB_UI_CONTROLLER_URL so it posts its own beats instead",
		})
	}
	return c.JSON(InstanceDocument(h.mgr))
}
