package auth

import (
	"net/http"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/accounts"
	"amneziawg-web-ui/internal/totp"
)

// testIssue and testSessionValid keep the existing tests written around the
// built-in administrator's token while session.go exposes only the principal-
// bearing functions production uses.
func testIssue(a *Auth, now time.Time) string {
	return a.issueFor(accounts.BuiltinPrincipal(a.users.User()), now)
}

func testSessionValid(a *Auth, token string, now time.Time) bool {
	_, ok := a.sessionPrincipal(token, now)
	return ok
}

func testAccountStore(t *testing.T) *accounts.Store {
	t.Helper()
	store, err := accounts.Open(filepath.Join(t.TempDir(), accounts.FileName))
	if err != nil {
		t.Fatalf("accounts.Open: %v", err)
	}
	return store
}

// A managed account signs in through the same form, receives a session that
// names its own role and scope, and is refused with the same 401 for a wrong
// password as the built-in administrator.
func TestManagedAccountLoginAndSession(t *testing.T) {
	store := testAccountStore(t)
	user, err := store.Create(accounts.CreateInput{
		Username: "viewer1", Password: "viewer password", Role: accounts.RoleViewer,
	})
	if err != nil {
		t.Fatal(err)
	}
	app, guard := newTestAppAuth(t, WithAccounts(store))

	resp := login(t, app, user.Username, "viewer password", "/")
	if resp.StatusCode != fiber.StatusSeeOther {
		t.Fatalf("managed login status = %d, want 303", resp.StatusCode)
	}
	cookie := sessionCookie(resp)
	if cookie == nil {
		t.Fatal("managed login issued no session cookie")
	}
	principal, ok := guard.sessionPrincipal(cookie.Value, time.Unix(testNow, 0))
	if !ok {
		t.Fatal("the cookie issued to a managed account does not verify")
	}
	if principal.Username != "viewer1" || principal.Role != accounts.RoleViewer || !principal.Has(accounts.PermAuditView) || principal.Has(accounts.PermServersDelete) || !principal.AllServers() {
		t.Errorf("session principal = %+v", principal)
	}
	if got := get(t, app, "/", cookie, nil); got.StatusCode != fiber.StatusOK {
		t.Errorf("panel with a managed session: %d, want 200", got.StatusCode)
	}

	// Basic authentication accepts the managed credential too.
	if got := get(t, app, "/", nil, map[string]string{"Authorization": "Basic " + base64Std("viewer1:viewer password")}); got.StatusCode != fiber.StatusOK {
		t.Errorf("managed Basic credential: %d, want 200", got.StatusCode)
	}

	// A wrong password is the ordinary failed login: 401, no cookie.
	wrong := login(t, app, "viewer1", "not the password", "/")
	if wrong.StatusCode != fiber.StatusUnauthorized || sessionCookie(wrong) != nil {
		t.Errorf("wrong managed password: status %d, cookie %v", wrong.StatusCode, sessionCookie(wrong))
	}
}

