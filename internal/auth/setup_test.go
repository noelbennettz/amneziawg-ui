// The first-run page: no password exists yet, so it is the only way in, it
// needs the token printed at startup, and the password it stores is the one the
// panel checks from then on.
package auth

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/adminpw"
)

// setupApp is a panel in its first run: a volume with a hash nobody knows, a
// pending file, and the token that closes it.
type setupApp struct {
	app   *fiber.App
	guard *Auth
	setup *adminpw.Setup
	token string
	// userPath is where the login name would be written; empty when the
	// deployment configured one through WEB_UI_USER.
	userPath string
}

// newSetupApp is a first run on a deployment that set WEB_UI_USER.
func newSetupApp(t *testing.T) *setupApp {
	t.Helper()

	return newSetupAppFor(t, func(string) *adminpw.UserStore {
		return fixedUser(testUser)
	})
}

// newUnnamedSetupApp is the same first run on a deployment that set no
// WEB_UI_USER: nobody named it, so the page is where the name is chosen.
func newUnnamedSetupApp(t *testing.T) *setupApp {
	t.Helper()

	return newSetupAppFor(t, func(dir string) *adminpw.UserStore {
		users, err := adminpw.OpenUser(filepath.Join(dir, adminpw.UserFileName), "")
		if err != nil {
			t.Fatalf("OpenUser: %v", err)
		}

		return users
	})
}

func newSetupAppFor(t *testing.T, users func(dir string) *adminpw.UserStore) *setupApp {
	t.Helper()

	dir := t.TempDir()
	hashPath := filepath.Join(dir, "admin.hash")
	if err := adminpw.WriteHash(hashPath, mustHash("nobody knows this one")); err != nil {
		t.Fatalf("WriteHash: %v", err)
	}
	store, firstRun, err := adminpw.Open(hashPath, "")
	if err != nil || firstRun {
		t.Fatalf("Open = (%v, %v), want a stored hash", firstRun, err)
	}

	setup := adminpw.NewSetup(filepath.Join(dir, "setup-pending"), hashPath)
	token, _, err := setup.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	guard := New(users(dir), store, WithSetup(setup))
	guard.now = func() time.Time { return time.Unix(testNow, 0) }

	app := fiber.New(fiber.Config{Immutable: true})
	app.Use(guard.Middleware())
	app.Use(guard.CSRF())
	app.Get(StatusPath, func(c fiber.Ctx) error { return c.SendString("uptime") })
	app.Get("/", func(c fiber.Ctx) error { return c.SendString("<html>panel</html>") })
	app.Get("/api/system/status", func(c fiber.Ctx) error {
		return c.JSON(map[string]string{"ok": "yes"})
	})
	guard.Register(app)

	return &setupApp{
		app:      app,
		guard:    guard,
		setup:    setup,
		token:    token,
		userPath: filepath.Join(dir, adminpw.UserFileName),
	}
}

// postForm posts a form the way the browser does: with the CSRF cookie it was
// given, and the token in the body unless the caller left one out.
func (s *setupApp) postForm(t *testing.T, cookie *http.Cookie, form url.Values) *http.Response {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, SetupPath, strings.NewReader(form.Encode()))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return do(t, s.app, req)
}

// setupCSRF loads the page and returns the double-submit token with the cookie
// that holds it.
func setupCSRF(t *testing.T, s *setupApp) (string, *http.Cookie) {
	t.Helper()

	resp := get(t, s.app, SetupPath+"?token="+url.QueryEscape(s.token), nil, nil)
	for _, cookie := range resp.Cookies() {
		if cookie.Name == CSRFCookieName {
			return cookie.Value, cookie
		}
	}
	t.Fatal("the first-run page sets no CSRF cookie")
	return "", nil
}

// A panel with no password answers nothing but the health check and the page
// that sets one.
func TestSetupIsTheOnlyWayIn(t *testing.T) {
	s := newSetupApp(t)

	if resp := get(t, s.app, "/", nil, nil); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != SetupPath {
		t.Errorf("GET / = %d %q, want 303 to %s", resp.StatusCode, resp.Header.Get("Location"), SetupPath)
	}
	if resp := get(t, s.app, "/api/system/status", nil, nil); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("GET the API = %d, want 503", resp.StatusCode)
	}
	if resp := get(t, s.app, LoginPath, nil, nil); resp.Header.Get("Location") != SetupPath {
		t.Errorf("GET /login = %q, want a redirect to %s", resp.Header.Get("Location"), SetupPath)
	}
	if resp := get(t, s.app, StatusPath, nil, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("GET /status = %d, want 200: the health check has no credentials to offer", resp.StatusCode)
	}
}

