// Package httpapi is the REST surface over the manager: routing, request
// decoding, and turning the manager's typed errors into status codes. It
// never touches the disk or the host itself.
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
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
		// A panel request is a JSON body or a form: a few kilobytes, sent by
		// a browser that is already talking to us. Anything that takes
		// longer than this to arrive is a client that is not sending - and
		// without the limit a handful of them hold every connection slot
		// open. WriteTimeout stays at zero on purpose: the wasm bundle is
		// tens of megabytes and a slow phone is allowed to finish.
		ReadTimeout: 30 * time.Second,
		IdleTimeout: 120 * time.Second,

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

// RegisterRoutes attaches all API routes to the Fiber app.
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

	r.Get("/traffic", h.getTraffic)

	// Accounts
	r.Get("/me", h.getMe)
	r.Post("/me/password", h.changeOwnPassword)
	r.Get("/users", h.listUsers)
	r.Post("/users", h.createUser)
	r.Put("/users/:id", h.updateUser)
	r.Delete("/users/:id", h.deleteUser)

	// Servers
	r.Get("/servers", h.getServers)
	r.Post("/servers", h.createServer)
	r.Post("/servers/import", h.importServer)
	r.Put("/servers/:id", h.updateServer)
	r.Delete("/servers/:id", h.deleteServer)
	r.Post("/servers/:id/start", h.startServer)
	r.Post("/servers/:id/stop", h.stopServer)
	r.Get("/servers/:id/config", h.getServerConfig)
	r.Get("/servers/:id/config/download", h.downloadServerConfig)
	r.Get("/servers/:id/info", h.getServerInfo)

	// Clients
	r.Get("/servers/:id/clients", h.getServerClients)
	r.Post("/servers/:id/clients", h.addClient)
	r.Delete("/servers/:id/clients/:clientId", h.deleteClient)
	r.Put("/servers/:id/clients/:clientId/allowed-ips", h.updateClientAllowedIPs)
	r.Put("/servers/:id/clients/:clientId/i-settings", h.updateClientISettings)
	r.Get("/servers/:id/clients/:clientId/config", h.downloadClientConfig)
	r.Get("/servers/:id/clients/:clientId/config-both", h.getClientConfigBoth)
	r.Get("/servers/:id/clients/:clientId/link", h.getClientAmneziaLink)
	r.Put("/servers/:id/clients/:clientId", h.updateClient)
	r.Post("/servers/:id/clients/:clientId/suspend", h.suspendClient)
	r.Post("/servers/:id/clients/:clientId/activate", h.activateClient)
	r.Post("/servers/:id/clients/:clientId/reset-traffic", h.resetClientTraffic)
	r.Put("/servers/:id/clients/:clientId/suspend-time", h.updateClientSuspendTime)

	// Misc
	r.Get("/clients", h.getAllClients)
	r.Get("/default-i-settings", h.getDefaultISettings)
	// The create form's generate button: the numbers for a server that does not
	// exist yet. Nothing is stored, so it is a GET like the defaults above.
	r.Get("/obfuscation-params", h.obfuscationParams)
	r.Get("/system/status", h.systemStatus)
	// The instance document a central control panel reads. Registered always
	// so the answer can explain the switch; it is 403 while
	// WEB_UI_CONTROLLER is off.
	r.Get("/instance", h.getInstance)
	r.Get("/version", h.buildInfo)
	// Detection is an outbound request and can rewrite the config, so it is
	// a POST: a link prefetch or a scanner's GET must not set it off.
	r.Post("/system/refresh-ip", h.refreshIP)
	r.Get("/system/iptables-test", h.iptablesTest)

	// Settings, events and the diagnostics page they share. The webhook state
	// lives in web_config.json with everything else, so it travels in a
	// backup and is changed under the same lock as a server.
	r.Get("/settings", h.getSettings)
	r.Put("/settings", h.updateSettings)
	r.Post("/settings/webhook/test", h.testWebhook)
	r.Get("/system/diagnostics", h.getDiagnostics)
	r.Get("/system/audit-log", h.downloadAuditLog)

	// Backup and restore. Both carry the passphrase, so neither is a GET.
	r.Post("/backup", h.downloadBackup)
	r.Post("/backup/restore", h.restoreBackup)
}

// fail turns a manager error into a response. The status code comes from the
// kind of error, so "no such server" and "the interface refused to come up"
// stop sharing one code the way they did when the manager answered in
// booleans.
func fail(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, manager.ErrNotFound):
		return respond(c, fiber.StatusNotFound, api.ErrorResponse{Error: err.Error()})
	case errors.Is(err, manager.ErrInvalid):
		return respond(c, fiber.StatusBadRequest, api.ErrorResponse{Error: err.Error()})
	case errors.Is(err, manager.ErrConflict), errors.Is(err, manager.ErrNoKey), errors.Is(err, accounts.ErrConflict):
		return respond(c, fiber.StatusConflict, api.ErrorResponse{Error: err.Error()})
	case errors.Is(err, accounts.ErrInvalid):
		return respond(c, fiber.StatusBadRequest, api.ErrorResponse{Error: err.Error()})
	case errors.Is(err, accounts.ErrNotFound):
		return respond(c, fiber.StatusNotFound, api.ErrorResponse{Error: err.Error()})
	case errors.Is(err, manager.ErrUnavailable):
		return respond(c, fiber.StatusServiceUnavailable, api.ErrorResponse{Error: err.Error()})
	default:
		return respond(c, fiber.StatusInternalServerError, api.ErrorResponse{Error: err.Error()})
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
