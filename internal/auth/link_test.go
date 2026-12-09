package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// testLinkSecret is what the executor would present in a real process.
const testLinkSecret = "3f1c8b4e6a2d9057c1b8e4f2a6d0c3b5e7f9a1c4d6b8e0f2a3c5d7e9f1b2c4d6"

// linkRequest builds the request the in-process executor makes: no cookie, no
// credential header, just the secret and the path the panel asked for.
func linkRequest(method, path, secret string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set(LinkHeader, secret)
	return req
}

// A command runs in the token's scope and nothing else: the route table that
// decides what a controller may reach decides what one of its commands may.
func TestControllerLinkRunsInTheTokensScope(t *testing.T) {
	app := newTestApp(t, WithControllerLink(testLinkSecret, func(method, path string) bool {
		return method == http.MethodGet && path == "/api/system/status"
	}))

	resp := do(t, app, linkRequest(http.MethodGet, "/api/system/status", testLinkSecret))
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /api/system/status over the link: %d, want 200", resp.StatusCode)
	}

	// The same secret on a route outside the table: refused, and refused as
	// a scope problem rather than as an unknown credential.
	resp = do(t, app, linkRequest(http.MethodGet, "/", testLinkSecret))
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("GET / over the link: %d, want 403", resp.StatusCode)
	}
}

// A wrong secret is not a credential at all: the request falls through to the
// normal guard and is answered like any anonymous one.
func TestControllerLinkRefusesTheWrongSecret(t *testing.T) {
	app := newTestApp(t, WithControllerLink(testLinkSecret, func(string, string) bool { return true }))

	resp := do(t, app, linkRequest(http.MethodGet, "/api/system/status", "not-the-secret"))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET /api/system/status with a wrong secret: %d, want 401", resp.StatusCode)
	}

	// No secret at all is the same: the header is not a credential anybody
	// else can use, so its absence changes nothing.
	req := httptest.NewRequest(http.MethodGet, "/api/system/status", nil)
	if resp := do(t, app, req); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET /api/system/status with no secret: %d, want 401", resp.StatusCode)
	}
}

// The link is a write path: a POST over it must not be stopped by CSRF, which
// exists to stop browsers and has no browser to stop here.
func TestControllerLinkWritesAreNotStoppedByCSRF(t *testing.T) {
	app := newTestApp(t, WithControllerLink(testLinkSecret, func(string, string) bool { return true }))

	resp := do(t, app, linkRequest(http.MethodPost, "/api/servers", testLinkSecret))
	if resp.StatusCode != http.StatusOK {
		t.Errorf("POST /api/servers over the link: %d, want 200", resp.StatusCode)
	}
}

// Nothing is accepted when no link is configured: the secret is generated only
// when the channel runs, so an installation that does not push has no door
// here at all.
func TestControllerLinkIsOffWithoutASecret(t *testing.T) {
	app := newTestApp(t)
	resp := do(t, app, linkRequest(http.MethodGet, "/api/system/status", testLinkSecret))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET /api/system/status with a link header and no link: %d, want 401", resp.StatusCode)
	}
}
