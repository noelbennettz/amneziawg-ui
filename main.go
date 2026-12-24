package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/gofiber/fiber/v3/middleware/pprof"
	"github.com/gofiber/fiber/v3/middleware/recover"

	"amneziawg-web-ui/internal/accounts"
	"amneziawg-web-ui/internal/adminpw"
	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/audit"
	"amneziawg-web-ui/internal/auth"
	"amneziawg-web-ui/internal/awg"
	"amneziawg-web-ui/internal/config"
	"amneziawg-web-ui/internal/controllerlink"
	"amneziawg-web-ui/internal/httpapi"
	"amneziawg-web-ui/internal/i18n"
	"amneziawg-web-ui/internal/manager"
	"amneziawg-web-ui/internal/panel"
	"amneziawg-web-ui/internal/security"
	"amneziawg-web-ui/internal/store"
	"amneziawg-web-ui/internal/totp"
	"amneziawg-web-ui/internal/version"
)

func main() {
	// Two subcommands handle the admin password and exit; everything else
	// starts the server.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "hash-password":
			if err := hashPassword(os.Stdin, os.Stdout); err != nil {
				log.Fatalf("hash-password: %v", err)
			}
			return
		case "reset-password":
			// The path is read here and not through config.FromEnv: the
			// subcommand must work in a container whose directories are
			// already in place, and never starts the manager.
			if err := resetPassword(config.AdminHashFile, config.SetupTokenFile, config.AdminUserFile, os.Getenv("WEB_UI_PASSWORD") != "", os.Stdout); err != nil {
				log.Fatalf("reset-password: %v", err)
			}
			return
		case "help", "-h", "--help":
			usage(os.Stdout)
			return
		case "healthcheck":
			// The container's health check: asks this panel's own /status
			// over the scheme it is served with.
			if err := healthcheck(os.Stdout); err != nil {
				fmt.Fprintf(os.Stderr, "healthcheck: %v\n", err)
				os.Exit(1)
			}
			return
		default:
			fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
			usage(os.Stderr)
			os.Exit(2)
		}
	}

	fmt.Println("AmneziaWG Web UI (Go/Fiber) starting...")
	build := version.Current()
	fmt.Printf("Version %s (commit %s, built %s, %s)\n", build.Version, build.Commit, build.BuildTime, build.Go)

	settings := config.FromEnv()
	settings.EnsureDirectories()

	// The random installation secret the session cookie HMAC is keyed with.
	// It stays out of backups, and a backup restore rotates it so every old
	// cookie stops working.
	sessionKey, err := auth.LoadOrCreateSessionKey(settings.SessionKeyFile)
	if err != nil {
		log.Fatalf("session key: %v", err)
	}

	if err := settings.TLS.Validate(); err != nil {
		log.Fatalf("TLS: %v", err)
	}
	// A controller configuration that cannot work is refused here, not
	// discovered on the first failed beat: a token without the switch, a
	// token short enough to guess, a receiver that is not a URL.
	if err := settings.Controller.Validate(); err != nil {
		log.Fatalf("controller: %v", err)
	}

	// The login name: WEB_UI_USER when the deployment set it, the name a
	// previous first run stored, and otherwise "admin" - with no name chosen
	// yet, the setup page below asks for one before the panel can be logged
	// in to.
	users, err := adminpw.OpenUser(settings.AdminUserFile, settings.User)
	if err != nil {
		log.Fatalf("login name: %v", err)
	}

	// The admin password: WEB_UI_PASSWORD when it is set, the stored hash
	// otherwise, and on a volume with neither, a placeholder hash and a first
	// run that starts at the setup page. Only that last case issues a token,
	// and the token - not the password - is what reaches the log.
	password, firstRun, err := adminpw.Open(settings.AdminHashFile, settings.PasswordHash)
	if err != nil {
		log.Fatalf("admin password: %v", err)
	}

	// The additional accounts (roles, permissions, server scope and their
	// own password hashes). A users file that exists but cannot be read is
	// an error rather than "no accounts": treating it as empty would leave
	// every managed user locked out with nothing saying why.
	accountStore, err := accounts.Open(settings.UsersFile)
	if err != nil {
		log.Fatalf("accounts: %v", err)
	}
	if err := password.CheckDefault(); err != nil {
		explainDefaultPassword(os.Stderr, settings.AdminHashFile)
		os.Exit(1)
	}
	setup := adminpw.NewSetup(config.SetupTokenFile, settings.AdminHashFile)
	if settings.PasswordHash != "" && setup.Pending() {
		// A password in the environment wins over a pending first run: a
		// file left behind by an earlier start must not lock the operator
		// out of the panel they have just configured.
		if err := setup.Clear(); err != nil {
			log.Printf("warning: could not drop the pending first run: %v", err)
		}
	}
	if firstRun || setup.Pending() {
		token, expires, err := setup.Issue()
		if err != nil {
			log.Fatalf("setup token: %v", err)
		}
		announceSetupToken(os.Stdout, users, token, expires)
	}

	mgr, err := manager.New(settings, store.New(settings.ConfigFile), awg.New(awg.Shell{}))
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	mgr.Start()

	// The nonce the page's two inline blocks carry, and the same value the
	// policy the app answers with names.
	nonce := security.NewNonce()

	// The dictionaries are compiled into the binary. A catalog that cannot be
	// read is a broken build rather than a deployment problem, and an empty one
	// still draws the page in the sentences it was written in - so it is a log
	// line, not a failed start.
	catalog, err := i18n.Shipped()
	if err != nil {
		log.Printf("translations: %v (the panel will answer in English)", err)
	}
	page := panel.New(catalog, nonce)

	app := fiber.New(httpapi.FiberConfig())

	app.Use(recover.New())
	app.Use(logger.New())
	app.Use(security.Headers(nonce))

	// Off unless WEB_UI_AUDIT_LOG is set: the log names the addresses that
	// reached the panel, and keeping that record is the operator's call.
	auditLog := audit.New(settings.AuditLog, config.AuditFile, settings.AuditRetention)
	auditLog.Start()

	// The second factor, when one is configured: a base32 secret shared with
	// an authenticator app. A secret that cannot be parsed stops the start,
	// because a factor nobody can produce is a panel nobody can log in to.
	var secondFactor *totp.Key
	if settings.TOTPSecret != "" {
		key, err := totp.Parse(settings.TOTPSecret)
		if err != nil {
			log.Fatalf("WEB_UI_TOTP_SECRET: %v", err)
		}
		secondFactor = &key
	}

	// Everything except the health check and the login page is behind the
	// login: the browser is sent to /login, which hands out a session cookie
	// once the form is posted with the credentials the container was started
	// with. An Authorization: Basic header is still accepted, so scripts keep
	// working with "curl -u".
	// The secret the in-process executor presents when it runs a command the
	// panel sent back. Generated per process, written nowhere: the token is
	// deliberately not an inbound credential in push mode, and this is not a
	// second one - it never leaves the process.
	linkSecret := controllerlink.NewSecret()
	// The secret the MCP endpoint signs its in-process calls with. It never
	// leaves the process and is separate from the controller link's secret.
	accountLinkSecret := controllerlink.NewSecret()

	guard := auth.New(users, password,
		auth.WithAccounts(accountStore),
		auth.WithSecureCookies(settings.SecureCookie),
		auth.WithAudit(auditLog),
		auth.WithLoginRateLimit(settings.LoginRateLimit),
		auth.WithTrustProxy(settings.TrustProxy),
		auth.WithTOTP(secondFactor),
		auth.WithSetup(setup),
		// The login page's inline theme block carries the same nonce as the
		// panel's document, so one CSP covers both pages.
		auth.WithNonce(nonce),
		// Random installation secret for the session cookie HMAC, persisted
		// outside backups, and its path so a restore can rotate it.
		auth.WithSessionKey(sessionKey),
		auth.WithSessionKeyPath(settings.SessionKeyFile),
		// The token a central control panel uses instead of the admin
		// password. The guard checks the secret; httpapi.ControllerAllowed
		// decides which routes it reaches, so the scope lives next to the
		// routes rather than in the guard. Registered only in pull mode:
		// see controllerToken below.
		controllerToken(settings.Controller),
		// The command channel: requests this process makes to itself on behalf
		// of the panel, with the same scope the token has. Off unless the
		// channel is running.
		auth.WithControllerLink(linkSecret, httpapi.ControllerAllowed),
		// The MCP dispatcher runs a tool against this app as the signed-in
		// account, with the same REST authorization the browser gets.
		auth.WithAccountLink(accountLinkSecret),
		// An address blocked after five wrong passwords is an attack in
		// progress; the operator hears about it through the same webhook as
		// everything else rather than finding it in the audit log later.
		auth.WithBlockedHook(mgr.PublishLoginBlocked),
	)
	app.Use(guard.Middleware())
	// A write has to prove it came from this page, not from one that made
	// the browser send the cookie. Registered after the guard, so a request
	// without credentials is still answered 401 rather than 403.
	app.Use(guard.CSRF())
	// The account's role, permissions and server scope decide which API
	// routes it may call. It runs after the guard (which attaches the
	// principal) and before the audit middleware, so a refused write is
	// recorded once, as permission-denied, by the authorization check.
	app.Use(httpapi.Authorize(auditLog))
	app.Use(audit.Middleware(auditLog))
	guard.Register(app)

	// Profiling is opt-in: collecting a CPU profile costs the running server
	// real time, and the endpoints hand out stack traces and command line of
	// the process. Registered after the guard on purpose, so /debug/pprof
	// requires the same credentials as everything else.
	if settings.Pprof {
		app.Use(pprof.New())
		fmt.Println("pprof enabled at /debug/pprof/")
	}

	// REST routes first, so the asset catch-all cannot shadow them; the panel's
	// page and its assets next, and the old canvas bundle last while the two
	// front ends live side by side.
	httpapi.New(mgr, httpapi.WithAccounts(accountStore), httpapi.WithAuth(guard), httpapi.WithApp(app), httpapi.WithAccountLink(accountLinkSecret)).RegisterRoutes(app)
	page.Register(app)

	// The push-mode channel: a long-poll beat that carries what this
	// installation is, and the commands the panel hands back - which are run
	// against this installation's own API through the same guard, scope table
	// and audit log a controller token call goes through. Nil when push mode
	// is off, so a deployment that does not use it pays one nil test.
	if link := controllerlink.New(controllerlink.Config{
		URL:       settings.Controller.URL,
		Token:     settings.Controller.Token,
		Interval:  settings.Controller.Interval,
		StatePath: controllerStatePath(settings),
		Document:  func() api.InstanceInfo { return httpapi.InstanceBeat(mgr) },
		Execute: func(_ context.Context, method, path string, body []byte) (int, []byte, error) {
			return httpapi.ExecuteCommand(app, linkSecret, method, path, body)
		},
	}); link != nil {
		go link.Run()
	}

	addr := ":" + strconv.Itoa(settings.WebUIPort)
	if settings.WebUIBind != "" {
		addr = net.JoinHostPort(settings.WebUIBind, strconv.Itoa(settings.WebUIPort))
	}
	fmt.Printf("Listening on %s\n", addr)
	if line := settings.TLS.Describe(); line != "" {
		fmt.Printf("%s\n", line)
	}
	if settings.AuditLog {
		fmt.Printf("Audit log: %s\n", config.AuditFile)
	}
	if settings.TrustProxy {
		fmt.Println("Client addresses come from X-Forwarded-For (WEB_UI_TRUST_PROXY)")
	}
	for _, line := range settings.Controller.Describe() {
		fmt.Println(line)
	}
	if settings.SecureCookie == config.SecureOn {
		fmt.Println("Cookies will be marked Secure: the panel must be reached over HTTPS")
	}
	log.Fatal(app.Listen(addr, httpapi.ListenConfig(settings.TLS)))
}

// controllerToken is the guard option that accepts the controller token, and a
// no-op when this installation does not publish.
//
// Push mode is the reason for the check: there the token is a credential the
// panel issued for this installation to send, and accepting it back on any
// route would give the outbound secret an inbound use the operator never asked
// for. With no port published there is nothing to reach anyway - this makes the
// promise hold even when something else on the host forwards one.
func controllerToken(controller config.Controller) auth.Option {
	if !controller.Publishes() || controller.Token == "" {
		return func(*auth.Auth) {}
	}
	return auth.WithControllerToken(controller.Token, httpapi.ControllerAllowed)
}

// controllerStatePath keeps the link's queue next to the configuration: the
// results the panel has not taken and the commands already run live there, so a
// restart neither forgets a confirmation nor executes one twice.
func controllerStatePath(settings config.Settings) string {
	return filepath.Join(filepath.Dir(settings.ConfigFile), "controller_state.json")
}
