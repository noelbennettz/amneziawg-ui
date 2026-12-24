// Package config reads the environment the backend is started with. It is the
// only place that looks at os.Getenv: everything else takes a Settings value
// and can be tested with one built by hand.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Where the backend keeps its state. Fixed paths: the container mounts a
// volume at ConfigDir, and the awg-quick wrappers look for interface .conf
// files under WireguardConfigDir by name.
const (
	ConfigDir          = "/etc/amnezia"
	WireguardConfigDir = "/etc/amnezia/amneziawg"
	ConfigFile         = "/etc/amnezia/web_config.json"
	// AdminHashFile is the stored admin password hash, on the same volume as
	// the rest of the state so that it survives a container restart - and so
	// that "reset-password" can rewrite it from outside the process.
	AdminHashFile = "/etc/amnezia/admin.hash"
	// AdminUserFile is the login name chosen on the first-run page, for a
	// deployment that never set WEB_UI_USER. It sits next to the hash and is
	// written by the same page.
	AdminUserFile = "/etc/amnezia/admin.user"
	// UsersFile is the additional account table: every user made in the
	// panel beside the built-in first administrator, with its role, scope and
	// password hash. It lives on the config volume so backups carry it.
	UsersFile = "/etc/amnezia/users.json"
	// SetupTokenFile marks a first run that has not been finished: it exists
	// while the panel has no password of its own, holds the digest and expiry
	// of the token printed at startup, and is removed the moment one is set.
	// On the same volume as the rest of the state, so a restart of the
	// container neither forgets nor duplicates it.
	SetupTokenFile = "/etc/amnezia/setup-pending"
	// SessionKeyFile is the random secret the session cookie HMAC is keyed
	// with. It is deliberately not part of a backup: a backup already carries
	// admin.hash, and with the old derivation that hash alone was enough to
	// forge the built-in administrator's cookie.
	SessionKeyFile = "/etc/amnezia/session.key"
	// AuditFile is where the security log is appended when it is switched on.
	// It lives on the same volume as the config, so it survives a restart of
	// the container and is the operator's to read.
	AuditFile = "/etc/amnezia/audit.log"
	LogDir    = "/var/log/amnezia"
)

// SecureMode is how the Secure flag on the cookies is decided.
type SecureMode int

const (
	// SecureAuto marks a cookie Secure when the request itself arrived over
	// TLS, or when a proxy in front of the panel said it did.
	SecureAuto SecureMode = iota
	// SecureOn marks every cookie Secure. Behind a TLS proxy the container
	// sees plain HTTP, so this is the setting that matches reality.
	SecureOn
	// SecureOff never marks a cookie Secure, for a deployment on plain HTTP
	// where a Secure cookie would be dropped by the browser.
	SecureOff
)

