// Package auth guards the panel. The credentials it checks are the built-in
// first administrator's pair - the login name from WEB_UI_USER or the name the
// first-run page stored in admin.user, and the argon2id hash owned by
// internal/adminpw - and the managed accounts owned by internal/accounts
// (users.json on the config volume, one argon2id hash each, with a role,
// permissions and server scope).
//
// A browser gets the login page and, once the form is posted, a signed session
// cookie that names the account it belongs to. The four public paths are the
// health check, the login and logout handlers and the first-run page;
// everything else, the panel and its assets included, needs a session cookie
// or an Authorization: Basic header, which is what keeps
// "curl -u admin:<password>" working. The guard attaches the account's
// principal for httpapi.Authorize; the controller token in
// Authorization: Bearer is a separate credential scoped by the controller
// route table (see token.go).
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/accounts"
	"amneziawg-web-ui/internal/adminpw"
	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/audit"
	"amneziawg-web-ui/internal/config"
	"amneziawg-web-ui/internal/totp"
)

const (
	// LoginPath serves the login page (GET) and checks the form (POST).
	LoginPath = "/login"
	// LogoutPath drops the session cookie and sends the browser back to the
	// login page.
	LogoutPath = "/logout"
	// StatusPath is the container health check, which has to answer without
	// credentials: docker has none to offer.
	StatusPath = "/status"
	// SetupPath is the first-run page: it is served while the panel has no
	// password of its own, takes the token printed at startup, and writes the
	// password the operator chooses. Everything else redirects here until
	// that has happened.
	SetupPath = "/setup"
	// CookieName is the session cookie. Nothing else in the panel sets a
	// cookie, so the name needs no prefix.
	CookieName = "awg_session"
	// TOTPHeader carries the second factor of a Basic credential. A header
	// of its own says what the six digits are, and keeps "curl -u" legible.
	// It is one code per request: each code is accepted once, in the ±1
	// step window internal/totp defines, so a script that keeps sending the
	// same code gets 401 on the second call. Logging in for a session
	// cookie is what a long script should do.
	TOTPHeader = "X-TOTP-Code"
	// SessionTTL is how long a login lasts. It is deliberately short enough
	// that a stolen cookie ages out on its own, and long enough not to
	// interrupt a working day.
	SessionTTL = 12 * time.Hour
)

// keyContext separates the session key from any other HMAC this password hash
// might be used for.
const keyContext = "amneziawg-web-ui session key v1"

// UserLocalKey is where the guard puts the name it authenticated, for the
// audit middleware to pick up when a request turns out to have changed
// something.
const UserLocalKey = audit.UserLocalKey

// PrincipalLocalKey is where the guard leaves the authenticated account
// (role, permissions and server scope) for the API authorization middleware
// and the handlers to read. It is absent on controller token and link
// requests, whose scope is the controller route table instead.
const PrincipalLocalKey = "auth.principal"

