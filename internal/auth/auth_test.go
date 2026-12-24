package auth

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/adminpw"
	"amneziawg-web-ui/internal/audit"
	"amneziawg-web-ui/internal/config"
	"amneziawg-web-ui/internal/totp"
)

// The defaults the image ships and the e2e suite logs in with.
const (
	testUser     = "admin"
	testPassword = "changeme"

	// testNow is the clock every test starts with, so a token's expiry is a
	// number and not a race with the wall.
	testNow = 1_700_000_000
)

// testTOTPSecret is the shared secret the second-factor tests configure: RFC
// 4226's appendix D secret, so the expected codes are published ones.
const testTOTPSecret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

// testHash is a hash of testPassword in the one format the panel accepts.
// "changeme" is used as the password because it is also what CheckDefault
// refuses at startup: the tests that check credentials live below that gate,
// with a store built directly, so the hash is all that matters here.
var testHash = mustHash(testPassword)

func mustHash(password string) string {
	encoded, err := adminpw.HashPassword(password)
	if err != nil {
		panic(err)
	}
	return encoded
}

// base64Std and base64url are the two encodings the package and its tokens use.
func base64Std(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func base64url(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func newTestAuth() *Auth {
	a := New(fixedUser(testUser), testStore(testHash))
	a.now = func() time.Time { return time.Unix(testNow, 0) }
	return a
}

// fixedUser is the login name of a test: it is handed to the guard the way
// WEB_UI_USER is, so the path it is given is never read.
func fixedUser(name string) *adminpw.UserStore {
	users, err := adminpw.OpenUser(filepath.Join(os.TempDir(), "unused-admin.user"), name)
	if err != nil {
		panic(err)
	}

	return users
}

// testStore is the password store of a test: WEB_UI_PASSWORD is what it holds,
// so the file it is given - a temp path - is never read or written.
func testStore(hash string) *adminpw.Store {
	store, _, err := adminpw.Open(filepath.Join(os.TempDir(), "unused-admin.hash"), hash)
	if err != nil {
		panic(err)
	}
	return store
}

func TestCheck(t *testing.T) {
	a := newTestAuth()

	cases := []struct {
		user, password string
		want           bool
	}{
		{testUser, testPassword, true},
		{testUser, "wrong", false},
		{"root", testPassword, false},
		{"admin", "", false},
		{"", "", false},
		// The hash of the password is not the password.
		{testUser, testHash, false},
	}

	for _, tc := range cases {
		if got := a.Check(tc.user, tc.password); got != tc.want {
			t.Errorf("Check(%q, %q) = %v, want %v", tc.user, tc.password, got, tc.want)
		}
	}
}

func TestSessionRoundTrip(t *testing.T) {
	a := newTestAuth()
	now := time.Unix(testNow, 0)
	token := testIssue(a, now)

	if !testSessionValid(a, token, now) {
		t.Fatal("a token just issued is not valid")
	}
	if !testSessionValid(a, token, now.Add(SessionTTL-1)) {
		t.Fatal("the token is invalid one second before it expires")
	}
	if testSessionValid(a, token, now.Add(SessionTTL)) {
		t.Fatal("the token is valid at its expiry")
	}
}

func TestSessionRejectsForgery(t *testing.T) {
	a := newTestAuth()
	now := time.Unix(testNow, 0)
	token := testIssue(a, now)
	payload, signature, _ := strings.Cut(token, ".")

	// A later expiry under the old signature: the MAC is what stops this.
	later := a.users.User() + fmt.Sprintf("|%d", now.Add(100*SessionTTL).Unix())
	forged := base64url(later) + "." + signature

	cases := map[string]string{
		"empty":           "",
		"no separator":    payload,
		"empty signature": payload + ".",
		"forged payload":  forged,
		"forged sig":      payload + "." + signature[:len(signature)-2] + "AA",
		"garbage":         "not-a-token",
		"not base64":      "!!!.???",
	}

	for name, candidate := range cases {
		if testSessionValid(a, candidate, now) {
			t.Errorf("%s: accepted %q", name, candidate)
		}
	}
}

func TestSessionEndsWithThePassword(t *testing.T) {
	now := time.Unix(testNow, 0)
	token := testIssue(newTestAuth(), now)

	// Another password is another signing key, so every session minted under
	// the old one stops being accepted the moment it is changed.
	other := New(fixedUser(testUser), testStore(mustHash("another password")))
	if testSessionValid(other, token, now) {
		t.Fatal("a token signed with the old password is still valid")
	}
}

func TestSessionIsBoundToTheUser(t *testing.T) {
	now := time.Unix(testNow, 0)
	token := testIssue(newTestAuth(), now)

	renamed := New(fixedUser("someone-else"), testStore(testHash))
	if testSessionValid(renamed, token, now) {
		t.Fatal("the token of another user name is valid")
	}
}

// safeNext turns a requested path into one the browser can be redirected to.
func TestSafeNext(t *testing.T) {
	cases := map[string]string{
		"":                       "/",
		"/":                      "/",
		"/servers?tab=clients":   "/servers?tab=clients",
		"//evil.example.com":     "/",
		"https://evil.example":   "/",
		"/\\evil.example":        "/",
		"/login":                 "/",
		"/login?next=%2Fservers": "/",
		"servers":                "/",
	}

	for next, want := range cases {
		if got := safeNext(next); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", next, got, want)
		}
	}
}

// The second factor, in the login form. The field is only drawn when a secret
// is configured, a wrong code is a failed login, and the right one is a session.
func TestLoginWithTOTP(t *testing.T) {
	key, err := totp.Parse(testTOTPSecret)
	if err != nil {
		t.Fatalf("totp.Parse: %v", err)
	}
	code := key.Code(time.Unix(testNow, 0))

	app, _ := newTestAppAuth(t, WithTOTP(&key))

	// The page offers the field only when the guard has a secret.
	page := body(t, get(t, app, LoginPath, nil, nil))
	if !strings.Contains(page, `id="totp"`) || !strings.Contains(page, "Authentication code") {
		t.Errorf("the login page has no authentication-code field with TOTP configured:\n%s", page)
	}

	post := func(totpCode string) *http.Response {
		token, cookie := csrfToken(t, app)
		form := url.Values{"username": {testUser}, "password": {testPassword}, "next": {"/"}, "csrf": {token}}
		if totpCode != "" {
			form.Set("totp", totpCode)
		}
		return postForm(t, app, form, cookie)
	}

	// No code, a wrong code, and a code that is not six digits: all refused
	// with the form again and a 401, and no session cookie.
	for _, bad := range []string{"", "000000", "12345", "abcdef", code[:3]} {
		resp := post(bad)
		if resp.StatusCode != fiber.StatusUnauthorized {
			t.Errorf("code %q: status = %d, want 401", bad, resp.StatusCode)
		}
		if sessionCookie(resp) != nil {
			t.Errorf("code %q: a session was issued", bad)
		}
		if text := body(t, resp); !strings.Contains(text, "Incorrect username, password or authentication code.") {
			t.Errorf("code %q: the page does not mention the code:\n%s", bad, text)
		}
	}

	// The right password and the right code: the session the panel always
	// handed out.
	resp := post(code)
	if cookie := sessionCookie(resp); cookie == nil {
		t.Fatalf("the right code did not log in (status %d)", resp.StatusCode)
	}

	// A password without a code is still refused with TOTP configured: the
	// factor is not optional per login.
	if cookie := sessionCookie(post("")); cookie != nil {
		t.Error("a password alone issued a session although TOTP is configured")
	}
}

// The field is absent when there is no second factor, and a password alone
// still logs in - the single-factor deployment is unchanged.
func TestLoginWithoutTOTP(t *testing.T) {
	app := newTestApp(t)

	page := body(t, get(t, app, LoginPath, nil, nil))
	if strings.Contains(page, `id="totp"`) {
		t.Errorf("the login page has an authentication-code field although no secret is configured:\n%s", page)
	}

	if cookie := sessionCookie(login(t, app, testUser, testPassword, "/")); cookie == nil {
		t.Fatal("the password alone no longer logs in")
	}
}

// Basic auth carries the second factor in X-TOTP-Code, and refuses without it.
func TestBasicAuthWithTOTP(t *testing.T) {
	key, err := totp.Parse(testTOTPSecret)
	if err != nil {
		t.Fatalf("totp.Parse: %v", err)
	}
	code := key.Code(time.Unix(testNow, 0))
	app, _ := newTestAppAuth(t, WithTOTP(&key))

	basic := func(header string) map[string]string {
		headers := map[string]string{
			fiber.HeaderAuthorization: "Basic " + base64Std(testUser+":"+testPassword),
		}
		if header != "" {
			headers[TOTPHeader] = header
		}
		return headers
	}

	for _, bad := range []string{"", "000000", "12345"} {
		if resp := get(t, app, "/api/system/status", nil, basic(bad)); resp.StatusCode != fiber.StatusUnauthorized {
			t.Errorf("X-TOTP-Code %q: status = %d, want 401", bad, resp.StatusCode)
		}
	}
	if resp := get(t, app, "/api/system/status", nil, basic(code)); resp.StatusCode != fiber.StatusOK {
		t.Errorf("the right code: status = %d, want 200", resp.StatusCode)
	}

	// With no secret configured the header is not needed at all.
	plain := newTestApp(t)
	if resp := get(t, plain, "/api/system/status", nil, basic("")); resp.StatusCode != fiber.StatusOK {
		t.Errorf("without TOTP: status = %d, want 200", resp.StatusCode)
	}
}

// A code stays valid for the step either side of its own and no longer, which
// is the window an unsynchronised clock needs.
func TestTOTPWindowOnTheLogin(t *testing.T) {
	key, err := totp.Parse(testTOTPSecret)
	if err != nil {
		t.Fatalf("totp.Parse: %v", err)
	}
	// The code of the step before the guard's clock.
	code := key.Code(time.Unix(testNow-30, 0))

	app, _ := newTestAppAuth(t, WithTOTP(&key))
	token, cookie := csrfToken(t, app)
	form := url.Values{"username": {testUser}, "password": {testPassword}, "next": {"/"}, "csrf": {token}, "totp": {code}}
	if sessionCookie(postForm(t, app, form, cookie)) == nil {
		t.Error("a code one step old was refused")
	}
}

// A code that was accepted once is spent: the guard remembers the step it
// matched, so the same digits posted again do not open a second session.
func TestTOTPCodeIsSingleUseOnTheLogin(t *testing.T) {
	key, err := totp.Parse(testTOTPSecret)
	if err != nil {
		t.Fatalf("totp.Parse: %v", err)
	}
	app, _ := newTestAppAuth(t, WithTOTP(&key))

	post := func(code string) *http.Response {
		token, cookie := csrfToken(t, app)
		form := url.Values{"username": {testUser}, "password": {testPassword}, "next": {"/"}, "csrf": {token}, "totp": {code}}
		return postForm(t, app, form, cookie)
	}

	at := time.Unix(testNow, 0)
	code := key.Code(at)

	if sessionCookie(post(code)) == nil {
		t.Fatal("the first use of the code did not log in")
	}

	replay := post(code)
	if cookie := sessionCookie(replay); cookie != nil {
		t.Fatal("the same code logged in twice")
	}
	if replay.StatusCode != fiber.StatusUnauthorized {
		t.Errorf("replay: status = %d, want 401", replay.StatusCode)
	}
	if text := body(t, replay); !strings.Contains(text, "Incorrect username, password or authentication code.") {
		t.Errorf("replay: the page does not read like a failed login:\n%s", text)
	}

	// A code from the next step is a new code and still works: refusing
	// replays must not lock somebody out for the rest of the window.
	if sessionCookie(post(key.Code(at.Add(30*time.Second)))) == nil {
		t.Error("a fresh code after a spent one was refused")
	}

	// And an older one is refused too, because it is at or before the
	// step that was last accepted - a code cannot be walked backwards
	// into either.
	if sessionCookie(post(key.Code(at))) != nil {
		t.Error("a code older than the last accepted step was accepted")
	}
}

// The same rule for a Basic credential in X-TOTP-Code: a client that sends one
// code twice is refused the second time, so a long script has to log in for a
// session cookie and send fresh codes only while it has none.
func TestTOTPCodeIsSingleUseOnBasicAuth(t *testing.T) {
	key, err := totp.Parse(testTOTPSecret)
	if err != nil {
		t.Fatalf("totp.Parse: %v", err)
	}
	app, _ := newTestAppAuth(t, WithTOTP(&key))

	code := key.Code(time.Unix(testNow, 0))
	headers := map[string]string{
		fiber.HeaderAuthorization: "Basic " + base64Std(testUser+":"+testPassword),
		TOTPHeader:                code,
	}

	if resp := get(t, app, "/api/system/status", nil, headers); resp.StatusCode != fiber.StatusOK {
		t.Fatalf("the first request: status = %d, want 200", resp.StatusCode)
	}
	if resp := get(t, app, "/api/system/status", nil, headers); resp.StatusCode != fiber.StatusUnauthorized {
		t.Errorf("the replayed code: status = %d, want 401", resp.StatusCode)
	}

	// The right password is not enough on its own, and a code that is
	// merely different is not consumed by the refusal: a fresh one works.
	fresh := map[string]string{
		fiber.HeaderAuthorization: "Basic " + base64Std(testUser+":"+testPassword),
		TOTPHeader:                key.Code(time.Unix(testNow+30, 0)),
	}
	if resp := get(t, app, "/api/system/status", nil, fresh); resp.StatusCode != fiber.StatusOK {
		t.Errorf("a fresh code: status = %d, want 200", resp.StatusCode)
	}
}

// Two requests carrying the same code race for it: one wins, and the check and
// the bookkeeping happen inside one lock, so the other cannot get through.
func TestTOTPCodeIsSingleUseUnderConcurrency(t *testing.T) {
	key, err := totp.Parse(testTOTPSecret)
	if err != nil {
		t.Fatalf("totp.Parse: %v", err)
	}
	app, _ := newTestAppAuth(t, WithTOTP(&key))

	const attempts = 16
	code := key.Code(time.Unix(testNow, 0))

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		allowed int
	)
	wg.Add(attempts)
	for range attempts {
		go func() {
			defer wg.Done()

			req := httptest.NewRequest(http.MethodGet, "/api/system/status", nil)
			req.Header.Set(fiber.HeaderAuthorization, "Basic "+base64Std(testUser+":"+testPassword))
			req.Header.Set(TOTPHeader, code)
			resp, err := app.Test(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode == fiber.StatusOK {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if allowed != 1 {
		t.Errorf("%d of %d concurrent requests were let through with one code, want 1", allowed, attempts)
	}
}

// assets: the guard in front of one page, one API route and the health check.
// The options are what a test varies - the cookie policy and the audit log.
func newTestApp(t *testing.T, opts ...Option) *fiber.App {
	t.Helper()

	app, _ := newTestAppAuth(t, opts...)
	return app
}

// newTestAppAuth is newTestApp plus the guard itself, for the tests that need
// something only the guard knows - its clock above all.
func newTestAppAuth(t *testing.T, opts ...Option) (*fiber.App, *Auth) {
	t.Helper()

	guard := New(fixedUser(testUser), testStore(testHash), opts...)
	guard.now = func() time.Time { return time.Unix(testNow, 0) }
	app := fiber.New(fiber.Config{Immutable: true})
	app.Use(guard.Middleware())
	app.Use(guard.CSRF())
	app.Use(audit.Middleware(guard.audit))
	app.Get(StatusPath, func(c fiber.Ctx) error { return c.SendString("uptime") })
	app.Get("/", func(c fiber.Ctx) error { return c.SendString("<html>panel</html>") })
	app.Get("/api/system/status", func(c fiber.Ctx) error {
		return c.JSON(map[string]string{"ok": "yes"})
	})
	app.Post("/api/servers", func(c fiber.Ctx) error {
		return c.JSON(map[string]string{"created": "yes"})
	})
	guard.Register(app)

	return app, guard
}

// do runs one request against the app. app.Test does not follow redirects, so
// a 302 is visible as one.
func do(t *testing.T, app *fiber.App, req *http.Request) *http.Response {
	t.Helper()

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// get asks for path with the cookie and headers given.
func get(t *testing.T, app *fiber.App, path string, cookie *http.Cookie, header map[string]string) *http.Response {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, path, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return do(t, app, req)
}

// csrfToken loads the login page and returns the double-submit token it hands
// out, along with the cookie that holds it.
func csrfToken(t *testing.T, app *fiber.App) (string, *http.Cookie) {
	t.Helper()

	resp := get(t, app, LoginPath, nil, nil)
	for _, cookie := range resp.Cookies() {
		if cookie.Name == CSRFCookieName && cookie.Value != "" {
			return cookie.Value, cookie
		}
	}
	t.Fatal("the login page sets no CSRF cookie")
	return "", nil
}

// login posts the form the way the browser would: with the token the page gave
// it, in the body and in the cookie.
func login(t *testing.T, app *fiber.App, user, password, next string) *http.Response {
	t.Helper()

	token, cookie := csrfToken(t, app)
	return postLogin(t, app, user, password, next, token, cookie)
}

// postLogin posts the form with the token and cookie given, so a test can leave
// one of them out.
func postLogin(t *testing.T, app *fiber.App, user, password, next, token string, cookie *http.Cookie) *http.Response {
	t.Helper()

	form := url.Values{"username": {user}, "password": {password}, "next": {next}, "csrf": {token}}
	return postForm(t, app, form, cookie)
}

// postForm posts a login form body, whatever fields it carries.
func postForm(t *testing.T, app *fiber.App, form url.Values, cookie *http.Cookie) *http.Response {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, LoginPath, strings.NewReader(form.Encode()))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return do(t, app, req)
}

// write posts to the API with the cookies and headers given.
func write(t *testing.T, app *fiber.App, cookies []*http.Cookie, header map[string]string) *http.Response {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/api/servers", nil)
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return do(t, app, req)
}

// loginCookies logs in and returns the session and the rotated CSRF cookie: the
// pair a browser holds once it is past the form.
func loginCookies(t *testing.T, app *fiber.App) (*http.Cookie, *http.Cookie) {
	t.Helper()

	resp := login(t, app, testUser, testPassword, "/")
	var session, csrf *http.Cookie
	for _, cookie := range resp.Cookies() {
		switch {
		case cookie.Name == CookieName && cookie.Value != "":
			session = cookie
		case cookie.Name == CSRFCookieName && cookie.Value != "":
			csrf = cookie
		}
	}
	if session == nil || csrf == nil {
		t.Fatalf("a successful login set session=%v csrf=%v", session, csrf)
	}
	return session, csrf
}

// sessionCookie returns the session cookie a response sets, if any.
func sessionCookie(resp *http.Response) *http.Cookie {
	for _, cookie := range resp.Cookies() {
		if cookie.Name == CookieName && cookie.Value != "" {
			return cookie
		}
	}
	return nil
}

func body(t *testing.T, resp *http.Response) string {
	t.Helper()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPublicPathsNeedNoCredentials(t *testing.T) {
	app := newTestApp(t)

	if resp := get(t, app, StatusPath, nil, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("%s = %d, want 200", StatusPath, resp.StatusCode)
	}

	page := get(t, app, LoginPath, nil, nil)
	if page.StatusCode != http.StatusOK {
		t.Errorf("%s = %d, want 200", LoginPath, page.StatusCode)
	}
	html := body(t, page)
	for _, want := range []string{"AmneziaWG Web UI", `name="username"`, `name="password"`, "Sign in"} {
		if !strings.Contains(html, want) {
			t.Errorf("the login page does not contain %q", want)
		}
	}
	if got := page.Header.Get(fiber.HeaderCacheControl); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

// The login page is drawn in the panel's shell - the same top bar, card and
// controls as the panel after login and as amneziawg-controller's sign-in page -
// and its theme switch carries the nonce when the deployment sets one.
func TestLoginPageIsDrawnInThePanelsShell(t *testing.T) {
	app := newTestApp(t, WithNonce("bm9uY2U"))
	page := body(t, get(t, app, LoginPath, nil, nil))

	for _, want := range []string{
		`data-theme="dark"`,
		`class="shell signed-out"`,
		`class="topbar"`,
		`class="signin"`,
		`class="card"`,
		`id="theme"`,
		`class="filled"`,
		`nonce="bm9uY2U"`,
		`localStorage.getItem("theme")`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the login page does not contain %q", want)
		}
	}
	if !strings.Contains(page, `class="brand-sub"`) {
		t.Error("the login page has no brand pill in the top bar")
	}

	// Without a nonce the inline theme block is left out, so a page served
	// with no CSP is not carrying a script the browser cannot run anyway.
	plain := body(t, get(t, newTestApp(t), LoginPath, nil, nil))
	if strings.Contains(plain, "<script") {
		t.Error("the login page carries a script without a nonce")
	}
}

func TestUnloggedInNavigationIsRedirected(t *testing.T) {
	app := newTestApp(t)

	resp := get(t, app, "/", nil, nil)
	if resp.StatusCode != fiber.StatusSeeOther {
		t.Fatalf("GET / = %d, want 303", resp.StatusCode)
	}
	if got, want := resp.Header.Get(fiber.HeaderLocation), "/login?next=%2F"; got != want {
		t.Errorf("Location = %q, want %q", got, want)
	}
	// The browser must not be offered a native credential prompt.
	if got := resp.Header.Get(fiber.HeaderWWWAuthenticate); got != "" {
		t.Errorf("WWW-Authenticate = %q, want none", got)
	}

	// A deep link survives the trip through the login page.
	resp = get(t, app, "/servers?tab=clients", nil, nil)
	if got, want := resp.Header.Get(fiber.HeaderLocation), "/login?next=%2Fservers%3Ftab%3Dclients"; got != want {
		t.Errorf("Location = %q, want %q", got, want)
	}
}

func TestUnloggedInAPIIsUnauthorized(t *testing.T) {
	app := newTestApp(t)

	resp := get(t, app, "/api/system/status", nil, nil)
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("GET /api/system/status = %d, want 401", resp.StatusCode)
	}

	var payload map[string]string
	if err := json.Unmarshal([]byte(body(t, resp)), &payload); err != nil {
		t.Fatalf("the 401 is not JSON: %v", err)
	}
	if payload["error"] == "" {
		t.Error("the 401 carries no error message")
	}

	// A page asked for as data is answered as data, not with a redirect.
	resp = get(t, app, "/", nil, map[string]string{fiber.HeaderAccept: fiber.MIMEApplicationJSON})
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Errorf("GET / with Accept: application/json = %d, want 401", resp.StatusCode)
	}
}

func TestLoginSetsTheSession(t *testing.T) {
	app := newTestApp(t)

	resp := login(t, app, testUser, testPassword, "/servers?tab=clients")
	if resp.StatusCode != fiber.StatusSeeOther {
		t.Fatalf("POST /login = %d, want 303", resp.StatusCode)
	}
	if got, want := resp.Header.Get(fiber.HeaderLocation), "/servers?tab=clients"; got != want {
		t.Errorf("Location = %q, want %q", got, want)
	}

	cookie := sessionCookie(resp)
	if cookie == nil {
		t.Fatal("a successful login sets no session cookie")
	}
	if !cookie.HttpOnly {
		t.Error("the session cookie is not HttpOnly")
	}
	if cookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("SameSite = %v, want Strict", cookie.SameSite)
	}
	if cookie.Path != "/" {
		t.Errorf("Path = %q, want /", cookie.Path)
	}

	// The cookie is what the panel was waiting for.
	if resp := get(t, app, "/", cookie, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("GET / with the session = %d, want 200", resp.StatusCode)
	}
	if resp := get(t, app, "/api/system/status", cookie, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("GET /api/system/status with the session = %d, want 200", resp.StatusCode)
	}
}

func TestLoginRejectsWrongCredentials(t *testing.T) {
	app := newTestApp(t)

	for name, pair := range map[string][2]string{
		"password": {testUser, "wrong"},
		"user":     {"root", testPassword},
		"both":     {"root", "wrong"},
		"empty":    {"", ""},
	} {
		resp := login(t, app, pair[0], pair[1], "/")
		if resp.StatusCode != fiber.StatusUnauthorized {
			t.Errorf("%s: POST /login = %d, want 401", name, resp.StatusCode)
		}
		if cookie := sessionCookie(resp); cookie != nil {
			t.Errorf("%s: a rejected login set a session cookie", name)
		}
		if !strings.Contains(body(t, resp), "Incorrect username or password.") {
			t.Errorf("%s: the page does not report the failure", name)
		}
	}
}

func TestLoginDoesNotRedirectOffTheHost(t *testing.T) {
	app := newTestApp(t)

	for _, next := range []string{"//evil.example", "https://evil.example/x", "/\\evil.example"} {
		resp := login(t, app, testUser, testPassword, next)
		if got := resp.Header.Get(fiber.HeaderLocation); got != "/" {
			t.Errorf("next=%q: Location = %q, want /", next, got)
		}
	}
}

func TestLoginPageSendsTheLoggedInOn(t *testing.T) {
	app := newTestApp(t)

	cookie := sessionCookie(login(t, app, testUser, testPassword, "/"))
	if cookie == nil {
		t.Fatal("no session cookie")
	}

	resp := get(t, app, LoginPath, cookie, nil)
	if resp.StatusCode != fiber.StatusSeeOther {
		t.Errorf("GET /login while logged in = %d, want 303", resp.StatusCode)
	}
	if got := resp.Header.Get(fiber.HeaderLocation); got != "/" {
		t.Errorf("Location = %q, want /", got)
	}
}

func TestLogoutClearsTheSession(t *testing.T) {
	app := newTestApp(t)

	resp := get(t, app, LogoutPath, nil, nil)
	if resp.StatusCode != fiber.StatusSeeOther {
		t.Fatalf("GET /logout = %d, want 303", resp.StatusCode)
	}
	if got := resp.Header.Get(fiber.HeaderLocation); got != LoginPath {
		t.Errorf("Location = %q, want %s", got, LoginPath)
	}

	var cleared bool
	for _, cookie := range resp.Cookies() {
		if cookie.Name == CookieName && cookie.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Error("logout does not delete the session cookie")
	}
}

func TestBasicAuthStillWorksForScripts(t *testing.T) {
	app := newTestApp(t)

	header := map[string]string{
		fiber.HeaderAuthorization: "Basic " + base64Std(testUser+":"+testPassword),
	}
	if resp := get(t, app, "/api/system/status", nil, header); resp.StatusCode != http.StatusOK {
		t.Errorf("basic auth on the API = %d, want 200", resp.StatusCode)
	}

	// A wrong password in the header is no better than no header at all.
	header[fiber.HeaderAuthorization] = "Basic " + base64Std(testUser+":wrong")
	if resp := get(t, app, "/api/system/status", nil, header); resp.StatusCode != fiber.StatusUnauthorized {
		t.Errorf("wrong basic auth on the API = %d, want 401", resp.StatusCode)
	}
	if resp := get(t, app, "/api/system/status", nil, map[string]string{
		fiber.HeaderAuthorization: "Basic !!!",
	}); resp.StatusCode != fiber.StatusUnauthorized {
		t.Errorf("a malformed Authorization header = %d, want 401", resp.StatusCode)
	}
}

// The session cookie is attached to anything that asks, which is what a write
// forged on another site relies on. The token in the second cookie is what an
// attacker's page can cause to be sent but not read, so a write without it is
// not the panel's.
func TestWriteNeedsTheToken(t *testing.T) {
	app := newTestApp(t)
	session, csrf := loginCookies(t, app)

	if resp := write(t, app, []*http.Cookie{session}, nil); resp.StatusCode != fiber.StatusForbidden {
		t.Errorf("a write with the session and no token = %d, want 403", resp.StatusCode)
	}

	// A token that is not the one in the cookie is no better than none.
	resp := write(t, app, []*http.Cookie{session, csrf}, map[string]string{CSRFHeader: "not-the-token"})
	if resp.StatusCode != fiber.StatusForbidden {
		t.Errorf("a write with a forged token = %d, want 403", resp.StatusCode)
	}

	// A token with no session is a request from nowhere: it is answered as
	// one, before the token is even looked at.
	resp = write(t, app, nil, map[string]string{CSRFHeader: csrf.Value})
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Errorf("a write with a token and no session = %d, want 401", resp.StatusCode)
	}

	resp = write(t, app, []*http.Cookie{session, csrf}, map[string]string{CSRFHeader: csrf.Value})
	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("a write with the right token = %d, want 200", resp.StatusCode)
	}
}

