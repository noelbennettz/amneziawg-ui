package httpapi

import (
	"strings"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/accounts"
	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/audit"
	"amneziawg-web-ui/internal/auth"
)

// Route authorization for account sessions and Basic credentials.
//
// It is an allow list kept next to RegisterRoutes, like the controller route
// table in instance.go: a route added to the API without an entry here is
// closed to every non-controller account until somebody records the
// permission it needs. Controller tokens and the push-mode link never reach
// this check - their scope is the table in instance.go and the guard has
// already enforced it.
//
// Permissions answer "may this account use this kind of operation at all";
// server scope answers "which servers may it touch". The table checks both
// where the route names a server, and the list handlers filter their answers
// for the scoped accounts.
type accessRule struct {
	method  string
	pattern string
	// permission is the accounts.Perm* the caller needs. Empty means any
	// authenticated account (with allServers still applying when set).
	permission string
	// allServers refuses an account restricted to selected servers. It is
	// for operations that create a new server (which is not in any existing
	// scope yet) or change installation-wide state such as the detected
	// public address.
	allServers bool
	// scoped reads :id from the route, or serverQuery from the query string
	// when the route has no :id, and requires it to be in the account's
	// server scope.
	scoped      bool
	serverQuery string
}

func allowAny(method, pattern string) accessRule {
	return accessRule{method: method, pattern: pattern}
}

func requirePerm(method, pattern, permission string) accessRule {
	return accessRule{method: method, pattern: pattern, permission: permission}
}

func requireScoped(method, pattern, permission string) accessRule {
	return accessRule{method: method, pattern: pattern, permission: permission, scoped: true}
}

var accessRules = []accessRule{
	// Session and accounts.
	allowAny(fiber.MethodGet, "/api/me"),
	allowAny(fiber.MethodPost, "/api/me/password"),
	requirePerm(fiber.MethodGet, "/api/users", accounts.PermUsersManage),
	requirePerm(fiber.MethodPost, "/api/users", accounts.PermUsersManage),
	requirePerm(fiber.MethodPut, "/api/users/:id", accounts.PermUsersManage),
	requirePerm(fiber.MethodDelete, "/api/users/:id", accounts.PermUsersManage),

	// Traffic and servers.
	requireScoped(fiber.MethodGet, "/api/traffic", accounts.PermTrafficView),
	requirePerm(fiber.MethodGet, "/api/servers", accounts.PermServersView),
	{method: fiber.MethodPost, pattern: "/api/servers", permission: accounts.PermServersCreate, allServers: true},
	{method: fiber.MethodPost, pattern: "/api/servers/import", permission: accounts.PermServersCreate, allServers: true},
	requireScoped(fiber.MethodPut, "/api/servers/:id", accounts.PermServersUpdate),
	requireScoped(fiber.MethodDelete, "/api/servers/:id", accounts.PermServersDelete),
	requireScoped(fiber.MethodPost, "/api/servers/:id/start", accounts.PermServersStartStop),
	requireScoped(fiber.MethodPost, "/api/servers/:id/stop", accounts.PermServersStartStop),
	requireScoped(fiber.MethodGet, "/api/servers/:id/config", accounts.PermServerConfigView),
	requireScoped(fiber.MethodGet, "/api/servers/:id/config/download", accounts.PermServerConfigView),
	requireScoped(fiber.MethodGet, "/api/servers/:id/info", accounts.PermServersView),

	// Clients.
	requireScoped(fiber.MethodGet, "/api/servers/:id/clients", accounts.PermClientsView),
	requireScoped(fiber.MethodPost, "/api/servers/:id/clients", accounts.PermClientsCreate),
	requireScoped(fiber.MethodDelete, "/api/servers/:id/clients/:clientId", accounts.PermClientsDelete),
	requireScoped(fiber.MethodPut, "/api/servers/:id/clients/:clientId/allowed-ips", accounts.PermClientsUpdate),
	requireScoped(fiber.MethodPut, "/api/servers/:id/clients/:clientId/i-settings", accounts.PermClientsUpdate),
	requireScoped(fiber.MethodGet, "/api/servers/:id/clients/:clientId/config", accounts.PermClientConfigView),
	requireScoped(fiber.MethodGet, "/api/servers/:id/clients/:clientId/config-both", accounts.PermClientConfigView),
	requireScoped(fiber.MethodGet, "/api/servers/:id/clients/:clientId/link", accounts.PermClientConfigView),
	requireScoped(fiber.MethodPut, "/api/servers/:id/clients/:clientId", accounts.PermClientsUpdate),
	requireScoped(fiber.MethodPost, "/api/servers/:id/clients/:clientId/suspend", accounts.PermClientsState),
	requireScoped(fiber.MethodPost, "/api/servers/:id/clients/:clientId/activate", accounts.PermClientsState),
	requireScoped(fiber.MethodPost, "/api/servers/:id/clients/:clientId/reset-traffic", accounts.PermClientsState),
	requireScoped(fiber.MethodPut, "/api/servers/:id/clients/:clientId/suspend-time", accounts.PermClientsUpdate),
	requirePerm(fiber.MethodGet, "/api/clients", accounts.PermClientsView),

	// Shared reads the page needs for any signed-in account.
	allowAny(fiber.MethodGet, "/api/default-i-settings"),
	allowAny(fiber.MethodGet, "/api/obfuscation-params"),
	allowAny(fiber.MethodGet, "/api/system/status"),
	allowAny(fiber.MethodGet, "/api/instance"),
	allowAny(fiber.MethodGet, "/api/version"),

	// Diagnostics, settings, backups.
	{method: fiber.MethodPost, pattern: "/api/system/refresh-ip", permission: accounts.PermRefreshIP, allServers: true},
	{method: fiber.MethodGet, pattern: "/api/system/iptables-test", permission: accounts.PermDiagnosticsView, scoped: true, serverQuery: "server_id"},
	requirePerm(fiber.MethodGet, "/api/system/diagnostics", accounts.PermDiagnosticsView),
	requirePerm(fiber.MethodGet, "/api/settings", accounts.PermSettingsView),
	requirePerm(fiber.MethodPut, "/api/settings", accounts.PermSettingsUpdate),
	requirePerm(fiber.MethodPost, "/api/settings/webhook/test", accounts.PermSettingsUpdate),
	requirePerm(fiber.MethodGet, "/api/system/audit-log", accounts.PermAuditView),
	requirePerm(fiber.MethodPost, "/api/backup", accounts.PermBackupCreate),
	requirePerm(fiber.MethodPost, "/api/backup/restore", accounts.PermBackupRestore),
}