// A scoped account carries its server list in the session, and a role change
// or a disabled flag takes effect immediately: the account's next request is
// refused with the same 303 to the login page as an expired session.
func TestManagedAccountChangesEndItsSessions(t *testing.T) {
	store := testAccountStore(t)
	user, err := store.Create(accounts.CreateInput{
		Username: "editor", Password: "editor password", Role: accounts.RoleServerConfig,
		ServerIDs: []string{"s1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	app, guard := newTestAppAuth(t, WithAccounts(store))

	resp := login(t, app, "editor", "editor password", "/")
	cookie := sessionCookie(resp)
	if cookie == nil {
		t.Fatalf("login: status %d, no cookie", resp.StatusCode)
	}
	principal, ok := guard.sessionPrincipal(cookie.Value, time.Unix(testNow, 0))
	if !ok || !principal.CanAccessServer("s1") || principal.CanAccessServer("s2") {
		t.Fatalf("scoped principal = %+v, ok=%v", principal, ok)
	}

	// Changing the password ends the old cookie and accepts only the new
	// password, even though the old password was cached as verified moments
	// ago.
	newPassword := "a brand new password"
	if _, err := store.Update(user.ID, accounts.UpdateInput{Password: &newPassword}); err != nil {
		t.Fatal(err)
	}
	if got := get(t, app, "/", cookie, nil); got.StatusCode != fiber.StatusSeeOther {
		t.Errorf("old session after password change: %d, want 303", got.StatusCode)
	}
	if guard.Check("editor", "editor password") {
		t.Error("the old password still verifies after the update")
	}
	if !guard.Check("editor", newPassword) {
		t.Error("the new password does not verify")
	}

	// A fresh login, then disable: the cookie and Basic both stop.
	relogin := login(t, app, "editor", newPassword, "/")
	cookie = sessionCookie(relogin)
	if cookie == nil {
		t.Fatalf("relogin: status %d, no cookie", relogin.StatusCode)
	}
	disabled := true
	if _, err := store.Update(user.ID, accounts.UpdateInput{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	if got := get(t, app, "/", cookie, nil); got.StatusCode != fiber.StatusSeeOther {
		t.Errorf("disabled account's session: %d, want 303", got.StatusCode)
	}
	if got := get(t, app, "/api/system/status", nil, map[string]string{"Authorization": "Basic " + base64Std("editor:"+newPassword)}); got.StatusCode != fiber.StatusUnauthorized {
		t.Errorf("disabled account's Basic login: %d, want 401", got.StatusCode)
	}
	if got := login(t, app, "editor", newPassword, "/"); got.StatusCode != fiber.StatusUnauthorized {
		t.Errorf("disabled account's form login: %d, want 401", got.StatusCode)
	}

	// Re-enabling does not revive a cookie from before the disable: every
	// update advanced the session version.
	enabled := false
	if _, err := store.Update(user.ID, accounts.UpdateInput{Disabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	if got := get(t, app, "/", cookie, nil); got.StatusCode != fiber.StatusSeeOther {
		t.Errorf("pre-disable cookie came back after re-enabling: %d, want 303", got.StatusCode)
	}

	// Deleting the account ends everything it had.
	relogin = login(t, app, "editor", newPassword, "/")
	cookie = sessionCookie(relogin)
	if cookie == nil {
		t.Fatalf("login after re-enable: status %d, no cookie", relogin.StatusCode)
	}
	if err := store.Delete(user.ID); err != nil {
		t.Fatal(err)
	}
	if got := get(t, app, "/", cookie, nil); got.StatusCode != fiber.StatusSeeOther {
		t.Errorf("deleted account's session: %d, want 303", got.StatusCode)
	}
	if guard.Check("editor", newPassword) {
		t.Error("a deleted account still checks against the password store")
	}

	// Recreating the same username does not revive the deleted account's
	// cookie: session versions only move forward.
	if _, err := store.Create(accounts.CreateInput{Username: "editor", Password: "recreated password", Role: accounts.RoleViewer}); err != nil {
		t.Fatalf("recreate account: %v", err)
	}
	if got := get(t, app, "/", cookie, nil); got.StatusCode != fiber.StatusSeeOther {
		t.Errorf("deleted account's cookie was accepted by a recreated namesake: %d, want 303", got.StatusCode)
	}
	if got := login(t, app, "editor", "recreated password", "/"); got.StatusCode != fiber.StatusSeeOther || sessionCookie(got) == nil {
		t.Errorf("recreated account login: status %d, cookie %v", got.StatusCode, sessionCookie(got))
	}
}

// The built-in administrator still signs in when an account table is present,
// and the two namespaces do not shadow each other.
func TestBuiltinAdminStillWorksWithAccounts(t *testing.T) {
	store := testAccountStore(t)
	if _, err := store.Create(accounts.CreateInput{Username: "viewer1", Password: "viewer password", Role: accounts.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	app, guard := newTestAppAuth(t, WithAccounts(store))

	if got := login(t, app, testUser, testPassword, "/"); got.StatusCode != fiber.StatusSeeOther || sessionCookie(got) == nil {
		t.Fatalf("built-in login: status %d, cookie %v", got.StatusCode, sessionCookie(got))
	}
	if !guard.Check(testUser, testPassword) {
		t.Error("built-in credential failed with accounts configured")
	}
	if guard.Check("viewer1", testPassword) {
		t.Error("the built-in password opened the managed account")
	}
	principal, ok := guard.sessionPrincipal(testIssue(guard, time.Unix(testNow, 0)), time.Unix(testNow, 0))
	if !ok || !principal.Builtin || principal.Role != accounts.RoleSuperAdmin || !principal.Has(accounts.PermUsersManage) || !principal.AllServers() {
		t.Errorf("built-in session principal = %+v, ok=%v", principal, ok)
	}
}

// A managed credential is still subject to the second factor when one is
// configured: the password alone does not issue a cookie.
func TestManagedAccountNeedsTOTPWhenConfigured(t *testing.T) {
	store := testAccountStore(t)
	if _, err := store.Create(accounts.CreateInput{Username: "viewer1", Password: "viewer password", Role: accounts.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	key, err := totp.Parse(testTOTPSecret)
	if err != nil {
		t.Fatal(err)
	}
	app, _ := newTestAppAuth(t, WithAccounts(store), WithTOTP(&key))
	code := key.Code(time.Unix(testNow, 0))

	attempt := func(withCode bool) *http.Response {
		token, cookie := csrfToken(t, app)
		form := url.Values{"username": {"viewer1"}, "password": {"viewer password"}, "next": {"/"}, "csrf": {token}}
		if withCode {
			form.Set("totp", code)
		}
		return postForm(t, app, form, cookie)
	}
	if resp := attempt(false); resp.StatusCode != fiber.StatusUnauthorized || sessionCookie(resp) != nil {
		t.Fatalf("managed login without TOTP: status %d, cookie %v", resp.StatusCode, sessionCookie(resp))
	}
	if resp := attempt(true); resp.StatusCode != fiber.StatusSeeOther || sessionCookie(resp) == nil {
		t.Fatalf("managed login with TOTP: status %d, cookie %v", resp.StatusCode, sessionCookie(resp))
	}
}

// A managed username may contain the "|" the session payload uses: its v2
// payload base64url-encodes the name, so the separator is never ambiguous.
func TestManagedUsernameWithPipeKeepsWorking(t *testing.T) {
	store := testAccountStore(t)
	const name = "pipe|user"
	if _, err := store.Create(accounts.CreateInput{Username: name, Password: "pipe password", Role: accounts.RoleViewer}); err != nil {
		t.Fatalf("create pipe username: %v", err)
	}
	app, guard := newTestAppAuth(t, WithAccounts(store))
	resp := login(t, app, name, "pipe password", "/")
	cookie := sessionCookie(resp)
	if resp.StatusCode != fiber.StatusSeeOther || cookie == nil {
		t.Fatalf("login with pipe username: status %d, cookie %v", resp.StatusCode, cookie)
	}
	principal, ok := guard.sessionPrincipal(cookie.Value, time.Unix(testNow, 0))
	if !ok || principal.Username != name {
		t.Errorf("session principal for %q = %+v, ok=%v", name, principal, ok)
	}
	if got := get(t, app, "/api/system/status", nil, map[string]string{"Authorization": "Basic " + base64Std(name+":pipe password")}); got.StatusCode != fiber.StatusOK {
		t.Errorf("Basic login with pipe username: %d, want 200", got.StatusCode)
	}
}

// A built-in administrator whose login name starts with the managed payload
// prefix still uses the legacy token shape and keeps signing in.
func TestBuiltinNameStartingWithSessionPrefix(t *testing.T) {
	guard := New(fixedUser("v2"), testStore(testHash))
	guard.now = func() time.Time { return time.Unix(testNow, 0) }
	token := testIssue(guard, time.Unix(testNow, 0))
	principal, ok := guard.sessionPrincipal(token, time.Unix(testNow, 0))
	if !ok || !principal.Builtin || principal.Username != "v2" {
		t.Errorf("session for built-in %q = %+v, ok=%v", "v2", principal, ok)
	}
}