// A request that proves itself with an Authorization header is not ambient: no
// browser attaches one on its own, so "curl -u" keeps working without a token.
func TestWriteWithBasicAuthNeedsNoToken(t *testing.T) {
	app := newTestApp(t)

	header := map[string]string{
		fiber.HeaderAuthorization: "Basic " + base64Std(testUser+":"+testPassword),
	}
	if resp := write(t, app, nil, header); resp.StatusCode != http.StatusOK {
		t.Errorf("a write with basic auth = %d, want 200", resp.StatusCode)
	}
}

// A form posted from somewhere else carries no token and no cookie, and must
// not log anybody in: that is the whole of login CSRF.
func TestLoginFormNeedsTheToken(t *testing.T) {
	app := newTestApp(t)

	token, cookie := csrfToken(t, app)

	cases := map[string]struct {
		token  string
		cookie *http.Cookie
	}{
		"no token":         {"", cookie},
		"wrong token":      {"not-the-token", cookie},
		"token, no cookie": {token, nil},
		"wrong cookie":     {token, &http.Cookie{Name: CSRFCookieName, Value: "other"}},
	}

	for name, tc := range cases {
		resp := postLogin(t, app, testUser, testPassword, "/", tc.token, tc.cookie)
		if resp.StatusCode != fiber.StatusSeeOther {
			t.Errorf("%s: POST /login = %d, want 303", name, resp.StatusCode)
		}
		if cookie := sessionCookie(resp); cookie != nil {
			t.Errorf("%s: a form without a valid token set a session", name)
		}
	}

	// The form the page handed out does work, token and cookie together.
	if resp := postLogin(t, app, testUser, testPassword, "/", token, cookie); sessionCookie(resp) == nil {
		t.Error("the form the page handed out does not log in")
	}
}

