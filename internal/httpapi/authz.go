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
// The access rule of every API route lives beside its registration in
// routes.go, which is also where its controller scope and MCP tool are
// declared. A route cannot be registered without an access rule, and the
// table is still an allow list: a request that matches no route is refused.
// Controller tokens and the push-mode link never reach this check - their
// scope is the ControllerScope column in the same table and the guard has
// already enforced it; /mcp is an account surface like the API routes.

// Authorize enforces the access rule of the matched route for account
// sessions and Basic credentials. It runs after the guard (so the principal
// is on the request) and before the handlers. Controller-token and link
// requests have no account principal and pass through for the API routes:
// the guard already checked their own route table.
func Authorize(log *audit.Log) fiber.Handler {
	return func(c fiber.Ctx) error {
		path := c.Path()
		// The surface check is case-folded so a differently-cased spelling
		// of /api/ cannot fall through as "not an API path"; the route match
		// below stays exact and fails closed (403) on a spelling no table
		// entry has.
		surface := strings.ToLower(path)
		if !strings.HasPrefix(surface, "/api/") && surface != "/mcp" && !strings.HasPrefix(surface, "/debug") {
			return c.Next()
		}
		principal, ok := auth.Principal(c)
		if !ok {
			return c.Next()
		}
		// The profiler dumps stack traces and command lines; it stays with
		// the accounts that manage the installation rather than every
		// signed-in viewer.
		if strings.HasPrefix(surface, "/debug") {
			if !principal.Has(accounts.PermUsersManage) {
				return denyAccess(c, log, principal, "this account may not reach the profiler")
			}
			return c.Next()
		}
		// /mcp is a protocol endpoint: any signed-in account reaches the
		// dispatcher, and every tool call it makes goes through this same
		// middleware on the REST route behind the tool. A different spelling
		// (/MCP) falls through to the allow-list match and is refused.
		if path == "/mcp" {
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
