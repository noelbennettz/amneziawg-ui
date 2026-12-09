package e2e

import (
	"testing"
	"time"

	"github.com/mxschmitt/playwright-go"
)

// TestPanelShot walks the DOM panel and captures each page: the overview, the
// servers table, one server, the clients table, and a dialog. It is the visual
// check behind the layout, and it fails on any uncaught error in the page.
func TestPanelShot(t *testing.T) {
	app := newApp(t)
	app.login()

	open := func(path string) {
		t.Helper()
		_, err := app.page.Goto(path, playwright.PageGotoOptions{WaitUntil: playwright.WaitUntilStateDomcontentloaded})
		must(t, err)
		must(t, app.page.Locator(".page-head h2").First().WaitFor(playwright.LocatorWaitForOptions{
			Timeout: new(float64((30 * time.Second).Milliseconds())),
		}))
		time.Sleep(700 * time.Millisecond)
	}

	open("/panel")
	app.waitFor(".stat", 20*time.Second)
	app.shot("90-panel-overview")

	open("/panel/servers")
	app.waitFor("table.data tbody tr", 20*time.Second)
	app.shot("91-panel-servers")

	// The first server's own page: facts, then its clients.
	must(t, app.page.Locator("table.data tbody tr").First().Click())
	must(t, app.page.Locator(".page-head h2").First().WaitFor(playwright.LocatorWaitForOptions{
		Timeout: new(float64((15 * time.Second).Milliseconds())),
	}))
	time.Sleep(700 * time.Millisecond)
	app.shot("92-panel-server")

	open("/panel/clients")
	app.waitFor("table.data tbody tr", 20*time.Second)
	app.shot("93-panel-clients")

	// A dialog: the client config, QR code and all.
	must(t, app.page.Locator("table.data tbody tr button[aria-haspopup]").First().Click())
	must(t, app.page.Locator(".menu button").First().Click())
	must(t, app.page.Locator(".dialog").WaitFor(playwright.LocatorWaitForOptions{
		Timeout: new(float64((15 * time.Second).Milliseconds())),
	}))
	time.Sleep(900 * time.Millisecond)
	app.shot("94-panel-dialog")

	// The light theme, from the switch in the top bar.
	open("/panel")
	must(t, app.page.Locator("#theme").Click())
	time.Sleep(400 * time.Millisecond)
	app.shot("95-panel-light")
	must(t, app.page.Locator("#theme").Click())

	// And the phone: the sidebar folds behind the hamburger.
	must(t, app.page.SetViewportSize(390, 844))
	time.Sleep(500 * time.Millisecond)
	app.shot("96-panel-phone")
	must(t, app.page.Locator("#nav-toggle").Click())
	time.Sleep(400 * time.Millisecond)
	app.shot("97-panel-phone-nav")

	app.noPageErrors()
}