// The token is replaced when the session starts: a value that was handed out
// before the login had a chance to be fixed.
func TestLoginRotatesTheToken(t *testing.T) {
	app := newTestApp(t)

	before, _ := csrfToken(t, app)
	resp := login(t, app, testUser, testPassword, "/")

	for _, cookie := range resp.Cookies() {
		if cookie.Name == CSRFCookieName {
			if cookie.Value == "" || cookie.Value == before {
				t.Errorf("the CSRF token was not rotated: %q", cookie.Value)
			}
			return
		}
	}
	t.Error("a successful login set no CSRF cookie")
}

// The token cookie is meant to be read by the page - that is the whole
// mechanism - and it is not a credential on its own.
func TestCSRFCookieIsReadableByThePage(t *testing.T) {
	app := newTestApp(t)

	resp := get(t, app, LoginPath, nil, nil)
	for _, cookie := range resp.Cookies() {
		if cookie.Name != CSRFCookieName {
			continue
		}
		if cookie.HttpOnly {
			t.Error("the CSRF cookie is HttpOnly: the page cannot echo what it cannot read")
		}
		if cookie.SameSite != http.SameSiteLaxMode {
			t.Errorf("SameSite = %v, want Lax", cookie.SameSite)
		}
		return
	}
	t.Fatal("no CSRF cookie")
}

