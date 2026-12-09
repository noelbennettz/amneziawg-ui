package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mxschmitt/playwright-go"
)

// The five pages behind the sidebar's Settings group, the download bundle, and
// the panel in another language: the parts that are about the installation rather
// than about a tunnel.

func TestNotificationsPageSaves(t *testing.T) {
	app := newApp(t)
	app.login()
	app.open("/panel/notifications")

	if got := app.text(".page-head h2"); got != "Notifications" {
		t.Fatalf("the page names %q", got)
	}
	if !app.has("#field-webhook") {
		t.Fatal("the webhook field is not on the page")
	}
	if count, err := app.page.Locator(".card .switch input[type=checkbox]").Count(); err != nil || count < 6 {
		t.Errorf("the event list holds %d checkboxes, want at least 6 (%v)", count, err)
	}

	app.fill("#field-webhook", "https://ntfy.sh/e2e-panel")
	app.click(".card-head .btn.filled")
	app.text(".snackbar.show")
	app.noPageErrors()
}

// The bundle is a real download: the page builds the archive and hands the
// browser a file, so the test asserts on the download event rather than on a
// request.
func TestDownloadsPageHandsOutAZip(t *testing.T) {
	serverID := seedServer(t, "e2e-bundle")
	seedClient(t, serverID, "bundle-peer", nil)

	app := newApp(t)
	app.login()
	app.open("/panel/downloads")

	if !app.has(".card .switch input[type=checkbox]") {
		t.Fatal("the download page lists no artifacts to include")
	}

	type arrived struct {
		download playwright.Download
		err      error
	}
	done := make(chan arrived, 1)
	go func() {
		event, err := app.page.WaitForEvent("download", playwright.PageWaitForEventOptions{
			Timeout: new(float64((20 * time.Second).Milliseconds())),
		})
		if err != nil {
			done <- arrived{err: err}
			return
		}
		download, ok := event.(playwright.Download)
		if !ok {
			done <- arrived{err: fmt.Errorf("the download event is a %T", event)}
			return
		}
		done <- arrived{download: download}
	}()

	app.click(".card-head .btn.filled")
	got := <-done
	must(t, got.err)

	name := got.download.SuggestedFilename()
	if !strings.HasPrefix(name, "amneziawg-ui-clients-") || !strings.HasSuffix(name, ".zip") {
		t.Errorf("the archive is called %q", name)
	}
	app.noPageErrors()
}

func TestBackupDiagnosticsAndAboutRender(t *testing.T) {
	app := newApp(t)
	app.login()

	app.open("/panel/backup")
	if got := app.text(".page-head h2"); got != "Backup and restore" {
		t.Errorf("the backup page names %q", got)
	}
	if !app.has("#field-passphrase") {
		t.Error("the backup page has no passphrase field")
	}

	app.open("/panel/diagnostics")
	if !app.has(".badge") {
		t.Error("the diagnostics page shows no check results")
	}
	if !app.has("table.data") {
		t.Error("the diagnostics page shows no server table")
	}

	app.open("/panel/about")
	if !app.has("table.data") {
		t.Error("the about page shows no build table")
	}
	app.noPageErrors()
}

// The panel is drawn in the language the browser asks for, and says so in the
// top bar, the sidebar and the document's own lang attribute.
func TestChinesePanel(t *testing.T) {
	app := newAppIn(t, viewportWidth, viewportHeight, "zh-TW")
	app.submitLogin(user, password)
	must(t, app.page.WaitForURL(baseURL+"/", playwright.PageWaitForURLOptions{
		Timeout: new(float64((30 * time.Second).Milliseconds())),
	}))
	app.waitReady()

	if lang, _ := app.page.Locator("html").GetAttribute("lang"); lang != "zh-TW" {
		t.Errorf("the document declares lang=%q", lang)
	}
	if got := app.text("#nav [data-nav='servers']"); !strings.Contains(got, "伺服器") {
		t.Errorf("the Servers entry reads %q", got)
	}
	if got := app.text(".page-head h2"); got != "總覽" {
		t.Errorf("the overview heading reads %q", got)
	}
	app.noPageErrors()
}