// Settings are the environment-driven defaults, resolved once at startup.
type Settings struct {
	// WebUIPort is the TCP port the panel listens on. It is also reserved
	// against server ports: see Manager.CreateServer.
	WebUIPort int

	// WebUIBind is the address the panel binds. Empty means every address on
	// both stacks; "127.0.0.1" is what a deployment behind a reverse proxy
	// and a published port wants.
	WebUIBind string

	// SecureCookie is the policy for the Secure flag on the panel's cookies.
	SecureCookie SecureMode

	// AuditLog appends login, logout and every change made through the API
	// to AuditFile. Off by default: it writes personal data (addresses) to
	// the config volume, so it is the operator's decision.
	AuditLog bool

	// AuditRetention is how long an entry stays in that file. Default a day,
	// ceiling a month, adjustable with WEB_UI_AUDIT_RETENTION_HOURS.
	AuditRetention time.Duration

	// LoginRateLimit blocks an address that has failed to log in five times
	// in a quarter of an hour, for fifteen minutes and doubling. On by
	// default: a login form on a port that answers the internet is worth
	// five failures, and the backoff is what makes guessing expensive.
	// WEB_UI_LOGIN_RATE_LIMIT=false turns it off for a deployment where every
	// request arrives from one address (a proxy that does not forward the
	// client address), where it would lock the operator out along with
	// whoever is guessing.
	LoginRateLimit bool

	// TOTPSecret is the shared secret of an optional second factor: a base32
	// string, the one an authenticator app is given. Empty means the panel
	// asks for the password alone.
	TOTPSecret string

	// TrustProxy reads the client address from X-Forwarded-For instead of the
	// connection. Off by default: a client that can reach the panel directly
	// writes that header itself, and then the limiter is protecting a value
	// the attacker chose. Turn it on when — and only when — every request
	// arrives through a proxy that appends the address it saw.
	TrustProxy bool

	// AutoStart brings every server marked auto-start up when the backend
	// boots, and is the default for new servers.
	AutoStart bool

	DefaultMTU        int
	DefaultSubnet     string
	DefaultPort       int
	DNSServers        []string
	EnableObfuscation bool

	// SuspendCheckInterval is how often scheduled client suspensions are
	// looked at.
	SuspendCheckInterval time.Duration

	// Pprof mounts /debug/pprof behind the same credentials as the API.
	Pprof bool

	// Controller is how this installation is managed from a central control
	// panel: the switch that publishes it for a panel to call in, the token
	// such a panel sends, and the receiver this installation posts beats to.
	// See Controller in controller.go - pull, push, or both, read off the
	// same variables.
	Controller Controller

	// User is WEB_UI_USER as configured, and empty when it is unset - which
	// is what lets the first-run page ask for a login name instead of
	// silently installing "admin" on a deployment that never wrote one down.
	User string

	// PasswordHash is WEB_UI_PASSWORD as configured - an argon2id PHC
	// string - and empty when the variable is unset, which is what makes
	// the panel generate a password on its first start.
	PasswordHash string

	// AdminHashFile is where the generated (or reset) password hash is
	// stored, on the same volume as the rest of the state. Tests point it at
	// a temp file so they never touch /etc.
	AdminHashFile string

	// AdminUserFile is where the login name chosen on the first-run page is
	// stored; tests point it at a temp file too.
	AdminUserFile string

	// UsersFile is the additional account table (users.json); tests point it
	// at a temp file.
	UsersFile string

	// SetupTokenFile is where the pending first run is recorded; the setup
	// page writes the operator's chosen hash to AdminHashFile and removes
	// this file. Tests point both at a temp directory.
	SetupTokenFile string

	// SessionKeyFile is where the random session signing secret lives. It is
	// on the config volume so a restart keeps sessions, and is not written
	// into a backup archive.
	SessionKeyFile string

	// ConfigFile is where web_config.json lives. Tests point it at a temp
	// file so they never touch /etc.
	ConfigFile string

	// TLS is how the panel terminates TLS, when it does: off by default, and
	// then a TLS proxy in front of it is the operator's own business.
	TLS TLS

	// WireguardConfigDir is where the per-interface .conf files are written.
	WireguardConfigDir string
}