// Secure is off by default behind a TLS proxy, which is why it has to be
// possible to force it on - and off again for a deployment on plain HTTP.
func TestSecureCookiePolicy(t *testing.T) {
	t.Run("forced on", func(t *testing.T) {
		app := newTestApp(t, WithSecureCookies(config.SecureOn))

		session, csrf := loginCookies(t, app)
		if !csrf.Secure {
			t.Error("the CSRF cookie is not Secure")
		}
		if !session.Secure {
			t.Error("the session cookie is not Secure")
		}
	})

	t.Run("auto reads X-Forwarded-Proto", func(t *testing.T) {
		app := newTestApp(t, WithSecureCookies(config.SecureAuto))

		req := httptest.NewRequest(http.MethodGet, LoginPath, nil)
		req.Header.Set(fiber.HeaderXForwardedProto, "https")
		resp := do(t, app, req)

		var seen bool
		for _, cookie := range resp.Cookies() {
			if cookie.Name == CSRFCookieName {
				seen = true
				if !cookie.Secure {
					t.Error("a request a proxy reported as https set a cookie without Secure")
				}
			}
		}
		if !seen {
			t.Fatal("no CSRF cookie")
		}
	})

	t.Run("forced off", func(t *testing.T) {
		app := newTestApp(t, WithSecureCookies(config.SecureOff))

		req := httptest.NewRequest(http.MethodGet, LoginPath, nil)
		req.Header.Set(fiber.HeaderXForwardedProto, "https")
		resp := do(t, app, req)

		for _, cookie := range resp.Cookies() {
			if cookie.Name == CSRFCookieName && cookie.Secure {
				t.Error("Secure was pinned off and the cookie is still Secure")
			}
		}
	})
}

