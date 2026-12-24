package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mxschmitt/playwright-go"
)

// Multi-user accounts in the browser: the first administrator creates an
// account from the Users page, the new account signs in, and the panel only
// offers what that role and server scope allow. The backend refuses the rest
// (covered by internal/httpapi); these tests are about the page the operator
// actually sees.

func loginAs(t *testing.T, name, secret string) *app {
	t.Helper()
	a := newApp(t)
	a.submitLogin(name, secret)
	err := a.page.WaitForURL(baseURL+"/", playwright.PageWaitForURLOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   new(float64((30 * time.Second).Milliseconds())),
	})
	if err != nil {
		t.Fatalf("logging in as %q did not reach the panel: %v", name, err)
	}
	a.waitReady()
	return a
}

func TestUsersPageCreatesAViewerWhoSeesNoWrites(t *testing.T) {
	viewerName := "e2e-viewer"
	viewerSecret := "viewer-password-123"

	admin := newApp(t)
	admin.login()
	admin.open("/panel/users")

	if got := admin.text(".page-head h2"); got != "Users" {
		t.Fatalf("the Users page names %q", got)
	}
	if !admin.has("[data-nav='users']") {
		t.Fatal("the sidebar has no Users entry for the super administrator")
	}

	admin.click(".page-head .btn.filled")
	admin.fill("#field-username", viewerName)
	admin.fill("#field-password", viewerSecret)
	// The dialog opens on the View only role; selecting it explicitly also
	// proves the role control is wired.
	viewerRoles := []string{"viewer"}
	_, err := admin.page.Locator("#field-role").SelectOption(playwright.SelectOptionValues{Values: &viewerRoles})
	must(t, err)
	admin.click(".dialog .dialog-foot .btn.filled")
	admin.text(".snackbar.show")
	admin.waitFor("table.data tbody tr", 15*time.Second)
	if !strings.Contains(admin.text("table.data"), viewerName) {
		t.Fatalf("the new account is not in the user table:\n%s", admin.text("table.data"))
	}
	admin.noPageErrors()

	// The new account signs in through the same form, and the sidebar names it.
	viewer := loginAs(t, viewerName, viewerSecret)
	if got := viewer.text(".sidebar-foot .who"); got != viewerName {
		t.Errorf("the viewer's sidebar names %q, want %q", got, viewerName)
	}
	if count, err := viewer.page.Locator("#nav .nav-item").Count(); err != nil || count != 7 {
		t.Errorf("the viewer's sidebar holds %d entries, want 7 (%v)", count, err)
	}
	if viewer.has("[data-nav='users']") || viewer.has("[data-nav='backup']") {
		t.Error("the viewer's sidebar offers Users or Backup")
	}

	viewer.open("/panel/servers")
	if got := viewer.text(".page-head h2"); got != "Servers" {
		t.Fatalf("the viewer's Servers page names %q", got)
	}
	if viewer.has(".page-head .btn.filled") {
		t.Error("the viewer is offered a New server button")
	}
	// The one row action a viewer has is the read-only config view; no
	// Start/Stop, Edit, Add client or Delete entry appears in the menu.
	viewer.click("table.data tbody tr button")
	viewer.waitFor(".menu button", 15*time.Second)
	if entries := viewer.menuEntries(); len(entries) != 1 || !strings.Contains(entries[0], "Show config") {
		t.Errorf("the viewer's server menu = %v, want only Show config", entries)
	}
	must(t, viewer.page.Keyboard().Press("Escape"))

	// A server page is facts and Show config: no start/stop, add client, edit
	// or delete action.
	var servers []struct {
		ID      string `json:"id"`
		Clients []struct {
			ID       string `json:"id"`
			Imported bool   `json:"imported"`
		} `json:"clients"`
	}
	if err := json.Unmarshal(apiGet(t, "/api/servers"), &servers); err != nil || len(servers) == 0 {
		t.Fatalf("listing servers: %d servers, err=%v", len(servers), err)
	}
	viewer.open("/panel/servers/" + servers[0].ID)
	viewer.waitFor(".page-head .actions .btn", 15*time.Second)
	if count, err := viewer.page.Locator(".page-head .actions .btn").Count(); err != nil || count != 1 {
		t.Errorf("the viewer's server head carries %d buttons, want 1 (Show config only) (%v)", count, err)
	}
	if got := viewer.text(".page-head .actions .btn"); !strings.Contains(got, "Show config") {
		t.Errorf("the viewer's server head button reads %q, want Show config", got)
	}

	// A client row menu is config export only: no Edit, Reset traffic,
	// Suspend or Delete.
	clientServer := ""
	for _, server := range servers {
		for _, client := range server.Clients {
			if !client.Imported {
				clientServer = server.ID
				break
			}
		}
		if clientServer != "" {
			break
		}
	}
	if clientServer == "" {
		t.Fatal("no server with a non-imported client exists for the viewer test")
	}
	viewer.open("/panel/servers/" + clientServer)
	viewer.waitFor("table.data tbody tr button", 15*time.Second)
	viewer.click("table.data tbody tr button")
	viewer.waitFor(".menu button", 15*time.Second)
	entries := viewer.menuEntries()
	if len(entries) != 2 || !strings.Contains(entries[0], "QR / config") || !strings.Contains(entries[1], "Download .conf") {
		t.Errorf("the viewer's client menu = %v, want only QR / config and Download .conf", entries)
	}
	for _, entry := range entries {
		for _, forbidden := range []string{"Edit", "Delete", "Suspend", "Activate", "Reset traffic"} {
			if strings.Contains(entry, forbidden) {
				t.Errorf("the viewer's client menu offers %q", entry)
			}
		}
	}
	must(t, viewer.page.Keyboard().Press("Escape"))

	// Notifications shows the stored webhook read-only: fields disabled, no
	// Save or Send test.
	viewer.open("/panel/notifications")
	if got := viewer.text(".page-head h2"); got != "Notifications" {
		t.Fatalf("the viewer's Notifications page names %q", got)
	}
	if disabled, err := viewer.page.Locator("#field-webhook").IsDisabled(); err != nil || !disabled {
		t.Errorf("the viewer's webhook field is not disabled: disabled=%v err=%v", disabled, err)
	}
	if count, err := viewer.page.Locator(".card-head .btn").Count(); err != nil || count != 0 {
		t.Errorf("the viewer's Notifications card carries %d action buttons, want 0 (%v)", count, err)
	}

	// Typing a URL the role excludes lands on the forbidden page, not a
	// broken view or a snackbar.
	for _, path := range []string{"/panel/users", "/panel/backup"} {
		viewer.open(path)
		if got := viewer.text("#view-title"); got != "No access" {
			t.Errorf("%s: page title = %q, want No access", path, got)
		}
		if !strings.Contains(viewer.text(".empty"), "do not have access") {
			t.Errorf("%s: forbidden page does not explain the refusal:\n%s", path, viewer.text(".empty"))
		}
	}
	viewer.noPageErrors()
}

