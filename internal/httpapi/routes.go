package httpapi

import (
	"net/http"
	"strings"
	"sync"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/accounts"
)

// apiRoutes is the one table every REST route is declared in.
//
// It drives four things at once: Fiber registration, the account access rule
// (authz.go), the controller-token scope (instance.go), and the MCP tool that
// exposes the same route on /mcp (mcp.go). A route added here is registered,
// checked and discoverable in one edit; a route with no Tool is simply not
// offered over MCP (binary downloads, backup/restore, the audit log and the
// own-password change stay on REST only).
//
// Order matters in two places: routes are registered in table order, and the
// controller scope list keeps the first-seen order of ControllerScope values,
// which is the order the instance document publishes (instance, servers,
// clients, traffic, diagnostics). Account access is matched per route, so the
// grouping below has no effect on it.
type apiRoute struct {
	Method          string
	Pattern         string
	Handler         func(*Handlers, fiber.Ctx) error
	Access          accessRule
	ControllerScope string
	Tool            *mcpToolSpec
}

// accessRule says what an account needs to call a route. An empty permission
// means any authenticated account (with allServers and scoped still applying
// when set).
type accessRule struct {
	// permission is the accounts.Perm* the caller needs.
	permission string
	// allServers refuses an account restricted to selected servers.
	allServers bool
	// scoped reads :id from the route, or serverQuery from the query string
	// when the route has no :id, and requires it to be in the account's
	// server scope.
	scoped      bool
	serverQuery string
}

func anyAccount() accessRule { return accessRule{} }
func allowsAllServers(p string) accessRule {
	return accessRule{permission: p, allServers: true}
}
func requires(p string) accessRule { return accessRule{permission: p} }
func requiresScoped(p string) accessRule {
	return accessRule{permission: p, scoped: true}
}

func requiresScopedQuery(p, query string) accessRule {
	return accessRule{permission: p, scoped: true, serverQuery: query}
}

var (
	apiRoutesOnce   sync.Once
	apiRoutesCached []apiRoute
)

// apiRoutes returns the table, built once. It is a function rather than a
// package-level literal because handlers reach back into the table (the
// instance document reports its controller scopes), and Go forbids that
// initialisation cycle.
func apiRoutes() []apiRoute {
	apiRoutesOnce.Do(func() { apiRoutesCached = apiRouteTable() })
	return apiRoutesCached
}

