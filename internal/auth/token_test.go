package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/audit"
)

// testControllerToken is long enough for config.MinTokenLength and looks like
// the random string an operator would paste.
const testControllerToken = "0f6a2c1d4e8b7a90c3d5e2f1a4b6c8d0"

// controllerAllow is the scope a test gives the token: one read and one write,
// so "allowed" and "refused" are both visible without the whole route table.
func controllerAllow(method, path string) bool {
	switch {
	case method == http.MethodGet && path == "/api/system/status":
		return true
	case method == http.MethodPost && path == "/api/servers":
		return true
	}
	return false
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

// The token is a credential of its own: it reads and writes the routes its
// allow function opens, needs no CSRF header (no browser attaches an
// Authorization header), and is handed no CSRF cookie either - there is no page
// to echo one.
func TestControllerTokenIsAcceptedInsideItsScope(t *testing.T) {
	app := newTestApp(t, WithControllerToken(testControllerToken, controllerAllow))

	resp := get(t, app, "/api/system/status", nil, bearer(testControllerToken))
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("allowed read: %d, want 200", resp.StatusCode)
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == CSRFCookieName {
			t.Errorf("a token request was handed a CSRF cookie: %v", cookie)
		}
	}

	resp = write(t, app, nil, bearer(testControllerToken))
	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("allowed write without a CSRF header: %d, want 200", resp.StatusCode)
	}
}

// Outside its scope the same token is refused with 403 and the call named: the
// credential was right, the question was not. A route it may not reach is not a
// reason to tell the caller to log in.
func TestControllerTokenIsRefusedOutsideItsScope(t *testing.T) {
	app := newTestApp(t, WithControllerToken(testControllerToken, controllerAllow))

	resp := get(t, app, "/", nil, bearer(testControllerToken))
	if resp.StatusCode != fiber.StatusForbidden {
		t.Fatalf("out of scope: %d, want 403", resp.StatusCode)
	}
}

// A wrong token is a failed credential, not a scope problem, and it is not a
// password either: a controller with a typo in its configuration must not be
// able to lock the operator out of the address it shares with the panel.
func TestControllerTokenIsNotAPassword(t *testing.T) {
	app := newTestApp(t, WithControllerToken(testControllerToken, controllerAllow))

	resp := get(t, app, "/api/system/status", nil, bearer("not-the-token"))
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Errorf("wrong token: %d, want 401", resp.StatusCode)
	}

	for range 10 {
		get(t, app, "/api/system/status", nil, bearer("not-the-token"))
	}

	req := httptest.NewRequest(http.MethodGet, "/api/system/status", nil)
	req.SetBasicAuth(testUser, testPassword)
	if resp := do(t, app, req); resp.StatusCode != fiber.StatusOK {
		t.Errorf("the correct password after ten wrong tokens: %d, want 200", resp.StatusCode)
	}
}

// With no token configured, the panel is what it was: a Bearer header proves
// nothing, and it is still an answer for a script (401) rather than a redirect.
func TestNoControllerTokenRefusesBearer(t *testing.T) {
	app := newTestApp(t)

	resp := get(t, app, "/api/system/status", nil, bearer(testControllerToken))
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Errorf("Bearer with no token configured: %d, want 401", resp.StatusCode)
	}
}

// A change a controller makes is attributed to "controller" in the audit log,
// so the operator can tell it from their own.
func TestControllerTokenIsNamedInTheAuditLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	app := newTestApp(t, WithControllerToken(testControllerToken, controllerAllow), WithAudit(audit.New(true, path, 0)))

	if resp := write(t, app, nil, bearer(testControllerToken)); resp.StatusCode != fiber.StatusOK {
		t.Fatalf("write with the token: %d, want 200", resp.StatusCode)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no audit log: %v", err)
	}
	var seen bool
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		var event audit.Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("audit line %q is not JSON: %v", line, err)
		}
		if event.Event == audit.EventChange && event.User == ControllerUser {
			seen = true
		}
	}
	if !seen {
		t.Errorf("no change recorded as the controller's: %s", raw)
	}
}
