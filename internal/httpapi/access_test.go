package httpapi

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/accounts"
	"amneziawg-web-ui/internal/adminpw"
	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/audit"
	"amneziawg-web-ui/internal/auth"
	"amneziawg-web-ui/internal/awg"
	"amneziawg-web-ui/internal/awg/awgtest"
	"amneziawg-web-ui/internal/config"
	"amneziawg-web-ui/internal/manager"
	"amneziawg-web-ui/internal/store"
)

// The fixed accounts every authorization test starts from. Each one exists to
// exercise one of the permission shapes the panel offers.
const (
	accSuper2      = "root2"
	accServerAdmin = "serveradmin"
	accEditorS1    = "editor-s1"
	accFeatureS2   = "feature-s2"
	accViewer      = "viewer"
	accViewerS1    = "viewer-s1"
	accPassword    = "an account password"
	accAdminPass   = "the built-in password"

	testAccountLinkSecret = "test-account-link-secret"
)

type accessFixture struct {
	app    *fiber.App
	mgr    *manager.Manager
	store  *accounts.Store
	guard  *auth.Auth
	byName map[string]accounts.User
}

// newAccessApp builds the production middleware chain around the real routes:
// guard, CSRF, RBAC, audit, then two test servers and the fixed accounts. It
// mirrors main.go's ordering so the tests exercise the checks the binary does.
func newAccessApp(t *testing.T, auditPath string) *accessFixture {
	t.Helper()

	dir := t.TempDir()
	conf1 := filepath.Join(dir, "wg-s1.conf")
	conf2 := filepath.Join(dir, "wg-s2.conf")
	for _, path := range []string{conf1, conf2} {
		if err := os.WriteFile(path, []byte("[Interface]\nPrivateKey = PRIV\nS1 = 50\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	st := store.New(filepath.Join(dir, "web_config.json"))
	cfg := &store.AppConfig{SchemaVersion: store.SchemaVersion, Servers: []api.Server{
		{
			ID: "s1", Name: "srv-one", Interface: "wg-test-absent-1", ConfigPath: conf1,
			ServerPrivateKey: "SERVERPRIV1", Subnet: "10.0.1.0/24", ServerIP: "10.0.1.1",
			MTU: 1280, Port: 54844, Status: "stopped", ObfuscationEnabled: true,
			ObfuscationParams: &api.ObfuscationParams{S1: 50, S2: 60, S3: 20, S4: 16, MTU: 1280},
			Clients:           []api.Client{},
		},
		{
			ID: "s2", Name: "srv-two", Interface: "wg-test-absent-2", ConfigPath: conf2,
			ServerPrivateKey: "SERVERPRIV2", Subnet: "10.0.2.0/24", ServerIP: "10.0.2.1",
			MTU: 1280, Port: 54846, Status: "stopped", ObfuscationEnabled: true,
			ObfuscationParams: &api.ObfuscationParams{S1: 50, S2: 60, S3: 20, S4: 16, MTU: 1280},
			Clients:           []api.Client{},
		},
	}}
	if err := st.Save(cfg); err != nil {
		t.Fatal(err)
	}

	run := awgtest.New()
	tools := awg.New(run)
	tools.ScriptsDir = filepath.Join(dir, "no-scripts")
	settings := config.Settings{
		WebUIPort: 54845, DefaultMTU: 1280, DefaultSubnet: "10.0.0.0/24", DefaultPort: 54844,
		DNSServers: []string{"8.8.8.8"}, EnableObfuscation: true,
		ConfigFile: st.Path(), WireguardConfigDir: dir,
		UsersFile:      filepath.Join(dir, accounts.FileName),
		AdminHashFile:  filepath.Join(dir, "admin.hash"),
		AdminUserFile:  filepath.Join(dir, "admin.user"),
		SetupTokenFile: filepath.Join(dir, "setup-pending"),
	}
	mgr, err := manager.New(settings, st, tools)
	if err != nil {
		t.Fatalf("manager.New: %v", err)
	}

	store, err := accounts.Open(settings.UsersFile)
	if err != nil {
		t.Fatalf("accounts.Open: %v", err)
	}
	inputs := []accounts.CreateInput{
		{Username: accSuper2, Password: accPassword, Role: accounts.RoleSuperAdmin},
		{Username: accServerAdmin, Password: accPassword, Role: accounts.RoleServerAdmin},
		{Username: accEditorS1, Password: accPassword, Role: accounts.RoleServerConfig, ServerIDs: []string{"s1"}},
		{Username: accFeatureS2, Password: accPassword, Role: accounts.RoleFeature, Permissions: []string{accounts.PermClientsCreate, accounts.PermClientsState}, ServerIDs: []string{"s2"}},
		{Username: accViewer, Password: accPassword, Role: accounts.RoleViewer},
		{Username: accViewerS1, Password: accPassword, Role: accounts.RoleViewer, ServerIDs: []string{"s1"}},
	}
	byName := map[string]accounts.User{}
	for _, in := range inputs {
		user, err := store.Create(in)
		if err != nil {
			t.Fatalf("create %s: %v", in.Username, err)
		}
		byName[user.Username] = user
	}

	primaryUsers, err := adminpw.OpenUser(settings.AdminUserFile, "admin")
	if err != nil {
		t.Fatal(err)
	}
	hash, err := adminpw.HashPassword(accAdminPass)
	if err != nil {
		t.Fatal(err)
	}
	primaryPW, _, err := adminpw.Open(settings.AdminHashFile, hash)
	if err != nil {
		t.Fatal(err)
	}

	var auditLog *audit.Log
	if auditPath != "" {
		auditLog = audit.New(true, auditPath, 0)
	}
	guard := auth.New(primaryUsers, primaryPW,
		auth.WithAccounts(store),
		auth.WithAudit(auditLog),
		auth.WithAccountLink(testAccountLinkSecret),
	)

	app := fiber.New(FiberConfig())
	app.Use(guard.Middleware())
	app.Use(guard.CSRF())
	app.Use(Authorize(auditLog))
	app.Use(audit.Middleware(auditLog))
	guard.Register(app)
	New(mgr, WithAccounts(store), WithAuth(guard), WithApp(app), WithAccountLink(testAccountLinkSecret)).RegisterRoutes(app)

	return &accessFixture{app: app, mgr: mgr, store: store, guard: guard, byName: byName}
}

// callBasic sends a request carrying a Basic credential - the script path,
// which is CSRF-exempt and resolves the same principal a browser session does.
func callBasic(t *testing.T, app *fiber.App, method, path, body, user, password string) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.SetBasicAuth(user, password)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, data
}

func basicAs(t *testing.T, app *fiber.App, method, path, body, user string) (int, []byte) {
	t.Helper()
	password := accPassword
	if user == "admin" {
		password = accAdminPass
	}
	return callBasic(t, app, method, path, body, user, password)
}

func (f *accessFixture) call(t *testing.T, method, path, body, user string) (int, []byte) {
	t.Helper()
	return basicAs(t, f.app, method, path, body, user)
}

func (f *accessFixture) wantStatus(t *testing.T, method, path, body, user string, want int) []byte {
	t.Helper()
	got, data := f.call(t, method, path, body, user)
	if got != want {
		t.Fatalf("%s %s as %s: status %d, want %d (body: %s)", method, path, user, got, want, data)
	}
	return data
}

func decodeJSON[T any](t *testing.T, data []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decoding %s: %v", data, err)
	}
	return out
}

func serverIDs(servers []api.Server) []string {
	ids := make([]string, 0, len(servers))
	for _, server := range servers {
		ids = append(ids, server.ID)
	}
	return ids
}

func TestViewerIsReadOnlyEverywhere(t *testing.T) {
	f := newAccessApp(t, "")

	me := decodeJSON[api.PrincipalView](t, f.wantStatus(t, "GET", "/api/me", "", accViewer, 200))
	if me.Role != accounts.RoleViewer || !me.AllServers || me.Builtin || len(me.Permissions) == 0 {
		t.Errorf("/api/me for viewer = %+v", me)
	}

	// Reads the viewer role includes.
	for _, path := range []string{
		"/api/servers", "/api/clients", "/api/traffic", "/api/settings",
		"/api/system/diagnostics", "/api/servers/s1/info", "/api/servers/s1/config",
		"/api/servers/s1/clients", "/api/system/status", "/api/version",
	} {
		f.wantStatus(t, "GET", path, "", accViewer, 200)
	}
	servers := decodeJSON[[]api.Server](t, f.wantStatus(t, "GET", "/api/servers", "", accViewer, 200))
	if got := serverIDs(servers); len(got) != 2 || got[0] != "s1" || got[1] != "s2" {
		t.Errorf("viewer sees servers %v, want both", got)
	}
	// Audit log access is allowed by the role (404 here only because the log
	// is off and the file does not exist).
	if got, _ := f.call(t, "GET", "/api/system/audit-log", "", accViewer); got == 403 {
		t.Error("viewer was refused the audit log")
	}

	// Every write is a 403, before the handler runs.
	writes := []struct{ method, path, body string }{
		{"PUT", "/api/servers/s1", `{"auto_start":false}`},
		{"DELETE", "/api/servers/s1", ""},
		{"POST", "/api/servers", `{"name":"x"}`},
		{"POST", "/api/servers/import", `{"config":"[Interface]"}`},
		{"POST", "/api/servers/s1/start", ""},
		{"POST", "/api/servers/s1/stop", ""},
		{"POST", "/api/servers/s1/clients", `{"name":"x"}`},
		{"DELETE", "/api/servers/s1/clients/c1", ""},
		{"PUT", "/api/servers/s1/clients/c1", `{"allowed_ips":"0.0.0.0/0"}`},
		{"PUT", "/api/servers/s1/clients/c1/allowed-ips", `{"allowed_ips":"0.0.0.0/0"}`},
		{"PUT", "/api/servers/s1/clients/c1/i-settings", `{"apply_i_settings":false}`},
		{"POST", "/api/servers/s1/clients/c1/suspend", ""},
		{"POST", "/api/servers/s1/clients/c1/activate", ""},
		{"POST", "/api/servers/s1/clients/c1/reset-traffic", ""},
		{"PUT", "/api/servers/s1/clients/c1/suspend-time", `{"suspend_at":""}`},
		{"PUT", "/api/settings", `{}`},
		{"POST", "/api/settings/webhook/test", `{}`},
		{"POST", "/api/system/refresh-ip", ""},
		{"POST", "/api/backup", `{"passphrase":"a long enough passphrase"}`},
		{"POST", "/api/backup/restore", ""},
		{"POST", "/api/users", `{"username":"x","password":"long enough","role":"viewer"}`},
		{"PUT", "/api/users/primary", `{}`},
		{"DELETE", "/api/users/primary", ""},
	}
	for _, w := range writes {
		f.wantStatus(t, w.method, w.path, w.body, accViewer, 403)
	}
	// The profiler is for installation managers: a viewer is refused before
	// routing, while a super administrator passes the check (and gets the
	// router's 404 here because this test app does not mount pprof).
	f.wantStatus(t, "GET", "/debug/pprof/", "", accViewer, 403)
	if got, _ := f.call(t, "GET", "/debug/pprof/", "", "admin"); got == 403 {
		t.Error("the super administrator was refused /debug/pprof")
	}
}

func TestScopedConfigEditorOnlyTouchesAssignedServer(t *testing.T) {
	f := newAccessApp(t, "")
	user := accEditorS1

	// Seed one client on the other server so the scoped list has something
	// it must leave out.
	f.wantStatus(t, "POST", "/api/servers/s2/clients", `{"name":"other-server-client"}`, "admin", 200)

	// Lists and counts are trimmed to s1.
	servers := decodeJSON[[]api.Server](t, f.wantStatus(t, "GET", "/api/servers", "", user, 200))
	if got := serverIDs(servers); len(got) != 1 || got[0] != "s1" {
		t.Fatalf("editor sees servers %v, want [s1]", got)
	}
	clients := decodeJSON[[]api.Client](t, f.wantStatus(t, "GET", "/api/clients", "", user, 200))
	for _, client := range clients {
		if client.ServerID != "s1" {
			t.Errorf("editor's client list includes %s from %s", client.ID, client.ServerID)
		}
	}
	status := decodeJSON[api.SystemStatus](t, f.wantStatus(t, "GET", "/api/system/status", "", user, 200))
	if status.TotalServers != 1 {
		t.Errorf("scoped status reports %d servers, want 1", status.TotalServers)
	}
	report := decodeJSON[api.Diagnostics](t, f.wantStatus(t, "GET", "/api/system/diagnostics", "", user, 200))
	if len(report.Servers) != 1 || report.Servers[0].ID != "s1" {
		t.Errorf("scoped diagnostics servers = %+v, want only s1", report.Servers)
	}
	for _, check := range report.Checks {
		if check.ID == "servers" || check.ID == "dns" || check.ID == "endpoint" {
			t.Errorf("scoped diagnostics carries the installation-wide %q check", check.ID)
		}
	}

	// Its own server: settings updates and client configuration work.
	f.wantStatus(t, "PUT", "/api/servers/s1", `{"auto_start":false}`, user, 200)
	added := decodeJSON[api.ClientResult](t, f.wantStatus(t, "POST", "/api/servers/s1/clients", `{"name":"s1-client"}`, user, 200))
	clientID := added.Client.ID
	f.wantStatus(t, "GET", "/api/servers/s1/clients/"+clientID+"/config-both", "", user, 200)
	f.wantStatus(t, "POST", "/api/servers/s1/clients/"+clientID+"/suspend", "", user, 200)
	f.wantStatus(t, "GET", "/api/system/iptables-test?server_id=s1", "", user, 200)
	clients = decodeJSON[[]api.Client](t, f.wantStatus(t, "GET", "/api/clients", "", user, 200))
	if len(clients) != 1 || clients[0].ID != clientID || clients[0].ServerID != "s1" {
		t.Errorf("scoped editor client list = %+v, want only %s on s1", clients, clientID)
	}

	// The other server is out of scope on every route, even where the
	// permission itself would allow the operation.
	for _, w := range []struct{ method, path, body string }{
		{"GET", "/api/servers/s2/info", ""},
		{"PUT", "/api/servers/s2", `{"auto_start":false}`},
		{"POST", "/api/servers/s2/start", ""},
		{"POST", "/api/servers/s2/clients", `{"name":"x"}`},
		{"GET", "/api/servers/s2/clients", ""},
		{"GET", "/api/servers/s2/config", ""},
		{"GET", "/api/servers/s2/config/download", ""},
		{"GET", "/api/system/iptables-test?server_id=s2", ""},
	} {
		f.wantStatus(t, w.method, w.path, w.body, user, 403)
	}

	// Operations the server_config role deliberately does not have, even on
	// its own server / any server.
	for _, w := range []struct{ method, path, body string }{
		{"DELETE", "/api/servers/s1", ""},
		{"POST", "/api/servers", `{"name":"new"}`},
		{"POST", "/api/servers/import", `{"config":"[Interface]"}`},
		{"POST", "/api/system/refresh-ip", ""},
		{"GET", "/api/settings", ""},
		{"PUT", "/api/settings", `{}`},
		{"POST", "/api/backup", `{"passphrase":"a long enough passphrase"}`},
		{"GET", "/api/users", ""},
		{"GET", "/api/system/audit-log", ""},
	} {
		f.wantStatus(t, w.method, w.path, w.body, user, 403)
	}
}

func TestUppercaseAPIPathCannotBypassAuthorization(t *testing.T) {
	f := newAccessApp(t, "")

	// Fiber used to route case-insensitively while Authorize checked the
	// lower-case /api/ prefix: a viewer sending /API/... skipped every rule.
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/API/servers/s1", `{"auto_start":true}`},
		{"GET", "/API/servers/s1/config", ""},
		{"POST", "/API/users", `{"username":"pwned","password":"long enough password","role":"super_admin"}`},
		{"POST", "/Api/servers/s1/start", ""},
		{"POST", "/MCP", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`},
	} {
		if got, body := f.call(t, tc.method, tc.path, tc.body, accViewer); got != 403 {
			t.Errorf("%s %s as viewer: status %d, want 403 (body: %s)", tc.method, tc.path, got, body)
		}
	}
	if _, ok := f.store.Find("pwned"); ok {
		t.Error("the uppercase user-create call created an account")
	}
}

func TestFeatureAccountUsesOnlyChosenFunctions(t *testing.T) {
	f := newAccessApp(t, "")
	user := accFeatureS2

	me := decodeJSON[api.PrincipalView](t, f.wantStatus(t, "GET", "/api/me", "", user, 200))
	if me.Role != accounts.RoleFeature || me.AllServers || len(me.ServerIDs) != 1 || me.ServerIDs[0] != "s2" {
		t.Errorf("/api/me for feature account = %+v", me)
	}
	for _, p := range me.Permissions {
		if p != accounts.PermServersView && p != accounts.PermClientsView && p != accounts.PermClientsCreate && p != accounts.PermClientsState {
			t.Errorf("feature account carries ungranted permission %q", p)
		}
	}

	servers := decodeJSON[[]api.Server](t, f.wantStatus(t, "GET", "/api/servers", "", user, 200))
	if got := serverIDs(servers); len(got) != 1 || got[0] != "s2" {
		t.Fatalf("feature account sees servers %v, want [s2]", got)
	}

	added := decodeJSON[api.ClientResult](t, f.wantStatus(t, "POST", "/api/servers/s2/clients", `{"name":"feature-client"}`, user, 200))
	if strings.Contains(added.Config, "PrivateKey") {
		t.Fatalf("a clients.create account without client_config.view received the new private key: %s", added.Config)
	}
	clientID := added.Client.ID
	f.wantStatus(t, "POST", "/api/servers/s2/clients/"+clientID+"/suspend", "", user, 200)
	f.wantStatus(t, "POST", "/api/servers/s2/clients/"+clientID+"/activate", "", user, 200)

	// Functions not chosen are refused.
	for _, w := range []struct{ method, path, body string }{
		{"PUT", "/api/servers/s2", `{"auto_start":false}`},
		{"PUT", "/api/servers/s2/clients/" + clientID, `{"allowed_ips":"0.0.0.0/0"}`},
		{"DELETE", "/api/servers/s2/clients/" + clientID, ""},
		{"GET", "/api/servers/s2/clients/" + clientID + "/config", ""},
		{"GET", "/api/servers/s2/clients/" + clientID + "/config-both", ""},
		{"GET", "/api/servers/s2/clients/" + clientID + "/link", ""},
		{"DELETE", "/api/servers/s2", ""},
		{"GET", "/api/settings", ""},
		{"GET", "/api/users", ""},
		{"GET", "/api/servers/s1/info", ""},
	} {
		f.wantStatus(t, w.method, w.path, w.body, user, 403)
	}
}

func TestClientUpdateCannotReadKeyOrResetTrafficWithoutItsPermission(t *testing.T) {
	f := newAccessApp(t, "")
	added := decodeJSON[api.ClientResult](t, f.wantStatus(t, "POST", "/api/servers/s2/clients",
		`{"name":"victim","traffic_limit":1000,"traffic_used":500}`, "admin", 200))
	if !strings.Contains(added.Config, "PrivateKey") {
		t.Fatal("the test setup did not render the new client's config")
	}
	id := added.Client.ID
	f.wantStatus(t, "PUT", "/api/servers/s2/clients/"+id, `{"traffic_used":500}`, "admin", 200)

	// A feature account with clients.update only: no client_config.view and
	// no clients.state.
	u := f.byName[accFeatureS2]
	perms := []string{accounts.PermClientsUpdate}
	if _, err := f.store.Update(u.ID, accounts.UpdateInput{Permissions: &perms}); err != nil {
		t.Fatal(err)
	}
	me := decodeJSON[api.PrincipalView](t, f.wantStatus(t, "GET", "/api/me", "", accFeatureS2, 200))
	if contains(me.Permissions, accounts.PermClientConfigView) || contains(me.Permissions, accounts.PermClientsState) {
		t.Fatalf("the test feature account has extra permissions: %v", me.Permissions)
	}

	check := func(path, body string) {
		t.Helper()
		raw := f.wantStatus(t, "PUT", path, body, accFeatureS2, 200)
		if strings.Contains(string(raw), "PrivateKey") || strings.Contains(string(raw), "PresharedKey") {
			t.Errorf("clients.update response carried key material: %s", raw)
		}
	}
	base := "/api/servers/s2/clients/" + id
	check(base, `{}`)
	check(base+"/allowed-ips", `{"allowed_ips":"0.0.0.0/0"}`)
	check(base+"/i-settings", `{"apply_i_settings":false}`)

	if got, _ := f.call(t, "PUT", "/api/servers/s2/clients/"+id, `{"traffic_used":0}`, accFeatureS2); got != 403 {
		t.Errorf("clients.update without clients.state changed traffic_used: status %d, want 403", got)
	}
	if before, _ := f.mgr.Client("s2", id); before.TrafficUsed != 500 {
		t.Errorf("traffic_used = %d after the refused write, want 500", before.TrafficUsed)
	}

	// Adding clients.state lets the same account use the counter.
	perms = []string{accounts.PermClientsUpdate, accounts.PermClientsState}
	if _, err := f.store.Update(u.ID, accounts.UpdateInput{Permissions: &perms}); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, "PUT", "/api/servers/s2/clients/"+id, `{"traffic_used":0}`, accFeatureS2, 200)
	if after, _ := f.mgr.Client("s2", id); after.TrafficUsed != 0 {
		t.Errorf("traffic_used = %d after clients.state reset, want 0", after.TrafficUsed)
	}
}

func TestServerAdminManagesServersButNotPanelWideSettings(t *testing.T) {
	f := newAccessApp(t, "")
	user := accServerAdmin

	f.wantStatus(t, "PUT", "/api/servers/s1", `{"auto_start":false}`, user, 200)
	f.wantStatus(t, "PUT", "/api/servers/s2", `{"auto_start":false}`, user, 200)
	added := decodeJSON[api.ClientResult](t, f.wantStatus(t, "POST", "/api/servers/s1/clients", `{"name":"admin-client"}`, user, 200))
	if added.Client == nil || added.Client.ID == "" {
		t.Fatal("server_admin could not add a client")
	}
	f.wantStatus(t, "GET", "/api/servers/s1/clients/"+added.Client.ID+"/config-both", "", user, 200)
	f.wantStatus(t, "DELETE", "/api/servers/s2", "", user, 200)
	servers := decodeJSON[[]api.Server](t, f.wantStatus(t, "GET", "/api/servers", "", user, 200))
	if got := serverIDs(servers); len(got) != 1 || got[0] != "s1" {
		t.Errorf("after delete, server_admin sees %v, want [s1]", got)
	}

	// Not the panel's settings, backups, audit log or accounts.
	for _, w := range []struct{ method, path, body string }{
		{"GET", "/api/settings", ""},
		{"PUT", "/api/settings", `{}`},
		{"POST", "/api/settings/webhook/test", `{}`},
		{"POST", "/api/backup", `{"passphrase":"a long enough passphrase"}`},
		{"POST", "/api/backup/restore", ""},
		{"GET", "/api/system/audit-log", ""},
		{"GET", "/api/users", ""},
		{"POST", "/api/users", `{"username":"x","password":"long enough","role":"viewer"}`},
	} {
		f.wantStatus(t, w.method, w.path, w.body, user, 403)
	}
}

func TestClientQRIsGatedByClientConfigView(t *testing.T) {
	f := newAccessApp(t, "")
	added := decodeJSON[api.ClientResult](t, f.wantStatus(t, "POST", "/api/servers/s2/clients", `{"name":"qr-client"}`, "admin", 200))
	id := added.Client.ID

	code, body := f.call(t, "GET", "/api/servers/s2/clients/"+id+"/qr.png", "", "admin")
	if code != 200 || len(body) < 8 || string(body[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("admin QR = status %d, %d bytes", code, len(body))
	}
	// accFeatureS2 can see clients and create/state them, but has no
	// client_config.view.
	f.wantStatus(t, "GET", "/api/servers/s2/clients/"+id+"/qr.png", "", accFeatureS2, 403)
}

func TestScopedViewerIsTrimmedToItsServer(t *testing.T) {
	f := newAccessApp(t, "")
	user := accViewerS1

	servers := decodeJSON[[]api.Server](t, f.wantStatus(t, "GET", "/api/servers", "", user, 200))
	if got := serverIDs(servers); len(got) != 1 || got[0] != "s1" {
		t.Errorf("scoped viewer sees servers %v, want [s1]", got)
	}
	f.wantStatus(t, "GET", "/api/servers/s2/info", "", user, 403)
	f.wantStatus(t, "GET", "/api/servers/s2/config", "", user, 403)
	f.wantStatus(t, "GET", "/api/servers/s1/config", "", user, 200)
	report := decodeJSON[api.Diagnostics](t, f.wantStatus(t, "GET", "/api/system/diagnostics", "", user, 200))
	if len(report.Servers) != 1 || report.Servers[0].ID != "s1" {
		t.Errorf("scoped viewer diagnostics = %+v, want only s1", report.Servers)
	}
	// Installation-wide read surfaces refuse a server-scoped viewer.
	f.wantStatus(t, "GET", "/api/settings", "", user, 403)
	f.wantStatus(t, "GET", "/api/system/audit-log", "", user, 403)
}

func TestSuperAdminsManageAccounts(t *testing.T) {
	f := newAccessApp(t, "")

	me := decodeJSON[api.PrincipalView](t, f.wantStatus(t, "GET", "/api/me", "", "admin", 200))
	if !me.Builtin || me.Role != accounts.RoleSuperAdmin || !contains(me.Permissions, accounts.PermUsersManage) {
		t.Errorf("built-in /api/me = %+v", me)
	}
	raw := f.wantStatus(t, "GET", "/api/users", "", "admin", 200)
	if strings.Contains(string(raw), "password_hash") || strings.Contains(string(raw), "$argon2id$") {
		t.Fatalf("user list carries a password hash: %s", raw)
	}
	users := decodeJSON[[]api.UserView](t, raw)
	if len(users) != 7 || users[0].ID != accounts.PrimaryUserID || !users[0].Builtin {
		t.Fatalf("user list = %+v, want primary + 6 managed accounts", users)
	}

	// A managed super administrator has the same account powers as the
	// built-in first administrator.
	createdRaw := f.wantStatus(t, "POST", "/api/users", `{
		"username":"newbie","password":"newbie password","role":"viewer"
	}`, accSuper2, 201)
	if strings.Contains(string(createdRaw), "password_hash") {
		t.Fatalf("created user response carries a password hash: %s", createdRaw)
	}
	created := decodeJSON[api.UserView](t, createdRaw)
	if created.ID == "" || created.ID == accounts.PrimaryUserID || !created.AllServers || created.Role != accounts.RoleViewer {
		t.Fatalf("created user = %+v", created)
	}
	f.wantStatus(t, "GET", "/api/users", "", accSuper2, 200)

	// The new account can sign in and is a full-scope read-only viewer.
	if got, _ := callBasic(t, f.app, "GET", "/api/me", "", "newbie", "newbie password"); got != 200 {
		t.Fatalf("new account login: %d, want 200", got)
	}

	// Role, permissions, scope and password change together; the account's
	// old password stops working and its new scope applies at once.
	updated := decodeJSON[api.UserView](t, f.wantStatus(t, "PUT", "/api/users/"+created.ID, `{
		"password":"updated password","role":"feature","permissions":["clients.create"],"server_ids":["s1"]
	}`, accSuper2, 200))
	if updated.Role != accounts.RoleFeature || len(updated.ServerIDs) != 1 || updated.ServerIDs[0] != "s1" || updated.AllServers {
		t.Fatalf("updated user = %+v", updated)
	}
	for _, p := range []string{accounts.PermServersView, accounts.PermClientsView, accounts.PermClientsCreate} {
		if !contains(updated.Permissions, p) {
			t.Errorf("updated permissions %v lack %q", updated.Permissions, p)
		}
	}
	if got, _ := callBasic(t, f.app, "GET", "/api/me", "", "newbie", "newbie password"); got != 401 {
		t.Errorf("old password after update: %d, want 401", got)
	}
	if got, _ := callBasic(t, f.app, "GET", "/api/me", "", "newbie", "updated password"); got != 200 {
		t.Errorf("new password after update: %d, want 200", got)
	}
	code, rawServers := callBasic(t, f.app, "GET", "/api/servers", "", "newbie", "updated password")
	if code != 200 {
		t.Fatalf("updated account listing servers: %d, want 200 (%s)", code, rawServers)
	}
	servers := decodeJSON[[]api.Server](t, rawServers)
	if got := serverIDs(servers); len(got) != 1 || got[0] != "s1" {
		t.Errorf("updated account sees servers %v, want [s1]", got)
	}

	// Disable, then delete: both take the credential away.
	f.wantStatus(t, "PUT", "/api/users/"+created.ID, `{"disabled":true}`, accSuper2, 200)
	if got, _ := callBasic(t, f.app, "GET", "/api/me", "", "newbie", "updated password"); got != 401 {
		t.Errorf("disabled account login: %d, want 401", got)
	}
	f.wantStatus(t, "DELETE", "/api/users/"+created.ID, "", accSuper2, 200)
	if got, _ := callBasic(t, f.app, "GET", "/api/me", "", "newbie", "updated password"); got != 401 {
		t.Errorf("deleted account login: %d, want 401", got)
	}

	// The built-in administrator is not editable through this API, and a
	// managed administrator cannot disable, demote or delete themselves.
	f.wantStatus(t, "PUT", "/api/users/"+accounts.PrimaryUserID, `{"password":"a new password"}`, "admin", 400)
	f.wantStatus(t, "DELETE", "/api/users/"+accounts.PrimaryUserID, "", "admin", 400)
	ownID := f.byName[accSuper2].ID
	f.wantStatus(t, "PUT", "/api/users/"+ownID, `{"disabled":true}`, accSuper2, 400)
	f.wantStatus(t, "PUT", "/api/users/"+ownID, `{"role":"viewer"}`, accSuper2, 400)
	f.wantStatus(t, "DELETE", "/api/users/"+ownID, "", accSuper2, 400)

	// Refusals from the account validator keep their status codes.
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"username":"admin","password":"long enough","role":"viewer"}`, 409},
		{`{"username":"VIEWER","password":"long enough","role":"viewer"}`, 409},
		{`{"username":"x1","password":"long enough","role":"feature","permissions":["users.manage"]}`, 400},
		{`{"username":"x7","password":"long enough","role":"feature","permissions":["backup.restore"]}`, 400},
		{`{"username":"x8","password":"long enough","role":"feature","permissions":["backup.create"]}`, 400},
		{`{"username":"x2","password":"long enough","role":"feature","permissions":[]}`, 400},
		{`{"username":"x3","password":"long enough","role":"server_config"}`, 400},
		{`{"username":"x4","password":"long enough","role":"viewer","server_ids":["missing"]}`, 400},
		{`{"username":"x5","password":"short","role":"viewer"}`, 400},
		{`{"username":"x6","password":"long enough","role":"root"}`, 400},
	} {
		f.wantStatus(t, "POST", "/api/users", tc.body, "admin", tc.want)
	}
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func TestPermissionDenialsLandInTheAuditLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	f := newAccessApp(t, path)

	f.wantStatus(t, "PUT", "/api/servers/s1", `{"auto_start":false}`, accViewer, 403)
	f.wantStatus(t, "PUT", "/api/servers/s1", `{"auto_start":false}`, "admin", 200)

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading audit log: %v", err)
	}
	var denied, changed bool
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var event audit.Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("audit line %q: %v", line, err)
		}
		switch {
		case event.Event == audit.EventPermissionDenied && event.User == accViewer && event.Method == "PUT" && event.Path == "/api/servers/s1" && event.Status == 403:
			denied = true
		case event.Event == audit.EventChange && event.User == "admin" && event.Method == "PUT" && event.Path == "/api/servers/s1" && event.Status == 200:
			changed = true
		}
	}
	if !denied {
		t.Errorf("no permission-denied line for the viewer's refused write:\n%s", raw)
	}
	if !changed {
		t.Errorf("no change line for the super administrator's accepted write:\n%s", raw)
	}
}

func TestOwnPasswordChangeEndsTheSession(t *testing.T) {
	f := newAccessApp(t, "")
	user := accViewer

	// Wrong current password is refused and leaves the old password working.
	f.wantStatus(t, "POST", "/api/me/password", `{"current_password":"wrong","new_password":"a new long password"}`, user, 403)
	if got, _ := callBasic(t, f.app, "GET", "/api/me", "", user, accPassword); got != 200 {
		t.Errorf("old password after refused change: %d, want 200", got)
	}
	f.wantStatus(t, "POST", "/api/me/password", `{"current_password":"`+accPassword+`","new_password":"a new long password"}`, user, 200)
	if got, _ := callBasic(t, f.app, "GET", "/api/me", "", user, accPassword); got != 401 {
		t.Errorf("old password after change: %d, want 401", got)
	}
	if got, _ := callBasic(t, f.app, "GET", "/api/me", "", user, "a new long password"); got != 200 {
		t.Errorf("new password after change: %d, want 200", got)
	}
	// The built-in administrator's password is outside this endpoint.
	f.wantStatus(t, "POST", "/api/me/password", `{"current_password":"`+accAdminPass+`","new_password":"a new long password"}`, "admin", 400)
}