func TestSetupPageNeedsTheToken(t *testing.T) {
	s := newSetupApp(t)

	for _, query := range []string{"", "?token=", "?token=nonsense"} {
		resp := get(t, s.app, SetupPath+query, nil, nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s%s = %d, want 403", SetupPath, query, resp.StatusCode)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if !strings.Contains(string(body), "no longer valid") {
			t.Errorf("GET %s%s does not say the link expired:\n%s", SetupPath, query, body)
		}
		if strings.Contains(string(body), `name="password"`) {
			t.Errorf("GET %s%s offers the form anyway", SetupPath, query)
		}
	}

	resp := get(t, s.app, SetupPath+"?token="+url.QueryEscape(s.token), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s with the token = %d, want 200", SetupPath, resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	for _, want := range []string{
		`action="/setup"`, `name="token"`, `name="password"`, `name="confirm"`, `minlength="12"`,
		`class="shell signed-out"`, `class="topbar"`, `<h2>First start</h2>`, `id="theme"`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("the page has no %s", want)
		}
	}
}

// The password the page stores is the one the panel checks: the whole point of
// the token is to reach a login that works.
func TestSetupStoresThePassword(t *testing.T) {
	s := newSetupApp(t)
	csrf, cookie := setupCSRF(t, s)

	resp := s.postForm(t, cookie, url.Values{
		"token":    {s.token},
		"csrf":     {csrf},
		"password": {"a password of my own"},
		"confirm":  {"a password of my own"},
	})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != LoginPath {
		t.Fatalf("POST = %d %q, want 303 to %s", resp.StatusCode, resp.Header.Get("Location"), LoginPath)
	}
	if s.setup.Pending() {
		t.Error("the pending file survived a completed first run")
	}
	if !s.guard.Check(testUser, "a password of my own") {
		t.Error("the panel does not check the password that was set")
	}
	if s.guard.Check(testUser, "nobody knows this one") {
		t.Error("the placeholder secret still opens the panel")
	}

	// From here the panel is the one it always was: the health check, the
	// login form and the bundle behind it.
	if resp := get(t, s.app, "/", nil, nil); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") == SetupPath {
		t.Errorf("GET / after the first run = %d %q, want the login redirect", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp := get(t, s.app, SetupPath, nil, nil); resp.Header.Get("Location") != LoginPath {
		t.Errorf("GET %s after the first run = %q, want a redirect to %s", SetupPath, resp.Header.Get("Location"), LoginPath)
	}
	again := s.postForm(t, cookie, url.Values{"token": {s.token}, "password": {"another password"}, "confirm": {"another password"}})
	if again.Header.Get("Location") != LoginPath {
		t.Errorf("POST %s after the first run = %q, want a redirect to %s", SetupPath, again.Header.Get("Location"), LoginPath)
	}
}

// Two ways a submission fails before anything is written: too short, and the
// two entries disagreeing. Both answer with the form again, carrying the token.
func TestSetupRejectsAWeakPassword(t *testing.T) {
	s := newSetupApp(t)
	csrf, cookie := setupCSRF(t, s)

	cases := map[string]url.Values{
		"too short": {"token": {s.token}, "csrf": {csrf}, "password": {"short"}, "confirm": {"short"}},
		"mismatch":  {"token": {s.token}, "csrf": {csrf}, "password": {"a long password"}, "confirm": {"a longer password"}},
	}
	for name, form := range cases {
		resp := s.postForm(t, cookie, form)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: POST = %d, want 400", name, resp.StatusCode)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("%s: read: %v", name, err)
		}
		if !strings.Contains(string(body), `action="/setup"`) {
			t.Errorf("%s: the page did not come back with the form:\n%s", name, body)
		}
		if !s.setup.Pending() {
			t.Fatalf("%s: the pending file was closed by a rejected password", name)
		}
	}
}

// The page carries the token in a field, so a post without the cookie it was
// rendered with is refused like every other write in the panel.
func TestSetupNeedsTheCSRFCookie(t *testing.T) {
	s := newSetupApp(t)

	form := url.Values{"token": {s.token}, "password": {"a password of my own"}, "confirm": {"a password of my own"}}
	if resp := s.postForm(t, nil, form); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != SetupPath {
		t.Errorf("POST without the cookie = %d %q, want 303 to %s", resp.StatusCode, resp.Header.Get("Location"), SetupPath)
	}
	if !s.setup.Pending() {
		t.Error("a post without the CSRF cookie closed the first run")
	}
}

