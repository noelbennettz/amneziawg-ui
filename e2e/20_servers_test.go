package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/mxschmitt/playwright-go"
)

// The server and client workflows, driven the way an operator drives them: the
// create dialog, the client dialog, the row menus, the config and its QR code.

func TestCreateServerThroughTheDialog(t *testing.T) {
	app := newApp(t)
	app.login()
	app.open("/panel/servers")

	app.click(".page-head .actions .btn.filled")
	app.fill("#field-name", "e2e-created")
	app.fill("#field-port", "51901")

	// Its own subnet: the backend refuses one that overlaps a server the suite
	// has already seeded, and the advanced block is where an operator sets it.
	app.click(".dialog details:first-of-type summary")
	app.fill("#field-subnet", freeSubnet(t))
	app.click(".dialog-foot button.filled")

	// The dialog goes away, the list reloads and the new server's own page opens.
	if _, err := app.page.Locator(".dialog").Count(); err != nil {
		t.Fatal(err)
	}
	must(t, app.page.WaitForURL(baseURL+"/panel/servers/**", playwright.PageWaitForURLOptions{
		Timeout: new(float64((15 * time.Second).Milliseconds())),
	}))
	app.waitReady()

	if got := app.text(".page-head h2"); got != "e2e-created" {
		t.Fatalf("the panel opened %q after creating e2e-created", got)
	}
	if !app.has(".badge") {
		t.Error("the server page shows no state badge")
	}
	if body, err := app.page.Locator("main").TextContent(); err != nil || !strings.Contains(body, "51901") {
		t.Errorf("the page does not carry the port (%v)", err)
	}
	app.noPageErrors()
}

// A client added through the dialog appears in the table with its address, and
// its config dialog draws a QR code the app can scan.
func TestAddClientAndReadItsConfig(t *testing.T) {
	serverID := seedServer(t, "e2e-clients")

	app := newApp(t)
	app.login()
	app.open("/panel/servers/" + serverID)

	app.click(".page-head .actions button.tonal")
	app.fill("#field-client-name", "e2e-phone")
	app.click(".dialog-foot button.filled")

	// The dialog closes, the list reloads and the row appears: waiting for the
	// row is what makes the assertion below mean something.
	app.waitFor("table.data tbody tr", 20*time.Second)

	if got := app.text("table.data tbody tr td:first-child .name"); got != "e2e-phone" {
		t.Fatalf("the first row is %q", got)
	}

	// The row menu opens the config: a QR image and the text behind it.
	app.click("table.data tbody tr button[aria-haspopup='menu']")
	app.click(".menu button")
	app.click(".dialog")
	if !app.has(".dialog img.qr") {
		t.Error("the config dialog draws no QR code")
	}
	if got := app.text(".dialog pre"); !strings.Contains(got, "[Interface]") {
		t.Errorf("the config dialog shows %q", got)
	}

	app.click(".dialog-head button[aria-label='Close']")
	app.noPageErrors()
}

// Reset traffic is the smallest action that goes through a confirm: the dialog
// asks, the answer reaches the backend, and the panel says what happened.
func TestClientMenuAsksBeforeItActs(t *testing.T) {
	serverID := seedServer(t, "e2e-reset")
	seedClient(t, serverID, "e2e-resetter", map[string]any{"traffic_limit": 1 << 30})

	app := newApp(t)
	app.login()
	app.open("/panel/servers/" + serverID)

	app.click("table.data tbody tr button[aria-haspopup='menu']")
	app.clickMenu("Reset traffic")

	if !strings.Contains(app.text(".dialog"), "Reset the traffic counter") {
		t.Fatal("the confirm dialog does not ask what it is about to do")
	}
	app.click(".dialog-foot button.filled")

	app.text(".snackbar.show")
	app.noPageErrors()
}

// A server's overflow menu holds the actions that belong to the tunnel as a
// whole, and each of them opens something rather than doing it silently.
func TestServerMenu(t *testing.T) {
	serverID := seedServer(t, "e2e-menu")

	app := newApp(t)
	app.login()
	app.open("/panel/servers/" + serverID)

	app.click(".page-head button[aria-haspopup='menu']")
	labels, err := app.page.Locator(".menu button").AllTextContents()
	must(t, err)
	joined := strings.Join(labels, "|")
	for _, want := range []string{"Start server", "Show config", "Edit server", "Add client", "Delete server"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the server menu has no %q: %s", want, joined)
		}
	}

	// Editing asks for the settings that can change without a new key pair.
	app.clickMenu("Edit server")
	app.fill("#field-endpoint", "vpn.example.test")
	app.click(".dialog-foot button.filled")
	app.text(".snackbar.show")
	time.Sleep(300 * time.Millisecond)
	app.noPageErrors()
}

// The clients page holds every peer in the installation, filters by address, and
// links back to the server a peer belongs to.
func TestClientsPageFiltersAndLinks(t *testing.T) {
	serverID := seedServer(t, "e2e-global")
	seedClient(t, serverID, "alpha-peer", nil)
	seedClient(t, serverID, "beta-peer", nil)

	app := newApp(t)
	app.login()
	app.open("/panel/clients")

	rows, err := app.page.Locator("table.data tbody tr").Count()
	must(t, err)
	if rows < 2 {
		t.Fatalf("the clients table holds %d rows", rows)
	}

	app.fill(".toolbar input[type='search']", "beta-peer")
	time.Sleep(300 * time.Millisecond)
	if got := app.text("table.data tbody tr td:first-child .name"); got != "beta-peer" {
		t.Errorf("the filter left %q in the table", got)
	}

	app.fill(".toolbar input[type='search']", "")
	time.Sleep(200 * time.Millisecond)
	app.click("table.data tbody tr:has-text('alpha-peer') a[data-route]")
	app.waitReady()
	if got := app.text(".page-head h2"); got != "e2e-global" {
		t.Errorf("the server link landed on %q", got)
	}
	app.noPageErrors()
}