// Auth answers "is this request allowed" and owns the login page.
type Auth struct {
	// users is the login name, which a deployment may have configured or the
	// first-run page may have chosen; it is read per request, so a name set
	// on that page works without a restart.
	users *adminpw.UserStore
	// store is the admin password, and the source of the session key: the
	// key is derived from the hash in force, so a restart keeps the sessions
	// and a password change ends every one of them.
	store *adminpw.Store
	// accounts is the additional account table (users.json). Nil when the
	// panel has only the built-in administrator (the unit tests).
	accounts *accounts.Store
	// now is the clock the token is checked against, swapped in the tests.
	now func() time.Time
	// secure is the policy for the Secure flag on both cookies.
	secure config.SecureMode
	// audit is the security log, nil when auditing is off.
	audit *audit.Log
	// limiter counts failed logins per address, nil when the limit is off.
	limiter *limiter
	// trustProxy makes the client address come from X-Forwarded-For.
	trustProxy bool
	// onBlock, when set, is told about an address the limiter just blocked.
	// The panel turns that into an event: an attack the operator never
	// hears about is an attack they find in the log later.
	onBlock func(address string, wait time.Duration)
	// setup is the pending first run, nil when nobody offered one: while it
	// reports Pending, the panel serves the setup page and nothing else.
	setup *adminpw.Setup
	// totp is the optional second factor, nil when none is configured.
	totp *totp.Key
	// nonce is the CSP nonce the login page's inline theme blocks carry; empty
	// leaves them out, so a deployment that sets no policy still works.
	nonce string
	// token is the controller token a central control panel authenticates
	// with instead of the admin password; empty when none is configured.
	token string
	// tokenAllow answers whether that token may make a request. It is
	// httpapi.ControllerAllowed in production, which is where the route
	// table lives; nil when no token is configured.
	tokenAllow func(method, path string) bool
	// linkSecret authenticates the requests this process makes to itself on
	// behalf of a push-mode panel: the command channel has no socket, and
	// the token is deliberately not an inbound credential, so the executor
	// carries a secret generated at startup instead. Empty when the channel
	// is off.
	linkSecret string
	// linkAllow answers whether such a request may be made, from the same
	// route table the token uses.
	linkAllow func(method, path string) bool
	// accountLinkSecret authenticates the MCP dispatcher's in-process calls
	// as the already signed-in account (see accountlink.go).
	accountLinkSecret string
	// sessionKey is the random installation secret the session cookie HMAC is
	// keyed with; empty falls back to a process-random key. sessionKeyPath is
	// where a rotation writes it, so a restore can end every session.
	sessionKeyMu   sync.Mutex
	sessionKey     []byte
	sessionKeyPath string
	// totpMu guards the last step a code was accepted for. A code is single
	// use: the step it belonged to is remembered, and any code at or before
	// that step is refused afterwards, so a code somebody watched go past -
	// in a log, over a shoulder, in a proxy - cannot be replayed inside the
	// window it is still nominally valid for.
	totpMu sync.Mutex
	// totpStep is that step, and totpUsed says whether there is one yet:
	// the first code of a fresh process always passes, whatever step it
	// lands in.
	totpStep uint64
	totpUsed bool

	// sem bounds how many verifications run at once. argon2id is deliberate
	// about memory - 19 MiB per hash - and a script that polls the REST API
	// sends its Authorization header with every request: without a bound,
	// two dozen concurrent requests are half a gigabyte of allocations.
	sem chan struct{}
	// verified caches Basic credentials that have already been checked.
	verified *credentialCache
}

// Verification cost control. Both numbers are about the same thing: argon2id
// is expensive on purpose, and a correct password is re-sent on every request
// of every script.
const (
	// verifyConcurrency is how many hashes may be computed at the same time.
	verifyConcurrency = 2
	// basicCacheTTL is how long a verified Basic credential is believed for.
	basicCacheTTL = 5 * time.Minute
)

// Option configures the guard.
type Option func(*Auth)

// WithSecureCookies sets the policy for the Secure flag. The default, zero,
// leaves the decision to the request: the panel is normally reached over
// plain HTTP with a TLS proxy in front of it, and a Secure cookie there is
// one the browser silently drops.
func WithSecureCookies(mode config.SecureMode) Option {
	return func(a *Auth) { a.secure = mode }
}

// WithAccounts adds the managed account table beside the built-in first
// administrator.
func WithAccounts(store *accounts.Store) Option {
	return func(a *Auth) { a.accounts = store }
}

// WithAudit records logins, logouts and rejected writes.
func WithAudit(log *audit.Log) Option {
	return func(a *Auth) { a.audit = log }
}

// WithLoginRateLimit turns the per-address limiter on: five failures in a
// quarter of an hour block that address, and every block after the first lasts
// twice as long as the one before it.
//
// Off by default. A panel behind a proxy that does not forward the client
// address sees the proxy's address for everybody, and a limiter there would
// lock the operator out together with whoever is guessing.
func WithLoginRateLimit(enabled bool) Option {
	return func(a *Auth) {
		if enabled {
			a.limiter = newLimiter()
		}
	}
}

// WithTrustProxy reads the client address from X-Forwarded-For.
//
// Off by default and worth thinking about before turning it on: the header is
// whatever the client sent unless a proxy in front of the panel overwrote or
// appended to it. Believed blindly, it lets a guesser pick a new address per
// attempt and walk straight past the limiter.
func WithTrustProxy(enabled bool) Option {
	return func(a *Auth) { a.trustProxy = enabled }
}