// With auditing on, a login, a rejected login and a change each leave a line
// behind - and a read does not, because a panel polls every 30 seconds.
func TestAuditRecordsLoginsAndChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")

	app := newTestApp(t, WithAudit(audit.New(true, path, 0)))

	login(t, app, testUser, "wrong", "/")
	postLogin(t, app, testUser, testPassword, "/", "", nil) // rejected: no token
	session, csrf := loginCookies(t, app)
	write(t, app, []*http.Cookie{session, csrf}, map[string]string{CSRFHeader: csrf.Value})
	get(t, app, "/api/system/status", session, nil)
	get(t, app, LogoutPath, session, nil)

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no audit log: %v", err)
	}

	counts := map[string]int{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		var event audit.Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("audit line %q is not JSON: %v", line, err)
		}
		if event.IP == "" {
			t.Errorf("%s: no address recorded", event.Event)
		}
		if event.Time.IsZero() {
			t.Errorf("%s: no time recorded", event.Event)
		}
		counts[event.Event]++
	}

	for event, want := range map[string]int{
		audit.EventLoginFailed:  1,
		audit.EventCSRFRejected: 1,
		audit.EventLogin:        1,
		audit.EventChange:       1,
		audit.EventLogout:       1,
	} {
		if counts[event] != want {
			t.Errorf("%s: recorded %d times, want %d (all: %v)", event, counts[event], want, counts)
		}
	}
}