func apiRouteTable() []apiRoute {
	return []apiRoute{
		// ── Controller scope: instance, servers, clients, traffic, diagnostics ──
		{
			Method:          http.MethodGet,
			Pattern:         "/api/instance",
			Handler:         (*Handlers).getInstance,
			Access:          accessRule{allServers: true},
			ControllerScope: "instance",
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/servers",
			Handler:         (*Handlers).getServers,
			Access:          requires(accounts.PermServersView),
			ControllerScope: "servers",
			Tool: mcpTool("list_servers",
				"List servers in the account's scope, with their clients and obfuscation settings; private keys are blanked.",
				schemaEmpty(), false, false, nil, nil),
		},
		{
			Method:          http.MethodPost,
			Pattern:         "/api/servers",
			Handler:         (*Handlers).createServer,
			Access:          allowsAllServers(accounts.PermServersCreate),
			ControllerScope: "servers",
			Tool: mcpTool("create_server",
				"Create an AmneziaWG 3.1 server. Omitted fields take deployment defaults or generated values, like the create form. Requires an unrestricted account.",
				schemaCreateServer, true, false, nil, nil),
		},
		{
			Method:          http.MethodPost,
			Pattern:         "/api/servers/import",
			Handler:         (*Handlers).importServer,
			Access:          allowsAllServers(accounts.PermServersCreate),
			ControllerScope: "servers",
			Tool: mcpTool("import_server",
				"Import a server .conf from another installation, keeping its keys, addresses, obfuscation parameters and peers as they are. Requires an unrestricted account.",
				schemaImportServer, true, false, nil, nil),
		},
		{
			Method:          http.MethodPut,
			Pattern:         "/api/servers/:id",
			Handler:         (*Handlers).updateServer,
			Access:          requiresScoped(accounts.PermServersUpdate),
			ControllerScope: "servers",
			Tool: mcpTool("update_server",
				"Change a server's endpoint, stored DNS list, DNS-via-server switch, MTU or auto-start. Omitted fields stay. MTU can only change while the interface is stopped.",
				schemaUpdateServer, true, false, mcpPath("server_id", "id"), nil),
		},
		{
			Method:          http.MethodDelete,
			Pattern:         "/api/servers/:id",
			Handler:         (*Handlers).deleteServer,
			Access:          requiresScoped(accounts.PermServersDelete),
			ControllerScope: "servers",
			Tool: mcpTool("delete_server",
				"Delete a server and its configuration after stopping its interface. Destructive.",
				schemaServerID, false, true, mcpPath("server_id", "id"), nil),
		},
		{
			Method:          http.MethodPost,
			Pattern:         "/api/servers/:id/start",
			Handler:         (*Handlers).startServer,
			Access:          requiresScoped(accounts.PermServersStartStop),
			ControllerScope: "servers",
			Tool: mcpTool("start_server",
				"Bring a server's interface up.",
				schemaServerID, false, false, mcpPath("server_id", "id"), nil),
		},
		{
			Method:          http.MethodPost,
			Pattern:         "/api/servers/:id/stop",
			Handler:         (*Handlers).stopServer,
			Access:          requiresScoped(accounts.PermServersStartStop),
			ControllerScope: "servers",
			Tool: mcpTool("stop_server",
				"Take a server's interface down.",
				schemaServerID, false, true, mcpPath("server_id", "id"), nil),
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/servers/:id/config",
			Handler:         (*Handlers).getServerConfig,
			Access:          requiresScoped(accounts.PermServerConfigView),
			ControllerScope: "servers",
			Tool: mcpTool("get_server_config",
				"Read the server's .conf text as stored on disk. Contains the server private key; requires server_config.view.",
				schemaServerID, false, false, mcpPath("server_id", "id"), nil),
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/servers/:id/config/download",
			Handler:         (*Handlers).downloadServerConfig,
			Access:          requiresScoped(accounts.PermServerConfigView),
			ControllerScope: "servers",
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/servers/:id/info",
			Handler:         (*Handlers).getServerInfo,
			Access:          requiresScoped(accounts.PermServersView),
			ControllerScope: "servers",
			Tool: mcpTool("get_server",
				"Get one server's detail: endpoint, addresses, DNS, client list, obfuscation and default I-settings. Private keys are blanked.",
				schemaServerID, false, false, mcpPath("server_id", "id"), nil),
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/servers/:id/clients",
			Handler:         (*Handlers).getServerClients,
			Access:          requiresScoped(accounts.PermClientsView),
			ControllerScope: "clients",
			Tool: mcpTool("list_server_clients",
				"List the clients of one server; private keys are blanked.",
				schemaServerID, false, false, mcpPath("server_id", "id"), nil),
		},
		{
			Method:          http.MethodPost,
			Pattern:         "/api/servers/:id/clients",
			Handler:         (*Handlers).addClient,
			Access:          requiresScoped(accounts.PermClientsCreate),
			ControllerScope: "clients",
			Tool: mcpTool("add_client",
				"Add a client to a server and return the client plus its rendered .conf. Optional expiry (suspend_at, RFC 3339) and allowance (traffic_limit, bytes); allowed_ips empty means full tunnel.",
				schemaAddClient, true, false, mcpPath("server_id", "id"), nil),
		},
		{
			Method:          http.MethodDelete,
			Pattern:         "/api/servers/:id/clients/:clientId",
			Handler:         (*Handlers).deleteClient,
			Access:          requiresScoped(accounts.PermClientsDelete),
			ControllerScope: "clients",
			Tool: mcpTool("delete_client",
				"Delete a client from its server. Destructive.",
				schemaClientIDs, false, true, mcpPath("server_id", "id", "client_id", "clientId"), nil),
		},
		{
			Method:          http.MethodPut,
			Pattern:         "/api/servers/:id/clients/:clientId/allowed-ips",
			Handler:         (*Handlers).updateClientAllowedIPs,
			Access:          requiresScoped(accounts.PermClientsUpdate),
			ControllerScope: "clients",
			Tool: mcpTool("update_client_allowed_ips",
				"Change only a client's AllowedIPs list (comma-separated CIDRs); an empty value means the full-tunnel default.",
				schemaUpdateAllowedIPs, true, false, mcpPath("server_id", "id", "client_id", "clientId"), nil),
		},
		{
			Method:          http.MethodPut,
			Pattern:         "/api/servers/:id/clients/:clientId/i-settings",
			Handler:         (*Handlers).updateClientISettings,
			Access:          requiresScoped(accounts.PermClientsUpdate),
			ControllerScope: "clients",
			Tool: mcpTool("update_client_i_settings",
				"Change only a client's I1-I5 signature packets. Set apply_i_settings true to apply the map, false to go back to the server defaults.",
				schemaUpdateISettings, true, false, mcpPath("server_id", "id", "client_id", "clientId"), nil),
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/servers/:id/clients/:clientId/config",
			Handler:         (*Handlers).downloadClientConfig,
			Access:          requiresScoped(accounts.PermClientConfigView),
			ControllerScope: "clients",
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/servers/:id/clients/:clientId/qr.png",
			Handler:         (*Handlers).downloadClientQR,
			Access:          requiresScoped(accounts.PermClientConfigView),
			ControllerScope: "clients",
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/servers/:id/clients/:clientId/config-both",
			Handler:         (*Handlers).getClientConfigBoth,
			Access:          requiresScoped(accounts.PermClientConfigView),
			ControllerScope: "clients",
			Tool: mcpTool("get_client_config",
				"Render a client's config as both the clean and the full .conf with comments, plus lengths, expiry and quota metadata. Imported peers without a private key answer 409.",
				schemaClientIDs, false, false, mcpPath("server_id", "id", "client_id", "clientId"), nil),
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/servers/:id/clients/:clientId/link",
			Handler:         (*Handlers).getClientAmneziaLink,
			Access:          requiresScoped(accounts.PermClientConfigView),
			ControllerScope: "clients",
			Tool: mcpTool("get_client_link",
				"Build the native AmneziaVPN vpn:// link for a client. Imported peers without a private key answer 409.",
				schemaClientIDs, false, false, mcpPath("server_id", "id", "client_id", "clientId"), nil),
		},
		{
			Method:          http.MethodPut,
			Pattern:         "/api/servers/:id/clients/:clientId",
			Handler:         (*Handlers).updateClient,
			Access:          requiresScoped(accounts.PermClientsUpdate),
			ControllerScope: "clients",
			Tool: mcpTool("update_client",
				"Change a client's AllowedIPs, I-settings, expiry and traffic allowance in one all-or-nothing write. Omitted fields stay; suspend_at \"\" clears the expiry; traffic_limit 0 removes the allowance.",
				schemaUpdateClient, true, false, mcpPath("server_id", "id", "client_id", "clientId"), nil),
		},
		{
			Method:          http.MethodPost,
			Pattern:         "/api/servers/:id/clients/:clientId/suspend",
			Handler:         (*Handlers).suspendClient,
			Access:          requiresScoped(accounts.PermClientsState),
			ControllerScope: "clients",
			Tool: mcpTool("suspend_client",
				"Suspend (temporarily drop) a client's peer without deleting it.",
				schemaClientIDs, false, true, mcpPath("server_id", "id", "client_id", "clientId"), nil),
		},
		{
			Method:          http.MethodPost,
			Pattern:         "/api/servers/:id/clients/:clientId/activate",
			Handler:         (*Handlers).activateClient,
			Access:          requiresScoped(accounts.PermClientsState),
			ControllerScope: "clients",
			Tool: mcpTool("activate_client",
				"Re-activate a suspended client; one suspended for quota has its traffic counter reset.",
				schemaClientIDs, false, false, mcpPath("server_id", "id", "client_id", "clientId"), nil),
		},
		{
			Method:          http.MethodPost,
			Pattern:         "/api/servers/:id/clients/:clientId/reset-traffic",
			Handler:         (*Handlers).resetClientTraffic,
			Access:          requiresScoped(accounts.PermClientsState),
			ControllerScope: "clients",
			Tool: mcpTool("reset_client_traffic",
				"Zero a client's traffic counter without touching its traffic cap or suspension state.",
				schemaClientIDs, false, false, mcpPath("server_id", "id", "client_id", "clientId"), nil),
		},
		{
			Method:          http.MethodPut,
			Pattern:         "/api/servers/:id/clients/:clientId/suspend-time",
			Handler:         (*Handlers).updateClientSuspendTime,
			Access:          requiresScoped(accounts.PermClientsUpdate),
			ControllerScope: "clients",
			Tool: mcpTool("set_client_suspend_time",
				"Set or clear one client's expiry without touching its other fields. Pass an empty suspend_at string to clear it.",
				schemaSetSuspendTime, true, false, mcpPath("server_id", "id", "client_id", "clientId"), nil),
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/clients",
			Handler:         (*Handlers).getAllClients,
			Access:          requires(accounts.PermClientsView),
			ControllerScope: "clients",
			Tool: mcpTool("list_clients",
				"List all clients across the servers in the account's scope; private keys are blanked.",
				schemaEmpty(), false, false, nil, nil),
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/traffic",
			Handler:         (*Handlers).getTraffic,
			Access:          requiresScoped(accounts.PermTrafficView),
			ControllerScope: "traffic",
			Tool: mcpTool("get_traffic",
				"Live traffic snapshot: per-server interface counters, per-client peer counters and handshake state, and host CPU/memory/storage readings; trimmed to scope.",
				schemaEmpty(), false, false, nil, nil),
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/system/status",
			Handler:         (*Handlers).systemStatus,
			Access:          anyAccount(),
			ControllerScope: "diagnostics",
			Tool: mcpTool("get_system_status",
				"System status: awg availability, detected public IP, server/client counts, uptime and environment defaults; counts trimmed to scope.",
				schemaEmpty(), false, false, nil, nil),
		},
		{
			Method:          http.MethodGet,
			Pattern:         "/api/system/diagnostics",
			Handler:         (*Handlers).getDiagnostics,
			Access:          requires(accounts.PermDiagnosticsView),
			ControllerScope: "diagnostics",
			Tool: mcpTool("get_diagnostics",
				"Full diagnostics report: every check (ok, info, warn, fail) with its action, one row per server, host metrics, recent events and webhook deliveries; trimmed to scope.",
				schemaEmpty(), false, false, nil, nil),
		},

		// ── Accounts ──────────────────────────────────────────────────────────
		{
			Method:  http.MethodGet,
			Pattern: "/api/me",
			Handler: (*Handlers).getMe,
			Access:  anyAccount(),
			Tool: mcpTool("get_me",
				"The signed-in account: username, role, effective permissions and server scope.",
				schemaEmpty(), false, false, nil, nil),
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/me/password",
			Handler: (*Handlers).changeOwnPassword,
			Access:  anyAccount(),
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/users",
			Handler: (*Handlers).listUsers,
			Access:  requires(accounts.PermUsersManage),
			Tool: mcpTool("list_users",
				"List accounts: the built-in first administrator followed by managed accounts, without password hashes.",
				schemaEmpty(), false, false, nil, nil),
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/users",
			Handler: (*Handlers).createUser,
			Access:  requires(accounts.PermUsersManage),
			Tool: mcpTool("create_user",
				"Create a managed account with a role, optional custom permissions and server scope. Password at least 8 characters.",
				schemaCreateUser, true, false, nil, nil),
		},
		{
			Method:  http.MethodPut,
			Pattern: "/api/users/:id",
			Handler: (*Handlers).updateUser,
			Access:  requires(accounts.PermUsersManage),
			Tool: mcpTool("update_user",
				"Change a managed account's username, password, role, permissions, server scope or disabled state. Omitted fields stay; the built-in primary account is read-only here.",
				schemaUpdateUser, true, false, mcpPath("user_id", "id"), nil),
		},
		{
			Method:  http.MethodDelete,
			Pattern: "/api/users/:id",
			Handler: (*Handlers).deleteUser,
			Access:  requires(accounts.PermUsersManage),
			Tool: mcpTool("delete_user",
				"Remove a managed account; its sessions and Basic credentials stop working at once.",
				schemaUserID, false, true, mcpPath("user_id", "id"), nil),
		},

		// ── Shared reads and system ───────────────────────────────────────────
		{
			Method:  http.MethodGet,
			Pattern: "/api/default-i-settings",
			Handler: (*Handlers).getDefaultISettings,
			Access:  anyAccount(),
			Tool: mcpTool("get_default_i_settings",
				"The deployment's default I1-I5 signature packets used when a client does not set its own.",
				schemaEmpty(), false, false, nil, nil),
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/obfuscation-params",
			Handler: (*Handlers).obfuscationParams,
			Access:  anyAccount(),
			Tool: mcpTool("generate_obfuscation_params",
				"Roll a legal AmneziaWG obfuscation parameter set for the given MTU without storing anything; useful before create_server.",
				schemaGenerateObfuscation, false, false, nil, mcpQuery("mtu", "mtu")),
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/version",
			Handler: (*Handlers).buildInfo,
			Access:  anyAccount(),
			Tool: mcpTool("get_version",
				"Running build information: version, commit, build time and Go version.",
				schemaEmpty(), false, false, nil, nil),
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/system/refresh-ip",
			Handler: (*Handlers).refreshIP,
			Access:  allowsAllServers(accounts.PermRefreshIP),
			Tool: mcpTool("refresh_public_ip",
				"Detect the host's public IP again and store it for endpoints. Requires an unrestricted account.",
				schemaEmpty(), false, false, nil, nil),
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/system/iptables-test",
			Handler: (*Handlers).iptablesTest,
			Access:  requiresScopedQuery(accounts.PermDiagnosticsView, "server_id"),
			Tool: mcpTool("iptables_test",
				"Check the firewall rules and IPv4/IPv6 NAT state for one server.",
				schemaServerID, false, false, nil, mcpQuery("server_id", "server_id")),
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/settings",
			Handler: (*Handlers).getSettings,
			Access:  allowsAllServers(accounts.PermSettingsView),
			Tool: mcpTool("get_settings",
				"Read panel settings: webhook enabled state, masked URL, whether a signing secret is stored, and subscribed event kinds.",
				schemaEmpty(), false, false, nil, nil),
		},
		{
			Method:  http.MethodPut,
			Pattern: "/api/settings",
			Handler: (*Handlers).updateSettings,
			Access:  allowsAllServers(accounts.PermSettingsUpdate),
			Tool: mcpTool("update_settings",
				"Change the notification webhook. Every field is optional; omitted stays, url \"\" clears it, secret \"\" removes it. An enabled webhook needs a URL.",
				schemaUpdateSettings, true, false, nil, nil),
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/settings/webhook/test",
			Handler: (*Handlers).testWebhook,
			Access:  allowsAllServers(accounts.PermSettingsUpdate),
			Tool: mcpTool("test_webhook",
				"Send a test notification through the webhook on screen (or the stored one when webhook is omitted) and report the delivery result.",
				schemaTestWebhook, true, false, nil, nil),
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/system/audit-log",
			Handler: (*Handlers).downloadAuditLog,
			Access:  allowsAllServers(accounts.PermAuditView),
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/backup",
			Handler: (*Handlers).downloadBackup,
			Access:  allowsAllServers(accounts.PermBackupCreate),
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/backup/restore",
			Handler: (*Handlers).restoreBackup,
			Access:  allowsAllServers(accounts.PermBackupRestore),
		},
	}
}

// ── Access matching ─────────────────────────────────────────────────────────

// matchAccessRule compares a request against the route table, segment by
// segment: ":name" matches one segment and its value is returned in params.
func matchAccessRule(method, path string) (accessRule, map[string]string, bool) {
	for _, route := range apiRoutes() {
		if route.Method != method {
			continue
		}
		params, ok := matchPath(route.Pattern, path)
		if ok {
			return route.Access, params, true
		}
	}
	return accessRule{}, nil, false
}

func matchPath(pattern, path string) (map[string]string, bool) {
	want := strings.Split(strings.Trim(pattern, "/"), "/")
	got := strings.Split(strings.Trim(path, "/"), "/")
	if len(want) != len(got) {
		return nil, false
	}
	var params map[string]string
	for i := range want {
		if strings.HasPrefix(want[i], ":") {
			if got[i] == "" {
				return nil, false
			}
			if params == nil {
				params = map[string]string{}
			}
			params[want[i][1:]] = got[i]
			continue
		}
		if want[i] != got[i] {
			return nil, false
		}
	}
	return params, true
}