// WithNonce is the CSP nonce the login page's inline theme blocks carry. The
// panel's document is drawn with the same value by internal/panel, so the two
// pages share one policy and one theme choice.
func WithNonce(nonce string) Option {
	return func(a *Auth) { a.nonce = nonce }
}

// WithSetup hands the guard the pending first run. While its pending file
// exists the panel has no password yet: every path except the setup page and
// the health check redirects there, and the page only accepts the token printed
// at startup.
func WithSetup(setup *adminpw.Setup) Option {
	return func(a *Auth) { a.setup = setup }
}

// WithBlockedHook reports addresses the login limiter has blocked, so the
// panel can tell somebody rather than log it and hope.
func WithBlockedHook(fn func(address string, wait time.Duration)) Option {
	return func(a *Auth) { a.onBlock = fn }
}

// WithTOTP adds a second factor: the six digits an authenticator app holding
// the same secret shows, required by the login form and, for a Basic
// credential, in the X-TOTP-Code header. A code is single use - the step it
// matched is remembered, and a code from that step or an earlier one is
// refused - so a client that is not a browser logs in for a session cookie
// rather than sending a fresh code with every request. A nil key leaves the
// panel password-only.
func WithTOTP(key *totp.Key) Option {
	return func(a *Auth) { a.totp = key }
}

// noteFailure records one wrong credential against the address and reports it
// when it is the failure that blocked the address.
func (a *Auth) noteFailure(c fiber.Ctx) {
	address := a.clientIP(c)
	if wait := a.limiter.fail(address); wait > 0 && a.onBlock != nil {
		a.onBlock(address, wait)
	}
}

// clientIP is the address the limiter counts and the audit log records.
//
// Behind a proxy every request arrives from the proxy, so the forwarded
// address is the only one that means anything - and it is read only when the
// operator said a proxy is in front. Only a single forwarded address is
// trusted; a multi-entry header is ignored so a client cannot prepend a fake
// left-most value before an appending proxy adds the real one.
func (a *Auth) clientIP(c fiber.Ctx) string {
	if a.trustProxy {
		// Accept only a single forwarded address. A proxy that appends to an
		// existing X-Forwarded-For turns a client-supplied leading entry into
		// "fake, real"; taking the left-most value there would let a guesser
		// choose a new limiter key per attempt. With one entry (an overwriting
		// proxy, or an appending proxy with no client header) it is the
		// address the proxy saw; otherwise fall back to the connection.
		if forwarded := strings.TrimSpace(c.Get(fiber.HeaderXForwardedFor)); forwarded != "" && !strings.Contains(forwarded, ",") {
			if addr := net.ParseIP(forwarded); addr != nil {
				return addr.String()
			}
		}
	}
	return c.IP()
}

// New builds the guard for the configured login name and the admin password
// store.
func New(users *adminpw.UserStore, store *adminpw.Store, opts ...Option) *Auth {
	a := &Auth{
		users:    users,
		store:    store,
		now:      time.Now,
		sem:      make(chan struct{}, verifyConcurrency),
		verified: newCredentialCache(basicCacheTTL),
	}
	for _, opt := range opts {
		opt(a)
	}

	return a
}

// cookieSecure decides the Secure flag for one response.
func (a *Auth) cookieSecure(c fiber.Ctx) bool {
	switch a.secure {
	case config.SecureOn:
		return true
	case config.SecureOff:
		return false
	default:
		return c.Secure() || forwardedHTTPS(c)
	}
}

// key is the signing key for the session cookie, derived from the random
// installation secret and the credentials in force: the password hash and the
// second factor's secret. The password hash is mixed in so changing the
// password still ends every session, while the random secret keeps the hash
// alone (which every backup archive carries) from being enough to forge a
// cookie. Nothing is generated per process when a key is configured, so a
// restart keeps the sessions.
func (a *Auth) key() [sha256.Size]byte {
	hash, _ := a.store.Hash()

	mac := hmac.New(sha256.New, a.signingKeyMaterial())
	mac.Write([]byte(keyContext))
	mac.Write([]byte(hash.String()))
	mac.Write([]byte(a.users.User()))
	if a.totp != nil {
		tag := a.totp.Tag()
		mac.Write(tag[:])
	}

	var key [sha256.Size]byte
	copy(key[:], mac.Sum(nil))

	return key
}

