package e2e

// Managing a server's clients on a phone: the row menu, the row's own overflow
// button, and the two dialogs. Everything here is about where things land - a
// menu below the fold or a sheet whose buttons are off-screen is the phone
// layout not working, whatever the desktop does.

import (
	"testing"
	"time"
)

func TestClientManagementOnAPhone(t *testing.T) {
	serverID := seedServer(t, "e2e-phone-clients")
	for _, name := range []string{"phone-alpha", "phone-beta", "phone-gamma"} {
		seedClient(t, serverID, name, nil)
	}

	app := newPhoneApp(t)
	app.login()
	app.open("/panel/servers/" + serverID)

	// The page is scrolled the way a thumb leaves it, then a row is tapped: the
	// menu has to land inside the screen, next to the row it came from.
	_, err := app.page.Evaluate("() => window.scrollTo(0, 220)", nil)
	must(t, err)
	time.Sleep(200 * time.Millisecond)

	app.click("table.data tbody tr:first-child")
	app.waitFor(".menu", 5*time.Second)
	if !menuOnScreen(t, app) {
		t.Error("the menu a row tap opens is outside the viewport")
	}

	escape := func() {
		t.Helper()
		_, err := app.page.Evaluate("() => document.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape'}))", nil)
		must(t, err)
		time.Sleep(150 * time.Millisecond)
	}
	escape()

	// The overflow button of the last row: the list opens above it rather than
	// running off the bottom of the screen.
	app.click("table.data tbody tr:last-child button[aria-haspopup='menu']")
	app.waitFor(".menu", 5*time.Second)
	if !menuOnScreen(t, app) {
		t.Error("the overflow menu is outside the viewport")
	}
	escape()

	// The client editor: the footer stays on screen, and the body is what
	// scrolls when the signature packets are opened.
	app.click(".page-head .actions button.tonal")
	app.waitFor(".dialog", 10*time.Second)
	if !dialogOnScreen(t, app) {
		t.Error("the add-client dialog is taller than the screen")
	}
	app.click(".dialog details.advanced summary")
	if !dialogOnScreen(t, app) {
		t.Error("opening the signature packets pushed the dialog's buttons off screen")
	}
	app.click(".dialog-head button[aria-label='Close']")

	// The config dialog, reached the way an operator reaches it on a phone.
	app.click("table.data tbody tr:first-child button[aria-haspopup='menu']")
	app.waitFor(".menu", 5*time.Second)
	app.click(".menu button")
	app.waitFor(".dialog img.qr", 10*time.Second)
	if !dialogOnScreen(t, app) {
		t.Error("the config dialog's buttons are below the fold")
	}

	app.noPageErrors()
}

// menuOnScreen reports whether the open menu sits inside the viewport: a fixed
// list placed from a stale scroll offset is the failure this checks for.
func menuOnScreen(t *testing.T, a *app) bool {
	t.Helper()
	value, err := a.page.Evaluate(`() => {
		const box = document.querySelector(".menu").getBoundingClientRect();
		return box.top >= 0 && box.left >= 0 && box.bottom <= innerHeight && box.right <= innerWidth;
	}`, nil)
	must(t, err)
	return value == true
}

// dialogOnScreen reports whether the dialog and its footer are inside the
// screen: the phone layout bounds the sheet and scrolls the body instead.
func dialogOnScreen(t *testing.T, a *app) bool {
	t.Helper()
	value, err := a.page.Evaluate(`() => {
		const dialog = document.querySelector(".dialog").getBoundingClientRect();
		const foot = document.querySelector(".dialog-foot");
		const footBox = foot ? foot.getBoundingClientRect() : null;
		return dialog.top >= 0 && dialog.bottom <= innerHeight && (!footBox || footBox.bottom <= innerHeight);
	}`, nil)
	must(t, err)
	return value == true
}
