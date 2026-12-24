package e2e

import (
	"testing"
	"time"

	"github.com/mxschmitt/playwright-go"
)

// The suite starts with the shell: a login that lands on the panel, the views a
// URL names, and the two things a single-page app has to get right - the back
// button and a deep link.

func TestLoginLandsOnTheOverview(t *testing.T) {
	app := newApp(t)
	app.login()

	if got := app.text(".page-head h2"); got != "Overview" {
		t.Errorf("the panel opens on %q, not on the overview", got)
	}
	if count, err := app.page.Locator("#nav .nav-item").Count(); err != nil || count != 9 {
		t.Errorf("the sidebar holds %d entries, want 9 (%v)", count, err)
	}
	if got := app.text(".sidebar-foot .who"); got != user {
		t.Errorf("the sidebar names the signed-in account %q, want %q", got, user)
	}
	if visible, err := app.page.Locator(".sidebar-foot .who").First().IsVisible(); err != nil || !visible {
		t.Errorf("the signed-in account name is not visible: visible=%v err=%v", visible, err)
	}
	if app.has(".loading") {
		t.Error("the loading block is still on the page after the view was drawn")
	}
	app.noPageErrors()
}

// A view is a URL: reloading one draws the same view, and the rows a view links
// to open without a full page load.
func TestDeepLinkAndBack(t *testing.T) {
	serverID := seedServer(t, "e2e-deeplink")

	app := newApp(t)
	app.login()
	app.open("/panel/servers/" + serverID)

	if got := app.text(".page-head h2"); got != "e2e-deeplink" {
		t.Fatalf("the server page names %q", got)
	}
	if !app.has(".card .mono") {
		t.Error("the server page carries no facts")
	}

	// Reload: the shell is served for this path and the renderer reads the id
	// out of it again.
	_, err := app.page.Reload()
	must(t, err)
	app.waitReady()
	if got := app.text(".page-head h2"); got != "e2e-deeplink" {
		t.Fatalf("after a reload the server page names %q", got)
	}

	// The breadcrumb goes back to the list, which is a route change and not a
	// navigation.
	app.click("a[href='/panel/servers']")
	app.waitReady()
	if got := app.text(".page-head h2"); got != "Servers" {
		t.Errorf("the breadcrumb lands on %q", got)
	}
	app.noPageErrors()
}

func TestAnUnknownPathIsAPage(t *testing.T) {
	app := newApp(t)
	app.login()
	app.open("/panel/nothing-here")

	if !app.has(".empty") {
		t.Error("an unknown path draws no page of its own")
	}
	if got := app.text("#view-title"); got != "Not found" {
		t.Errorf("the top bar says %q", got)
	}
	if !app.has("a[href='/panel/'][data-route]") {
		t.Error("the not-found page offers no way back")
	}
	app.noPageErrors()
}

// The theme is a choice, not a per-load guess: flipping it writes an attribute
// the stylesheet reads, and a reload starts where the last click ended.
func TestThemeSurvivesAReload(t *testing.T) {
	app := newApp(t)
	app.login()

	before, err := app.page.Locator("html").GetAttribute("data-theme")
	must(t, err)
	want := "light"
	if before == "light" {
		want = "dark"
	}

	app.click("#theme")
	time.Sleep(200 * time.Millisecond)
	if got, _ := app.page.Locator("html").GetAttribute("data-theme"); got != want {
		t.Fatalf("the switch left the page on %q, want %q", got, want)
	}

	if _, err := app.page.Reload(); err != nil {
		t.Fatal(err)
	}
	app.waitReady()
	if got, _ := app.page.Locator("html").GetAttribute("data-theme"); got != want {
		t.Errorf("after a reload the theme is %q, want %q", got, want)
	}
	app.noPageErrors()
}

func TestLogoutReturnsToTheLoginForm(t *testing.T) {
	app := newApp(t)
	app.login()

	must(t, app.page.Locator("a[href='/logout']").Click())
	must(t, app.page.WaitForURL(baseURL+"/login", playwright.PageWaitForURLOptions{
		Timeout: new(float64((15 * time.Second).Milliseconds())),
	}))
	if !app.has("#username") {
		t.Error("signing out did not land on the login form")
	}
}

// The phone: the sidebar is off screen until the hamburger opens it, a nav item
// goes where it says, and the open sidebar covers the page instead of pushing it.
func TestPhoneNavigation(t *testing.T) {
	app := newPhoneApp(t)
	app.login()

	// Folded away is off the left edge, not hidden: the sidebar is a panel that
	// slides, so the box is what says whether it is on screen.
	if box := app.box(".sidebar"); box.X+box.Width > 1 {
		t.Errorf("the sidebar starts at x=%.0f, width %.0f, on a phone", box.X, box.Width)
	}

	app.click("#nav-toggle")
	time.Sleep(300 * time.Millisecond)
	if box := app.box(".sidebar"); box.X < -1 {
		t.Fatalf("the hamburger did not open the sidebar (x=%.0f)", box.X)
	}
	if expanded, _ := app.page.Locator("#nav-toggle").GetAttribute("aria-expanded"); expanded != "true" {
		t.Errorf("the hamburger says aria-expanded=%q", expanded)
	}

	app.click("#nav [data-nav='clients']")
	app.waitReady()
	if got := app.text(".page-head h2"); got != "Clients" {
		t.Errorf("the Clients entry lands on %q", got)
	}
	if path := pathOf(t, app); path != "/panel/clients" {
		t.Errorf("the URL is %q", path)
	}
	if open, _ := app.page.Locator("body").GetAttribute("data-nav"); open == "open" {
		t.Error("the sidebar stayed open after a nav item was used")
	}
	app.noPageErrors()
}

// pathOf is the current pathname of the page.
func pathOf(t *testing.T, app *app) string {
	t.Helper()
	value, err := app.page.Evaluate(`() => window.location.pathname`)
	must(t, err)
	path, _ := value.(string)
	return path
}