// Check reports whether the pair matches the credentials, either the built-in
// administrator's or a managed account's. Both comparisons are constant time:
// the username field by field, and the password through the hash, which is
// fixed length whatever the password's own length is.
//
// A correct password that has already been checked recently is answered from
// the in-memory cache instead of a fresh argon2id derivation, and no more than
// verifyConcurrency derivations run at once.
func (a *Auth) Check(user, password string) bool {
	_, ok := a.verifyUser(user, password)
	return ok
}

// verifyUser checks one username/password pair against the built-in
// administrator first and then the managed account table. The returned
// principal is the one the credential names; a disabled managed account still
// runs the hash verification, so it costs the same as an active one, and is
// then refused.
func (a *Auth) verifyUser(user, password string) (accounts.Principal, bool) {
	if len(user) > adminpw.MaxUserLength {
		return accounts.Principal{}, false
	}
	if subtle.ConstantTimeCompare([]byte(user), []byte(a.users.User())) == 1 {
		hash, generation := a.store.Hash()
		if !a.verifyPassword(user, password, hash.Verify, generation) {
			return accounts.Principal{}, false
		}
		return accounts.BuiltinPrincipal(a.users.User()), true
	}
	if a.accounts != nil {
		if account, ok := a.accounts.Find(user); ok {
			if !a.verifyPassword(user, password, account.Verify, managedGeneration(account.SessionVersion)) {
				return accounts.Principal{}, false
			}
			if account.Disabled {
				return accounts.Principal{}, false
			}
			return account.Principal(), true
		}
	}
	// An unknown name still runs one derivation against the primary hash:
	// answering immediately would tell a guesser which names exist.
	hash, generation := a.store.Hash()
	a.verifyPassword(user, password, hash.Verify, generation)
	return accounts.Principal{}, false
}

// managedGeneration keeps a managed account's cache generation apart from the
// primary store's counter, which starts at zero as well.
func managedGeneration(version uint64) uint64 {
	return version | 1<<63
}

// verifyPassword is the one place a password is checked, with the cache and
// the concurrency bound. A successful check is cached under an HMAC of the
// pair (never the password itself) for basicCacheTTL; a generation change or
// expiry makes the entry miss.
func (a *Auth) verifyPassword(user, password string, verify func(string) bool, generation uint64) bool {
	cacheKey := a.verified.key(user, password)
	if a.verified.get(cacheKey, generation, a.now()) {
		return true
	}

	a.sem <- struct{}{}
	ok := verify(password)
	<-a.sem

	if ok {
		a.verified.put(cacheKey, generation, a.now())
	}
	return ok
}

// PrimaryUsername is the built-in first administrator's current login name.
// The account API reports it and refuses a managed account with the same name.
func (a *Auth) PrimaryUsername() string { return a.users.User() }

// setupPending reports whether the first run is unfinished, which is what turns
// the panel into the setup page and nothing else.
func (a *Auth) setupPending() bool {
	return a.setup != nil && a.setup.Pending()
}

