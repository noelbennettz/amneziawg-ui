// Package httpapi is the REST surface over the manager: routing, request
// decoding, and turning the manager's typed errors into status codes. It
// never touches the disk or the host itself.
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"golang.org/x/crypto/acme/autocert"

	"amneziawg-web-ui/internal/accounts"
	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/auth"
	"amneziawg-web-ui/internal/config"
	"amneziawg-web-ui/internal/manager"
)

// Handlers holds dependencies for HTTP request handlers.
type Handlers struct {
	mgr      *manager.Manager
	accounts *accounts.Store
	guard    *auth.Auth
	// app and accountLinkSecret let the MCP endpoint dispatch a tool call
	// back into this same Fiber app as the signed-in account, so a tool runs
	// the REST handler and authorization path rather than a second copy.
	app               *fiber.App
	accountLinkSecret string
}

// Option adds a dependency beyond the manager.
type Option func(*Handlers)

// WithAccounts gives the handlers the managed account table behind
// /api/users and /api/me.
func WithAccounts(store *accounts.Store) Option {
	return func(h *Handlers) { h.accounts = store }
}

// WithAuth gives the handlers the guard, so /api/users can name the built-in
// administrator and /api/me/password can verify the current password.
func WithAuth(guard *auth.Auth) Option {
	return func(h *Handlers) { h.guard = guard }
}

// WithApp gives the handlers the Fiber app they are registered on, for the
// in-process dispatch MCP tools use. Without it /mcp can list tools but a
// tools/call cannot reach the routes.
func WithApp(app *fiber.App) Option {
	return func(h *Handlers) { h.app = app }
}

// WithAccountLink gives the MCP dispatcher the per-process secret it signs
// an internal account request with. The secret is generated at startup, never
// written anywhere and never accepted without a valid HMAC.
func WithAccountLink(secret string) Option {
	return func(h *Handlers) { h.accountLinkSecret = secret }
}

// New creates a Handlers instance.
func New(mgr *manager.Manager, opts ...Option) *Handlers {
	h := &Handlers{mgr: mgr}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// FiberConfig is the configuration the app is built with. It lives here
// rather than in main.go so the handler tests run against the same one:
// Immutable is a correctness setting, not a tuning knob, and a test app
// without it would not exercise what production does.
func FiberConfig() fiber.Config {
	return fiber.Config{
		// Fiber routes case-insensitively unless CaseSensitive is set, while
		// every path rule in auth/authz/audit compares the literal lower-case
		// route. Keep routing case-sensitive so a request cannot match a
		// handler under a spelling the authorization layer never sees.
		CaseSensitive: true,
		// A panel request is a JSON body or a form: a few kilobytes, sent by
		// a browser that is already talking to us. Anything that takes
		// longer than this to arrive is a client that is not sending - and
		// without the limit a handful of them hold every connection slot
		// open. WriteTimeout stays at zero on purpose: the wasm bundle is
		// tens of megabytes and a slow phone is allowed to finish.
		ReadTimeout: 30 * time.Second,
		IdleTimeout: 120 * time.Second,

		// A backup restore accepts archives up to 32 MiB (manager/backup.go);
		// Fiber's 4 MiB default would reject a larger backup at the multipart
		// boundary before the handler could read it. Leave room for the form
		// fields around the file. This raises the ceiling for every route;
		// handlers still validate the shapes they accept.
		BodyLimit: 34 << 20,

		// c.Params() hands back a string pointing into the request buffer,
		// which fiber recycles as soon as the handler returns. Anything the
		// manager keeps past that - a client's ServerID is taken straight
		// from the route - would then read as whatever the next request put
		// in that buffer ("i-sett", a slice of some later .../i-settings
		// path). This app answers a handful of requests per minute, so the
		// allocation the immutable mode costs is worth removing the whole
		// class of bug rather than copying at each call site.
		Immutable: true,
		ErrorHandler: func(c fiber.Ctx, err error) error {
			code := fiber.StatusInternalServerError
			var fe *fiber.Error
			if errors.As(err, &fe) {
				code = fe.Code
			}
			return c.Status(code).JSON(api.ErrorResponse{Error: err.Error()})
		},
	}
}

// ListenConfig is how the panel is served, and it lives here for the same
// reason FiberConfig does: the running app and its tests build it in one
// place.
//
// ListenerNetwork is the dual-stack "tcp". Fiber's default is "tcp4" - the
// panel bound 0.0.0.0 and every IPv6 client's connection attempt failed, no
// matter how the host or the container published the port. "tcp" binds [::]
// with v6only off, so one listener answers both families, and falls back to
// 0.0.0.0 by itself on a kernel with no IPv6 at all.
func ListenConfig(t config.TLS) fiber.ListenConfig {
	cfg := fiber.ListenConfig{ListenerNetwork: fiber.NetworkTCP}

	switch t.Mode {
	case config.TLSCert:
		// Fiber loads the pair itself; the loader in tls.go is what makes a
		// renewed certificate take effect without restarting the container.
		cfg.CertFile, cfg.CertKeyFile = t.CertFile, t.KeyFile
		cfg.TLSMinVersion = t.MinVersion
		cfg.TLSConfigFunc = newCertLoader(t.CertFile, t.KeyFile).install
	case config.TLSAcme:
		// TLS-ALPN-01 on the panel's own port: Let's Encrypt answers on the
		// handshake, so no port 80 and no proxy is involved. The cache is on
		// the config volume, so a restart does not request a new certificate.
		cfg.AutoCertManager = &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(t.Domain),
			Cache:      autocert.DirCache(t.CacheDir),
		}
		cfg.TLSMinVersion = t.MinVersion
	}

	return cfg
}