// Off is the default, and off has to cost nothing: a nil log takes every
// Record and does not create a file.
func TestAuditIsOffByDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	app := newTestApp(t, WithAudit(audit.New(false, path, 0)))

	loginCookies(t, app)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("a disabled audit log created %s", path)
	}
}

// The health check is asked by docker every 30 seconds and keeps nothing, and
// a visitor who has not logged in has nothing to echo a token with: neither
// gets a cookie. The login page is the exception - its form needs one.
func TestPublicPathsSetNoCookie(t *testing.T) {
	app := newTestApp(t)

	for _, cookie := range get(t, app, StatusPath, nil, nil).Cookies() {
		t.Errorf("%s set the cookie %q", StatusPath, cookie.Name)
	}

	cookies := get(t, app, LoginPath, nil, nil).Cookies()
	if len(cookies) != 1 || cookies[0].Name != CSRFCookieName {
		t.Errorf("GET %s set %v, want the CSRF cookie alone", LoginPath, cookies)
	}
}

// The limiter is off unless asked for, and on it answers the sixth attempt
// with 429 - from the form, from the API and from a basic-auth header alike,
// so moving to another door does not reset the count.
func TestLoginRateLimitAnswers429(t *testing.T) {
	app := newTestApp(t, WithLoginRateLimit(true))

	for i := range 5 {
		if resp := login(t, app, testUser, "wrong"+strconv.Itoa(i), "/"); resp.StatusCode != fiber.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i+1, resp.StatusCode)
		}
	}

	resp := login(t, app, testUser, testPassword, "/")
	if resp.StatusCode != fiber.StatusTooManyRequests {
		t.Fatalf("the sixth attempt = %d, want 429", resp.StatusCode)
	}
	if got := resp.Header.Get(fiber.HeaderRetryAfter); got == "" {
		t.Error("the 429 carries no Retry-After")
	}
	// The page says the address is blocked, not that the password is wrong:
	// the second would send the operator looking for a typo that is not there.
	if page := body(t, resp); !strings.Contains(page, "Too many failed logins") {
		t.Errorf("the 429 does not explain itself: %.200s", page)
	}
	if page := body(t, login(t, app, testUser, testPassword, "/")); strings.Contains(page, "Incorrect username") {
		t.Error("a blocked address was told its password was wrong")
	}

	if resp := get(t, app, "/api/system/status", nil, nil); resp.StatusCode != fiber.StatusTooManyRequests {
		t.Errorf("the API from a blocked address = %d, want 429", resp.StatusCode)
	}
	if resp := write(t, app, nil, map[string]string{
		fiber.HeaderAuthorization: "Basic " + base64Std(testUser+":wrong"),
	}); resp.StatusCode != fiber.StatusTooManyRequests {
		t.Errorf("basic auth from a blocked address = %d, want 429", resp.StatusCode)
	}
}

