package e2e

import (
	"testing"
	"time"

	"amneziawg-web-ui/web-ui/api"
)

// TestToolbarFoldsOnAPhone is the client-list toolbar on a phone: five clients
// bring out the filter and the order menu, and the two of them side by side are
// wider than the screen.
//
// That mattered more than it looks. The page is a vertical scroll, and a fyne
// scroll lays its content out at max(viewport, content minimum): a toolbar that
// stayed on one line made the whole page about 480 points wide inside a
// 390-point window, so every card on it was clipped at the right edge - and the
// compact layout, which is chosen from the window's width, never saw the phone.
func TestToolbarFoldsOnAPhone(t *testing.T) {
	servers := getJSON[[]api.Server](t, "/api/servers")
	withToolbar := false
	for _, srv := range servers {
		if len(getJSON[[]api.Client](t, "/api/servers/"+srv.ID+"/clients")) >= 5 {
			withToolbar = true
			break
		}
	}
	if !withToolbar {
		t.Skip("no server has five clients: TestClientListFiltersAndSorts creates them")
	}

	a := newNarrowApp(t, narrowWidth, 844)
	a.login()
	a.start()
	a.shot("18-phone-toolbar")

	for _, id := range []string{"clients.filter", "clients.sort"} {
		rect, ok := a.rect(id)
		if !ok {
			t.Fatalf("no %q on the phone page", id)
		}
		if right := rect["x"] + rect["w"]; right > narrowWidth+1 {
			t.Errorf("%s reaches %.0f, past the %d-point viewport: %v", id, right, narrowWidth, rect)
		}
	}

	// Stacked rather than side by side, on the same breakpoint everything else
	// on the page folds at.
	filter, _ := a.rect("clients.filter")
	order, _ := a.rect("clients.sort")
	if order["y"] <= filter["y"]+filter["h"]/2 {
		t.Errorf("the order menu is at y=%.0f and the filter at y=%.0f: the toolbar is still one row",
			order["y"], filter["y"])
	}

	// And a client row's own actions followed it inside the window.
	for _, srv := range servers {
		for _, client := range getJSON[[]api.Client](t, "/api/servers/"+srv.ID+"/clients") {
			rect, ok := a.rect("client." + client.ID + ".menu")
			if !ok {
				continue
			}
			if right := rect["x"] + rect["w"]; right > narrowWidth+1 {
				t.Errorf("the menu of client %q reaches %.0f, past the %d-point viewport",
					client.Name, right, narrowWidth)
			}
			break
		}
	}

	time.Sleep(500 * time.Millisecond)
	a.noPageErrors()
}