// RegisterRoutes attaches all API routes to the Fiber app from the one route
// table in routes.go, and the MCP endpoint at /mcp.
func (h *Handlers) RegisterRoutes(app *fiber.App) {
	app.Get("/status", h.containerUptime)

	r := app.Group("/api")

	// Nothing under /api is cacheable. A config answer carries the private key
	// of a client or of a server, and every answer is the state of one
	// authenticated session: no-store keeps a browser, a proxy or a shared
	// machine's disk from holding a copy of either.
	r.Use(func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.Next()
	})

	for _, route := range apiRoutes() {
		route := route
		path := strings.TrimPrefix(route.Pattern, "/api")
		r.Add([]string{route.Method}, path, func(c fiber.Ctx) error {
			return route.Handler(h, c)
		})
	}

	// MCP is a root path of its own, outside /api: Streamable HTTP over POST
	// with JSON-RPC 2.0. The same guard, CSRF and account permissions stand
	// in front of it, and each tool call re-enters the REST route it names.
	app.Post("/mcp", h.mcp)
	app.Get("/mcp", h.mcpMethodNotAllowed)
	app.Delete("/mcp", h.mcpMethodNotAllowed)
}

// fail turns a manager error into a response. The status code comes from the
// kind of error, so "no such server" and "the interface refused to come up"
// stop sharing one code the way they did when the manager answered in
// booleans.
func fail(c fiber.Ctx, err error) error {
	return respond(c, errorStatus(err), api.ErrorResponse{Error: err.Error()})
}

// errorStatus is the status fail answers for an error.
func errorStatus(err error) int {
	switch {
	case errors.Is(err, manager.ErrNotFound):
		return fiber.StatusNotFound
	case errors.Is(err, manager.ErrInvalid):
		return fiber.StatusBadRequest
	case errors.Is(err, manager.ErrConflict), errors.Is(err, manager.ErrNoKey), errors.Is(err, accounts.ErrConflict):
		return fiber.StatusConflict
	case errors.Is(err, accounts.ErrInvalid):
		return fiber.StatusBadRequest
	case errors.Is(err, accounts.ErrNotFound):
		return fiber.StatusNotFound
	case errors.Is(err, manager.ErrUnavailable):
		return fiber.StatusServiceUnavailable
	default:
		return fiber.StatusInternalServerError
	}
}

// respond writes a typed payload with an explicit status.
func respond(c fiber.Ctx, status int, payload any) error {
	return c.Status(status).JSON(payload)
}

// decode reads a JSON request body. An unparsable body is a bad request, not
// a silent fallback to the zero value of every field.
func decode(c fiber.Ctx, out any) error {
	body := c.Body()
	if len(body) == 0 {
		return nil // every payload here is optional in full
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%w: %s", manager.ErrInvalid, err)
	}
	return nil
}