// FromEnv resolves every setting from the environment, falling back to the
// defaults the container documents.
func FromEnv() Settings {
	s := Settings{
		WebUIPort:            atoiDefault(getenv("WEB_UI_PORT", ""), 54845),
		WebUIBind:            getenv("WEB_UI_BIND", ""),
		SecureCookie:         secureMode(os.Getenv("WEB_UI_SECURE_COOKIE")),
		AuditLog:             parseBool(os.Getenv("WEB_UI_AUDIT_LOG")),
		AuditRetention:       auditRetention(os.Getenv("WEB_UI_AUDIT_RETENTION_HOURS")),
		LoginRateLimit:       loginRateLimit(os.Getenv("WEB_UI_LOGIN_RATE_LIMIT")),
		TrustProxy:           parseBool(os.Getenv("WEB_UI_TRUST_PROXY")),
		TOTPSecret:           strings.TrimSpace(os.Getenv("WEB_UI_TOTP_SECRET")),
		AutoStart:            strings.EqualFold(getenv("AUTO_START_SERVERS", "true"), "true"),
		DefaultMTU:           atoiDefault(getenv("DEFAULT_MTU", ""), 1280),
		DefaultSubnet:        getenv("DEFAULT_SUBNET", "10.0.0.0/24"),
		DefaultPort:          atoiDefault(getenv("DEFAULT_PORT", ""), 54844),
		DNSServers:           splitList(getenv("DEFAULT_DNS", "8.8.8.8,1.1.1.1")),
		EnableObfuscation:    true,
		SuspendCheckInterval: time.Minute,
		Pprof:                parseBool(os.Getenv("WEB_UI_PPROF")),
		Controller:           controllerFromEnv(),
		// Unset by default, and empty stays empty: with no name
		// configured the first-run page asks for one. See adminpw.OpenUser
		// for the resolution order.
		User: os.Getenv("WEB_UI_USER"),
		// Unset by default: with no hash configured the panel has no
		// password, and its first run serves a page that sets one. A
		// default here would be a password everybody knows.
		PasswordHash:       os.Getenv("WEB_UI_PASSWORD"),
		AdminHashFile:      AdminHashFile,
		AdminUserFile:      AdminUserFile,
		UsersFile:          UsersFile,
		SetupTokenFile:     SetupTokenFile,
		SessionKeyFile:     SessionKeyFile,
		ConfigFile:         ConfigFile,
		WireguardConfigDir: WireguardConfigDir,
		TLS:                tlsFromEnv(),
	}
	return s
}

// EnsureDirectories creates the directories the backend writes into. Errors
// are ignored on purpose: a missing directory surfaces on the first write,
// with a message that names the file.
func (s Settings) EnsureDirectories() {
	os.MkdirAll(ConfigDir, 0o755)
	os.MkdirAll(s.WireguardConfigDir, 0o755)
	os.MkdirAll(LogDir, 0o755)
}

func getenv(key, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultVal
}

func atoiDefault(s string, def int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// parseBool reads a Go boolean ("1", "t", "true", "TRUE" and their
// negatives); anything else counts as "off" rather than aborting the start.
func parseBool(s string) bool {
	enabled, err := strconv.ParseBool(s)
	return err == nil && enabled
}

// loginRateLimit reads WEB_UI_LOGIN_RATE_LIMIT, whose default is on. Only an
// explicit "off" - false, 0, no or off - turns the limiter off; an empty
// variable or one nobody can parse keeps the protection, because the failure
// mode of a typo here is a locked-out operator, and the failure mode of the
// other default is an unlimited guessing oracle.
func loginRateLimit(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "false", "0", "no", "off":
		return false
	}
	return true
}

// secureMode reads WEB_UI_SECURE_COOKIE: an explicit true or false pins the
// Secure flag, anything else - unset above all - leaves the decision to the
// request.
func secureMode(s string) SecureMode {
	enabled, err := strconv.ParseBool(s)
	switch {
	case err != nil:
		return SecureAuto
	case enabled:
		return SecureOn
	default:
		return SecureOff
	}
}

// auditRetention reads WEB_UI_AUDIT_RETENTION_HOURS. A day by default, at least
// an hour, at most a month: the log is a record of who reached the panel, and a
// record that never ends is a liability.
func auditRetention(s string) time.Duration {
	const defaultHours, maxHours = 24, 720

	hours := atoiDefault(s, defaultHours)
	switch {
	case hours < 1:
		hours = 1
	case hours > maxHours:
		hours = maxHours
	}
	return time.Duration(hours) * time.Hour
}

// splitList parses a comma separated list, dropping blanks.
func splitList(s string) []string {
	var out []string
	for item := range strings.SplitSeq(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}
