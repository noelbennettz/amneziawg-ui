package config

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFromEnvReadsTheDocumentedVariables(t *testing.T) {
	t.Setenv("WEB_UI_PORT", "8080")
	t.Setenv("AUTO_START_SERVERS", "FALSE")
	t.Setenv("DEFAULT_MTU", "1420")
	t.Setenv("DEFAULT_DNS", " 9.9.9.9 ,, 1.0.0.1")
	t.Setenv("WEB_UI_PPROF", "1")

	s := FromEnv()
	if s.WebUIPort != 8080 || s.AutoStart || s.DefaultMTU != 1420 || !s.Pprof {
		t.Errorf("Settings = %+v", s)
	}
	if !slices.Equal(s.DNSServers, []string{"9.9.9.9", "1.0.0.1"}) {
		t.Errorf("DNSServers = %v", s.DNSServers)
	}
}

func TestFromEnvFallsBackOnGarbage(t *testing.T) {
	t.Setenv("WEB_UI_PORT", "eighty")
	t.Setenv("WEB_UI_PPROF", "yes please")

	s := FromEnv()
	if s.WebUIPort != 54845 || s.Pprof {
		t.Errorf("Settings = %+v", s)
	}
}

// The security settings are off unless asked for - except the login limiter:
// the panel binds every address, leaves the Secure flag to the request, and
// keeps no audit log, but an unlimited login form is worse than a lockout.
func TestSecuritySettingsDefaultToOff(t *testing.T) {
	s := FromEnv()

	if s.WebUIBind != "" {
		t.Errorf("WebUIBind = %q, want empty (every address)", s.WebUIBind)
	}
	if s.SecureCookie != SecureAuto {
		t.Errorf("SecureCookie = %v, want auto", s.SecureCookie)
	}
	if s.AuditLog {
		t.Error("AuditLog is on by default")
	}
	if !s.LoginRateLimit {
		t.Error("LoginRateLimit is off by default")
	}
	if s.TrustProxy {
		t.Error("TrustProxy is on by default")
	}
	if s.TOTPSecret != "" {
		t.Errorf("TOTPSecret = %q, want empty (no second factor)", s.TOTPSecret)
	}
}

// Publishing the instance document to a central control panel is an opt-in:
// the switch is off unless WEB_UI_CONTROLLER says otherwise, and the token and
// the receiver have defaults that do nothing.
func TestControllerIsOffUnlessSet(t *testing.T) {
	controller := FromEnv().Controller
	if controller.Enabled || controller.Token != "" || controller.URL != "" {
		t.Errorf("Controller = %+v, want everything off and empty", controller)
	}
	if controller.Interval != DefaultHeartbeat {
		t.Errorf("Interval = %s, want %s", controller.Interval, DefaultHeartbeat)
	}

	t.Setenv("WEB_UI_CONTROLLER", "true")
	if !FromEnv().Controller.Enabled {
		t.Error("WEB_UI_CONTROLLER=true did not turn the controller on")
	}
}

// The heartbeat interval has a floor, a ceiling and an off switch, and a value
// nobody can parse falls back to the default rather than silently disabling the
// beat.
func TestHeartbeatInterval(t *testing.T) {
	for raw, want := range map[string]time.Duration{
		"":        DefaultHeartbeat,
		"30":      30 * time.Second,
		"0":       0,
		"-5":      0,
		"5":       MinHeartbeat,
		"864000":  MaxHeartbeat,
		"later?":  DefaultHeartbeat,
		" 120\n ": 2 * time.Minute,
	} {
		t.Setenv("WEB_UI_CONTROLLER_HEARTBEAT_SECONDS", raw)
		if got := FromEnv().Controller.Interval; got != want {
			t.Errorf("WEB_UI_CONTROLLER_HEARTBEAT_SECONDS=%q: Interval = %s, want %s", raw, got, want)
		}
	}
}

// A configuration that cannot work is refused by name, before the process
// starts listening. The matrix is wider than it was: push mode made a token
// without the switch the ordinary case, so the rules now ask whether each part
// has a job rather than whether the switch is on.
func TestControllerValidate(t *testing.T) {
	long := strings.Repeat("t", MinTokenLength)

	cases := []struct {
		name       string
		controller Controller
		wantErr    bool
	}{
		// Nothing configured: the default, and valid.
		{"off", Controller{}, false},
		// Pull mode: the switch alone, with or without a token.
		{"pull, published", Controller{Enabled: true}, false},
		{"pull with a token", Controller{Enabled: true, Token: long}, false},
		{"pull with a token and a receiver", Controller{Enabled: true, Token: long, URL: "https://panel.example.com/beat", Interval: time.Minute}, false},
		// Push mode: a token and a receiver, no switch. This is what a batch
		// deployment behind NAT looks like, and it has to pass.
		{"push", Controller{Token: long, URL: "https://panel.example.com/beat", Interval: time.Minute}, false},
		// A token with nowhere to go is a typo, and so is a receiver with
		// nothing to authenticate with.
		{"token with nothing to do", Controller{Token: long}, true},
		{"receiver without a token", Controller{URL: "https://panel.example.com/beat", Interval: time.Minute}, true},
		{"receiver with a token but no interval and no publish", Controller{Token: long, URL: "https://panel.example.com/beat"}, true},
		// Shapes that cannot work whatever the mode.
		{"token too short", Controller{Enabled: true, Token: "short"}, true},
		{"short token in push mode", Controller{Token: "short", URL: "https://panel.example.com/beat", Interval: time.Minute}, true},
		{"receiver is not a URL", Controller{Enabled: true, Token: long, URL: "panel.example.com", Interval: time.Minute}, true},
		{"receiver is not http", Controller{Enabled: true, Token: long, URL: "ftp://panel.example.com/beat", Interval: time.Minute}, true},
	}
	for _, tc := range cases {
		if err := tc.controller.Validate(); (err != nil) != tc.wantErr {
			t.Errorf("%s: Validate() = %v, want error %v", tc.name, err, tc.wantErr)
		}
	}
}