// Middleware rejects everything that carries neither a session cookie nor a
// basic-auth header. It is registered before the REST routes and the assets,
// and lets the public paths through untouched.
func (a *Auth) Middleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		if public(c.Path()) {
			// The health check, the login page and the first-run page have
			// nothing to write and nobody to write as: no session, no token,
			// no cookie in the response.
			return c.Next()
		}
		if a.setupPending() {
			// No password exists yet, so a login is not the way in and the
			// bundle is not what the browser should be loading. A request
			// for data is told so; a navigation goes to the page that
			// finishes the first run.
			if wantsJSON(c) {
				return c.Status(fiber.StatusServiceUnavailable).JSON(api.ErrorResponse{
					Error: "the panel has no admin password yet: open " + SetupPath + " with the token printed at startup",
				})
			}
			return c.Redirect().To(SetupPath)
		}
		// The command channel: a request this process made to itself on
		// behalf of a push-mode panel, authenticated by a secret no client
		// can know. It goes before the session and the password because it
		// is neither, and it is granted or refused the way a token call is.
		if a.linkValid(c) {
			return a.linkGranted(c)
		}
		// The MCP dispatcher runs a tool by sending the request back to this
		// app with the account principal signed by the per-process secret.
		if payload, ok := a.accountLink(c); ok {
			return a.accountLinkGranted(c, payload)
		}
		identity, result := a.authenticate(c)
		if result == granted {
			// A page that is about to write needs the token that goes with
			// it, and the panel's page is a wasm bundle that cannot be
			// handed one in its markup: the cookie is where it reads it,
			// so it is issued here, on the way in. A controller sends its
			// credential on every call and has no page to hand anything.
			if !identity.Controller && c.Method() == fiber.MethodGet && c.Cookies(CSRFCookieName) == "" {
				a.csrfToken(c)
			}
			c.Locals(UserLocalKey, identity.Username)
			c.Locals(audit.IPLocalKey, a.clientIP(c))
			// Controller-token and link requests are authorized by the
			// controller route table, not by account permissions, so they
			// carry no account principal for the RBAC middleware to check.
			if !identity.Controller {
				c.Locals(PrincipalLocalKey, identity)
			}
			return c.Next()
		}
		if result == outOfScope {
			// The credential was the token; the route is not in its scope.
			// 403 rather than 401, and a line in the audit log, because a
			// controller calling something it may not is worth finding
			// afterwards.
			a.audit.Record(audit.Event{
				Event:  audit.EventScopeRejected,
				User:   ControllerUser,
				IP:     a.clientIP(c),
				Method: c.Method(),
				Path:   c.Path(),
				Status: fiber.StatusForbidden,
			})
			return c.Status(fiber.StatusForbidden).JSON(api.ErrorResponse{
				Error: "this controller token may not call " + c.Method() + " " + c.Path(),
			})
		}

		// A request for data gets data back: the frontend shows the error,
		// and curl has something to parse. Only a navigation is worth a
		// redirect, and it is the only kind that ends up with a login form.
		//
		// Before that: somebody who has just been guessing passwords gets
		// told to wait, whatever they asked for. The limiter is only
		// consulted here - never for a request that is already
		// authenticated - so a working session is never locked out by an
		// attacker sharing its address.
		if wait := a.limiter.retryAfter(a.clientIP(c)); wait > 0 {
			c.Set(fiber.HeaderRetryAfter, strconv.Itoa(int(wait.Seconds())+1))
			if wantsJSON(c) {
				return c.Status(fiber.StatusTooManyRequests).JSON(api.ErrorResponse{Error: "too many failed logins, try again later"})
			}
			return c.Status(fiber.StatusTooManyRequests).SendString("Too many failed logins. Try again later.\n")
		}

		if wantsJSON(c) {
			return c.Status(fiber.StatusUnauthorized).JSON(api.ErrorResponse{Error: "authentication required"})
		}

		// A navigation is answered with a redirect, and only a navigation
		// ends up with a login form: 303 makes the browser follow with a GET,
		// so a POST that was refused is never replayed against /login.
		return c.Redirect().To(LoginPath + "?next=" + url.QueryEscape(c.OriginalURL()))
	}
}

// Register adds the public handlers. It has to be called after Middleware,
// which skips exactly these paths.
func (a *Auth) Register(app *fiber.App) {
	app.Get(LoginPath, a.showLogin)
	app.Post(LoginPath, a.submitLogin)
	app.Get(LogoutPath, a.logout)
	app.Post(LogoutPath, a.logout)
	app.Get(SetupPath, a.showSetup)
	app.Post(SetupPath, a.submitSetup)
}

// outcome is what authenticate found: the request proved who it is, it asked
// with the right token for something outside that token's scope, or it has not
// proved anything yet.
type outcome int

const (
	// anonymous is a request with no credential, or one that failed: the
	// caller gets the login redirect, the 401, or the limiter's 429.
	anonymous outcome = iota
	// granted is a valid session, Basic credential or controller token.
	granted
	// outOfScope is the controller token on a route it may not call.
	outOfScope
)