// A guard that was never handed a setup stays exactly as it was: the pending
// state is an option, not an assumption.
func TestGuardWithoutSetupIsUnaffected(t *testing.T) {
	if newTestAuth().setupPending() {
		t.Error("a guard with no setup reports a pending first run")
	}
}

// A deployment that set no WEB_UI_USER has nobody to name its panel: the
// first-run page asks for a login name, and the name it stores is the one the
// panel checks from then on.
func TestSetupAsksForALoginNameWhenNoneIsConfigured(t *testing.T) {
	s := newUnnamedSetupApp(t)
	html := body(t, get(t, s.app, SetupPath+"?token="+url.QueryEscape(s.token), nil, nil))
	if !strings.Contains(html, `name="username"`) {
		t.Errorf("a deployment with no WEB_UI_USER is not offered a login-name field:\n%s", html)
	}
	if !strings.Contains(html, "Admin username") {
		t.Errorf("the login-name field has no label:\n%s", html)
	}

	csrf, cookie := setupCSRF(t, s)

	// A name that cannot be used is refused, and what was typed comes back.
	bad := s.postForm(t, cookie, url.Values{
		"token":    {s.token},
		"csrf":     {csrf},
		"username": {"two words"},
		"password": {"a password of my own"},
		"confirm":  {"a password of my own"},
	})
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST with an unusable name = %d, want 400", bad.StatusCode)
	}
	badPage := body(t, bad)
	if !strings.Contains(badPage, "no spaces or colon") || !strings.Contains(badPage, `value="two words"`) {
		t.Errorf("the rejected name is not explained or not kept:\n%s", badPage)
	}
	if !s.setup.Pending() {
		t.Error("an unusable name closed the first run")
	}

	good := s.postForm(t, cookie, url.Values{
		"token":    {s.token},
		"csrf":     {csrf},
		"username": {"noel"},
		"password": {"a password of my own"},
		"confirm":  {"a password of my own"},
	})
	if good.StatusCode != http.StatusSeeOther || good.Header.Get("Location") != LoginPath {
		t.Fatalf("POST with a name = %d %q, want 303 to %s", good.StatusCode, good.Header.Get("Location"), LoginPath)
	}
	if s.setup.Pending() {
		t.Error("the pending file survived a completed first run")
	}
	if !s.guard.Check("noel", "a password of my own") {
		t.Error("the panel does not check the name and password that were chosen")
	}
	if s.guard.Check(testUser, "a password of my own") {
		t.Errorf("the panel still checks %q", testUser)
	}
	data, err := os.ReadFile(s.userPath)
	if err != nil {
		t.Fatalf("read the chosen name: %v", err)
	}
	if strings.TrimSpace(string(data)) != "noel" {
		t.Errorf("%s holds %q, want noel", s.userPath, data)
	}
}

// A deployment that set WEB_UI_USER already has a name, and the page leaves
// that question alone - including a name posted to it anyway.
func TestSetupDoesNotAskForAConfiguredLoginName(t *testing.T) {
	s := newSetupApp(t)
	html := body(t, get(t, s.app, SetupPath+"?token="+url.QueryEscape(s.token), nil, nil))
	if strings.Contains(html, `name="username"`) {
		t.Errorf("a deployment with WEB_UI_USER is asked for a login name anyway:\n%s", html)
	}

	csrf, cookie := setupCSRF(t, s)
	resp := s.postForm(t, cookie, url.Values{
		"token":    {s.token},
		"csrf":     {csrf},
		"username": {"someone-else"},
		"password": {"a password of my own"},
		"confirm":  {"a password of my own"},
	})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST = %d, want 303", resp.StatusCode)
	}
	if !s.guard.Check(testUser, "a password of my own") {
		t.Errorf("the configured name %q stopped working", testUser)
	}
	if s.guard.Check("someone-else", "a password of my own") {
		t.Error("a name posted to a deployment that configured one replaced it")
	}
	if _, err := os.Stat(s.userPath); !os.IsNotExist(err) {
		t.Errorf("%s was written although WEB_UI_USER named the panel", s.userPath)
	}
}