// The mode is read off the variables rather than set by one: the switch is the
// pull mode, a receiver with an interval is the push mode, and both together
// are both. A beat switched off is not a mode at all.
func TestControllerMode(t *testing.T) {
	long := strings.Repeat("t", MinTokenLength)
	cases := []struct {
		name       string
		controller Controller
		want       string
	}{
		{"nothing", Controller{}, ""},
		{"pull", Controller{Enabled: true}, "pull"},
		{"push", Controller{Token: long, URL: "https://panel.example.com/beat", Interval: time.Minute}, "push"},
		{"both", Controller{Enabled: true, Token: long, URL: "https://panel.example.com/beat", Interval: time.Minute}, "both"},
		{"receiver with the beat off", Controller{Token: long, URL: "https://panel.example.com/beat"}, ""},
		{"receiver with the beat off, publishing", Controller{Enabled: true, Token: long, URL: "https://panel.example.com/beat"}, "pull"},
	}
	for _, tc := range cases {
		if got := tc.controller.Mode(); got != tc.want {
			t.Errorf("%s: Mode() = %q, want %q", tc.name, got, tc.want)
		}
		if got := tc.controller.Publishes(); got != (tc.want == "pull" || tc.want == "both") {
			t.Errorf("%s: Publishes() = %v", tc.name, got)
		}
		if got := tc.controller.Pushes(); got != (tc.want == "push" || tc.want == "both") {
			t.Errorf("%s: Pushes() = %v", tc.name, got)
		}
	}
}

// The limiter is the one security default that is on: only an explicit opt-out
// turns it off, and a value nobody can parse keeps it on.
func TestLoginRateLimitOptOut(t *testing.T) {
	for value, want := range map[string]bool{
		"":        true,
		"true":    true,
		"1":       true,
		"yes":     true,
		"on":      true,
		"sure?":   true,
		"false":   false,
		"FALSE":   false,
		"0":       false,
		"no":      false,
		"off":     false,
		" off \n": false,
	} {
		t.Setenv("WEB_UI_LOGIN_RATE_LIMIT", value)
		if got := FromEnv().LoginRateLimit; got != want {
			t.Errorf("WEB_UI_LOGIN_RATE_LIMIT=%q: LoginRateLimit = %v, want %v", value, got, want)
		}
	}
}

func TestTOTPSecretFromTheEnvironment(t *testing.T) {
	t.Setenv("WEB_UI_TOTP_SECRET", "  GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ \n")
	if got := FromEnv().TOTPSecret; got != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" {
		t.Errorf("TOTPSecret = %q, want the trimmed secret", got)
	}
}

// The audit log keeps a day of events by default, and the operator can widen
// that to a month - no further.
func TestAuditRetention(t *testing.T) {
	if got := FromEnv().AuditRetention; got != 24*time.Hour {
		t.Errorf("default retention = %v, want 24h", got)
	}

	for value, want := range map[string]time.Duration{
		"6":    6 * time.Hour,
		"720":  720 * time.Hour,
		"0":    time.Hour,       // under the floor
		"-5":   time.Hour,       // under the floor
		"9999": 720 * time.Hour, // over the ceiling
		"soon": 24 * time.Hour,  // not a number
	} {
		t.Setenv("WEB_UI_AUDIT_RETENTION_HOURS", value)
		if got := FromEnv().AuditRetention; got != want {
			t.Errorf("%s: retention = %v, want %v", value, got, want)
		}
	}
}

func TestSecuritySettingsFromTheEnvironment(t *testing.T) {
	t.Setenv("WEB_UI_BIND", "127.0.0.1")
	t.Setenv("WEB_UI_SECURE_COOKIE", "true")
	t.Setenv("WEB_UI_AUDIT_LOG", "1")
	t.Setenv("WEB_UI_LOGIN_RATE_LIMIT", "true")
	t.Setenv("WEB_UI_TRUST_PROXY", "true")

	s := FromEnv()
	if s.WebUIBind != "127.0.0.1" || s.SecureCookie != SecureOn || !s.AuditLog || !s.LoginRateLimit || !s.TrustProxy {
		t.Errorf("Settings = %+v", s)
	}

	// An explicit false is not the same as unset: it pins the flag off even
	// when a proxy reports https.
	t.Setenv("WEB_UI_SECURE_COOKIE", "false")
	if got := FromEnv().SecureCookie; got != SecureOff {
		t.Errorf("SecureCookie = %v, want off", got)
	}

	// Anything that is not a boolean leaves the decision to the request.
	t.Setenv("WEB_UI_SECURE_COOKIE", "sometimes")
	if got := FromEnv().SecureCookie; got != SecureAuto {
		t.Errorf("SecureCookie = %v, want auto", got)
	}
}