// Off is the default: a wrong password is 401 every time, however many.
func TestLoginRateLimitIsOffByDefault(t *testing.T) {
	app := newTestApp(t)

	for i := range 10 {
		if resp := login(t, app, testUser, "wrong"+strconv.Itoa(i), "/"); resp.StatusCode != fiber.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i+1, resp.StatusCode)
		}
	}
}

// Two logins in the same second are two different sessions, and a token minted
// before the nonce existed is still accepted: an upgrade must not log anybody
// out.
func TestSessionsAreDistinctAndLegacyTokensSurvive(t *testing.T) {
	a := newTestAuth()
	now := time.Unix(testNow, 0)

	first, second := testIssue(a, now), testIssue(a, now)
	if first == second {
		t.Error("two logins in the same second produced the same token")
	}

	payload := testUser + "|" + strconv.FormatInt(now.Add(SessionTTL).Unix(), 10)
	legacy := base64url(payload) + "." + a.sign(payload)
	if !testSessionValid(a, legacy, now) {
		t.Error("a token without the nonce was rejected")
	}
}

// Behind a proxy every request arrives from the proxy, so the limiter has to
// count the forwarded address - or it is one bucket for the whole internet.
func TestRateLimitFollowsTheForwardedAddressWhenTrusted(t *testing.T) {
	app := newTestApp(t, WithLoginRateLimit(true), WithTrustProxy(true))

	attempt := func(forwarded, password string) *http.Response {
		t.Helper()
		token, cookie := csrfToken(t, app)
		form := url.Values{"username": {testUser}, "password": {password}, "next": {"/"}, "csrf": {token}}
		req := httptest.NewRequest(http.MethodPost, LoginPath, strings.NewReader(form.Encode()))
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
		req.Header.Set(fiber.HeaderXForwardedFor, forwarded)
		req.AddCookie(cookie)
		return do(t, app, req)
	}

	for i := range 5 {
		if resp := attempt("203.0.113.7", "wrong"+strconv.Itoa(i)); resp.StatusCode != fiber.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i+1, resp.StatusCode)
		}
	}
	if resp := attempt("203.0.113.7", testPassword); resp.StatusCode != fiber.StatusTooManyRequests {
		t.Errorf("the blocked address = %d, want 429", resp.StatusCode)
	}
	// Somebody else behind the same proxy is somebody else.
	if resp := attempt("198.51.100.9", testPassword); resp.StatusCode != fiber.StatusSeeOther {
		t.Errorf("another forwarded address = %d, want 303", resp.StatusCode)
	}
}

// A header nobody vouches for is not an address: with the proxy untrusted, a
// guesser cannot pick a new one per attempt and walk past the limiter.
func TestForwardedAddressIsIgnoredWithoutTrustProxy(t *testing.T) {
	app := newTestApp(t, WithLoginRateLimit(true))

	attempt := func(forwarded, password string) *http.Response {
		t.Helper()
		token, cookie := csrfToken(t, app)
		form := url.Values{"username": {testUser}, "password": {password}, "next": {"/"}, "csrf": {token}}
		req := httptest.NewRequest(http.MethodPost, LoginPath, strings.NewReader(form.Encode()))
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
		req.Header.Set(fiber.HeaderXForwardedFor, forwarded)
		req.AddCookie(cookie)
		return do(t, app, req)
	}

	for i := range 5 {
		attempt("203.0.113."+strconv.Itoa(i), "wrong"+strconv.Itoa(i))
	}
	if resp := attempt("198.51.100.9", testPassword); resp.StatusCode != fiber.StatusTooManyRequests {
		t.Errorf("a new header per attempt walked past the limiter: %d, want 429", resp.StatusCode)
	}
}