func TestScopedEditorOnlySeesItsServer(t *testing.T) {
	var servers []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(apiGet(t, "/api/servers"), &servers); err != nil {
		t.Fatal(err)
	}
	if len(servers) < 2 {
		t.Fatalf("the suite expects at least two servers by now, has %d", len(servers))
	}
	scoped := servers[0]
	name := "e2e-editor"
	secret := "editor-password-123"
	// Make the run repeatable when the shared test instance was not reset.
	cleanupUser(t, name)
	status := apiPost(t, "/api/users", map[string]any{
		"username":   name,
		"password":   secret,
		"role":       "server_config",
		"server_ids": []string{scoped.ID},
	})
	if status != http.StatusCreated {
		t.Fatalf("creating the scoped editor: HTTP %d", status)
	}

	editor := loginAs(t, name, secret)
	if editor.has("[data-nav='users']") || editor.has("[data-nav='notifications']") || editor.has("[data-nav='backup']") {
		t.Error("the scoped editor's sidebar offers a page its role excludes")
	}
	if editor.has("[data-nav='servers']") == false {
		t.Error("the scoped editor has no Servers page")
	}

	editor.open("/panel/servers")
	rows := editor.page.Locator("table.data tbody tr.clickable")
	if count, err := rows.Count(); err != nil || count != 1 {
		t.Fatalf("the scoped editor's server table has %d rows, want 1 (%v)", count, err)
	}
	if got := editor.text("table.data tbody tr.clickable"); !strings.Contains(got, scoped.Name) {
		t.Errorf("the scoped editor's one row is %q, want %q", got, scoped.Name)
	}
	if editor.has(".page-head .btn.filled") {
		t.Error("the scoped editor is offered a New server button")
	}

	editor.open("/panel/servers/" + scoped.ID)
	editor.waitFor(".page-head .actions .btn", 15*time.Second)
	for _, label := range []string{"Add client", "Show config"} {
		if count, err := editor.page.Locator(fmt.Sprintf(".page-head .actions .btn:has-text('%s')", label)).Count(); err != nil || count == 0 {
			t.Errorf("the scoped editor's server head has no %q action (%v)", label, err)
		}
	}
	startOrStop := 0
	for _, label := range []string{"Start", "Stop"} {
		if count, err := editor.page.Locator(fmt.Sprintf(".page-head .actions .btn:has-text('%s')", label)).Count(); err == nil {
			startOrStop += count
		}
	}
	if startOrStop != 1 {
		t.Errorf("the scoped editor's server head has %d Start/Stop buttons, want 1", startOrStop)
	}
	// Its compact menu can edit the server but cannot delete it.
	editor.click(".page-head .actions .btn.icon")
	editor.waitFor(".menu button", 15*time.Second)
	entries := editor.menuEntries()
	if len(entries) != 1 || !strings.Contains(entries[0], "Edit server") {
		t.Errorf("the scoped editor's server menu = %v, want only Edit server", entries)
	}

	editor.open("/panel/users")
	if got := editor.text("#view-title"); got != "No access" {
		t.Errorf("the scoped editor's /panel/users title = %q, want No access", got)
	}
	editor.noPageErrors()
}

// cleanupUser removes a test account left by an earlier run, so a run against
// a volume that was not reset still starts from a clean name.
func cleanupUser(t *testing.T, name string) {
	t.Helper()
	var users []struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	}
	if err := json.Unmarshal(apiGet(t, "/api/users"), &users); err != nil {
		return
	}
	for _, account := range users {
		if account.Username == name && account.ID != "primary" {
			apiJSON(t, http.MethodDelete, "/api/users/"+account.ID, nil)
		}
	}
}
