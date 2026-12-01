package e2e

import (
	"testing"
	"time"
)

// TestSettingsPages opens the five pages behind the app bar's gear, checks
// that each one draws with its close button inside the window, and leaves the
// screenshots behind.
//
// They are the same dialog machinery the rest of the panel uses, so what this
// is really checking is that the bar carries the entry at all and that none of
// the pages asks for a size the window does not have - the bug the config page
// had once.
func TestSettingsPages(t *testing.T) {
	a := startApp(t)

	if _, ok := a.rect("settings.menu"); !ok {
		t.Fatal("the app bar has no settings menu")
	}

	pages := []struct{ action, shot string }{
		{"settings.menu.diagnostics", "18-diagnostics"},
		{"settings.menu.notifications", "19-notifications"},
		{"settings.menu.downloads", "20-downloads"},
		{"settings.menu.backup", "21-backup"},
		{"settings.menu.about", "22-about"},
	}

	for _, page := range pages {
		t.Logf("%s: open", page.shot)
		a.act(page.action)
		time.Sleep(1500 * time.Millisecond)
		t.Logf("%s: shot", page.shot)
		a.shot(page.shot)

		// A page built with dialogs.Show closes with dialog.close; the webhook
		// editor is a form and has the cancel/confirm pair instead.
		closer := "dialog.close"
		if _, ok := a.rect(closer); !ok {
			closer = "dialog.cancel"
		}
		rect, ok := a.rect(closer)
		if !ok {
			t.Fatalf("%s: the page has no button to close it", page.shot)
		}
		size := a.page.ViewportSize()
		if rect["y"] < -1 || rect["y"]+rect["h"] > float64(size.Height)+1 {
			t.Errorf("%s: %s is at y=%.0f..%.0f in a %d-point window", page.shot, closer, rect["y"], rect["y"]+rect["h"], size.Height)
		}
		t.Logf("%s: close", page.shot)
		a.tap(closer)
		time.Sleep(600 * time.Millisecond)
	}

	a.noPageErrors()
}