// A spoofed leading entry in an appended X-Forwarded-For must not give the
// guesser a fresh limiter bucket: only a single forwarded address is trusted.
func TestTrustProxyIgnoresMultipleForwardedEntries(t *testing.T) {
	app := newTestApp(t, WithLoginRateLimit(true), WithTrustProxy(true))

	attempt := func(forwarded, password string) *http.Response {
		t.Helper()
		token, cookie := csrfToken(t, app)
		form := url.Values{"username": {testUser}, "password": {password}, "next": {"/"}, "csrf": {token}}
		req := httptest.NewRequest(http.MethodPost, LoginPath, strings.NewReader(form.Encode()))
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
		if forwarded != "" {
			req.Header.Set(fiber.HeaderXForwardedFor, forwarded)
		}
		req.AddCookie(cookie)
		return do(t, app, req)
	}
	for i := range 5 {
		if resp := attempt("203.0.113.7, 198.51.100.9", "wrong"+strconv.Itoa(i)); resp.StatusCode != fiber.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i+1, resp.StatusCode)
		}
	}
	if resp := attempt("", testPassword); resp.StatusCode != fiber.StatusTooManyRequests {
		t.Errorf("multi-entry header walked past the limiter: %d, want 429", resp.StatusCode)
	}
}

// A built-in login name containing "|" gets the encoded v1 payload instead of
// the legacy delimiter format, so admin choice does not lock the operator out
// of every session.
func TestBuiltinNameWithPipeKeepsSession(t *testing.T) {
	a := New(fixedUser("pipe|admin"), testStore(testHash))
	now := time.Unix(testNow, 0)
	token := testIssue(a, now)
	principal, ok := a.sessionPrincipal(token, now)
	if !ok || !principal.Builtin || principal.Username != "pipe|admin" {
		t.Fatalf("session for a built-in name with a pipe = %+v, ok=%v", principal, ok)
	}
}

// An overlong username is refused before verification and only a bounded form
// reaches the audit log.
func TestOverlongLoginUsernameIsBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	app := newTestApp(t, WithAudit(audit.New(true, path, 0)))
	token, cookie := csrfToken(t, app)
	long := strings.Repeat("x", 4096)
	form := url.Values{"username": {long}, "password": {"wrong"}, "next": {"/"}, "csrf": {token}}
	req := httptest.NewRequest(http.MethodPost, LoginPath, strings.NewReader(form.Encode()))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
	req.AddCookie(cookie)
	if resp := do(t, app, req); resp.StatusCode != fiber.StatusUnauthorized {
		t.Errorf("overlong username status = %d, want 401", resp.StatusCode)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var event audit.Event
	if err := json.Unmarshal(bytes.TrimSpace(data), &event); err != nil {
		t.Fatalf("audit line: %v (%s)", err, data)
	}
	if len(event.User) > adminpw.MaxUserLength {
		t.Errorf("audit recorded %d username bytes, want at most %d", len(event.User), adminpw.MaxUserLength)
	}
}

// The session key is derived from the credentials in force, and the TOTP
// secret is one of them: replacing the secret has to retire the sessions
// signed under the old one, or an old cookie outlives the factor it was
// issued next to for up to twelve hours.
func TestChangingTheTOTPSecretEndsEverySession(t *testing.T) {
	first, err := totp.Parse(testTOTPSecret)
	if err != nil {
		t.Fatalf("totp.Parse: %v", err)
	}
	second, err := totp.Parse("JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP")
	if err != nil {
		t.Fatalf("totp.Parse(second): %v", err)
	}
	now := time.Unix(testNow, 0)

	issuer := New(fixedUser(testUser), testStore(testHash), WithTOTP(&first))
	issuer.now = func() time.Time { return now }
	token := testIssue(issuer, now)

	same := New(fixedUser(testUser), testStore(testHash), WithTOTP(&first))
	same.now = func() time.Time { return now }
	if !testSessionValid(same, token, now) {
		t.Error("the same secret rejected its own session")
	}

	changed := New(fixedUser(testUser), testStore(testHash), WithTOTP(&second))
	changed.now = func() time.Time { return now }
	if testSessionValid(changed, token, now) {
		t.Error("a session signed with the old TOTP secret is still accepted")
	}
}

// A blocked address is told to wait on the login page itself: the form would
// only invite another guess, and every guess costs the server a hash.
func TestBlockedAddressIsToldToWaitOnTheLoginPage(t *testing.T) {
	app := newTestApp(t, WithLoginRateLimit(true))

	for i := range 5 {
		if resp := login(t, app, testUser, "wrong"+strconv.Itoa(i), "/"); resp.StatusCode != fiber.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i+1, resp.StatusCode)
		}
	}

	resp := get(t, app, LoginPath, nil, nil)
	if resp.StatusCode != fiber.StatusTooManyRequests {
		t.Errorf("GET /login from a blocked address = %d, want 429", resp.StatusCode)
	}
	if resp.Header.Get(fiber.HeaderRetryAfter) == "" {
		t.Error("the blocked login page carries no Retry-After")
	}

	// A session that already exists keeps working: the limiter is consulted
	// only after the cookie, so an attacker sharing the address cannot lock
	// the operator out of the panel they are already in.
	_, guard := newTestAppAuth(t, WithLoginRateLimit(true))
	for range 5 {
		guard.limiter.fail("0.0.0.0")
	}
	cookie := &http.Cookie{Name: CookieName, Value: testIssue(guard, time.Unix(testNow, 0))}
	if resp := get(t, app, "/api/system/status", cookie, nil); resp.StatusCode != fiber.StatusOK {
		t.Errorf("an existing session from a blocked address = %d, want 200", resp.StatusCode)
	}
}