// authenticate reports who the request is, if it proved that, and how.
//
// The credential is one of three: a signed session cookie (the browser), an
// Authorization: Basic header (the script, and the health of existing
// automation), or the controller token (a central control panel, on the routes
// the API gives it). The token is checked after the session and before the
// password, which is what keeps the expensive argon2id derivation out of the
// path of a controller that calls every minute.
func (a *Auth) authenticate(c fiber.Ctx) (accounts.Principal, outcome) {
	if principal, ok := a.sessionPrincipal(c.Cookies(CookieName), a.now()); ok {
		return principal, granted
	}
	// A blocked address is not verified at all. The limiter exists to make
	// guessing expensive, and hashing argon2id for an address that is already
	// blocked would hand it exactly the CPU the block was meant to deny -
	// two concurrent derivations peg the semaphore and stall the operator's
	// own login behind the guesser.
	if a.limiter.retryAfter(a.clientIP(c)) > 0 {
		return accounts.Principal{}, anonymous
	}
	switch a.tokenAttempt(c) {
	case controllerTokenAccepted:
		return accounts.ControllerPrincipal(ControllerUser), granted
	case controllerTokenOutOfScope:
		return accounts.Principal{}, outOfScope
	case controllerTokenWrong:
		// Not a password: refused without teaching the limiter anything.
		return accounts.Principal{}, anonymous
	}
	if principal, ok := a.basicValid(c); ok {
		return principal, granted
	}
	// A header that was offered and refused is a wrong password, and the
	// limiter is the only thing that makes guessing one expensive. A Bearer
	// header is not a password - it was refused above, for free.
	if header := c.Get(fiber.HeaderAuthorization); header != "" && !isBearer(header) {
		a.noteFailure(c)
	}
	return accounts.Principal{}, anonymous
}

// Principal returns the account the guard attached to an authenticated
// account request. It reports false for controller-token and link requests,
// which have no account principal (their scope is the controller table).
func Principal(c fiber.Ctx) (accounts.Principal, bool) {
	principal, ok := c.Locals(PrincipalLocalKey).(accounts.Principal)
	return principal, ok
}

// isBearer reports whether header uses the Bearer scheme.
func isBearer(header string) bool {
	const prefix = "bearer "
	return len(header) > len(prefix) && strings.EqualFold(header[:len(prefix)], prefix)
}

func (a *Auth) basicValid(c fiber.Ctx) (accounts.Principal, bool) {
	const prefix = "basic "

	header := c.Get(fiber.HeaderAuthorization)
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return accounts.Principal{}, false
	}

	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[len(prefix):]))
	if err != nil {
		return accounts.Principal{}, false
	}
	user, password, ok := strings.Cut(string(raw), ":")
	if !ok {
		return accounts.Principal{}, false
	}
	principal, ok := a.verifyUser(user, password)
	if !ok {
		return accounts.Principal{}, false
	}

	// The password was right; the second factor is checked after it, so a
	// wrong code costs nothing to refuse and does not tell an attacker that
	// the password they tried was the right one.
	if !a.secondFactorValid(c.Get(TOTPHeader)) {
		return accounts.Principal{}, false
	}
	return principal, true
}

// secondFactorValid reports whether code passes the second factor, and consumes
// it: a code that was accepted once is refused from then on, because the step
// it matched is remembered and anything at or before that step is spent.
//
// With no secret configured there is nothing to pass, and the check is a nil
// test: the password is the whole of the credential, as it has always been.
func (a *Auth) secondFactorValid(code string) bool {
	if a.totp == nil {
		return true
	}

	step, ok := a.totp.Match(code, a.now())
	if !ok {
		return false
	}

	// Check and remember in one critical section, so two requests carrying
	// the same code cannot both be told they are the first.
	a.totpMu.Lock()
	defer a.totpMu.Unlock()

	if a.totpUsed && step <= a.totpStep {
		return false
	}
	a.totpStep = step
	a.totpUsed = true
	return true
}

// public lists the paths that need no credentials.
func public(path string) bool {
	switch path {
	case StatusPath, LoginPath, LogoutPath, SetupPath:
		return true
	}
	return false
}

// wantsJSON separates a request for data from a navigation. The API and the
// profiler are asked by clients that parse a body, everything else by a
// browser that renders whatever it gets.
func wantsJSON(c fiber.Ctx) bool {
	path := strings.ToLower(c.Path())
	if strings.HasPrefix(path, "/api") || path == "/mcp" || strings.HasPrefix(path, "/debug") {
		return true
	}
	return strings.Contains(c.Get(fiber.HeaderAccept), fiber.MIMEApplicationJSON)
}