// Authorize enforces the access table for account sessions and Basic
// credentials. It runs after the guard (so the principal is on the request)
// and before the handlers. Controller-token and link requests have no account
// principal and pass through: the guard already checked their own route table.
func Authorize(log *audit.Log) fiber.Handler {
	return func(c fiber.Ctx) error {
		path := c.Path()
		if !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/debug") {
			return c.Next()
		}
		principal, ok := auth.Principal(c)
		if !ok {
			return c.Next()
		}
		// The profiler dumps stack traces and command lines; it stays with
		// the accounts that manage the installation rather than every
		// signed-in viewer.
		if strings.HasPrefix(path, "/debug") {
			if !principal.Has(accounts.PermUsersManage) {
				return denyAccess(c, log, principal, "this account may not reach the profiler")
			}
			return c.Next()
		}

		rule, params, matched := matchAccessRule(c.Method(), path)
		if !matched {
			return denyAccess(c, log, principal, "this account may not call "+c.Method()+" "+path)
		}
		if rule.permission != "" && !principal.Has(rule.permission) {
			return denyAccess(c, log, principal, "this account may not call "+c.Method()+" "+path)
		}
		if rule.allServers && !principal.AllServers() {
			return denyAccess(c, log, principal, "this account is limited to selected servers and may not call "+c.Method()+" "+path)
		}
		if rule.scoped {
			id := params["id"]
			if id == "" && rule.serverQuery != "" {
				id = c.Query(rule.serverQuery)
			}
			if id != "" && !principal.CanAccessServer(id) {
				return denyAccess(c, log, principal, "this account may not access server "+id)
			}
		}
		return c.Next()
	}
}

func denyAccess(c fiber.Ctx, log *audit.Log, principal accounts.Principal, message string) error {
	log.Record(audit.Event{
		Event:  audit.EventPermissionDenied,
		User:   principal.Username,
		IP:     audit.IPLocal(c),
		Method: c.Method(),
		Path:   c.Path(),
		Status: fiber.StatusForbidden,
	})
	return c.Status(fiber.StatusForbidden).JSON(api.ErrorResponse{Error: message})
}

// matchAccessRule compares a request against the table, segment by segment:
// ":name" matches one segment and its value is returned in params.
func matchAccessRule(method, path string) (accessRule, map[string]string, bool) {
	for _, rule := range accessRules {
		if rule.method != method {
			continue
		}
		params, ok := matchPath(rule.pattern, path)
		if ok {
			return rule, params, true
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
