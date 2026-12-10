package e2e

// What the server page says, and what it leaves out. Each action appears once on
// a screen: the head of a server page draws start/stop, Add client and Show
// config as buttons, so its overflow list holds only the two that are left. The
// DNS fact answers what a client config carries, and the sidebar says nothing
// until the backend stops answering.

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTheServerPageOffersEachActionOnce(t *testing.T) {
	serverID := seedServer(t, "e2e-actions-once")

	app := newApp(t)
	app.login()

	// A row in the servers table has no head of its own, so its menu is the
	// whole list. Start/stop is whichever way the row is, so only the count and
	// the other four entries are fixed.
	app.open("/panel/servers")
	app.click("table.data tbody tr button[aria-haspopup='menu']")
	app.waitFor(".menu", 5*time.Second)
	row := app.menuEntries()
	if len(row) != 5 {
		t.Errorf("the row menu offers %d actions (%v), want the five of a server", len(row), row)
	}
	for _, wanted := range []string{"Show config", "Edit server…", "Add client", "Delete server…"} {
		if !slices.Contains(row, wanted) {
			t.Errorf("the row menu is missing %q: %v", wanted, row)
		}
	}
	must(t, app.page.Keyboard().Press("Escape"))

	// The server page: the same actions as buttons, and the list without them.
	app.open("/panel/servers/" + serverID)
	head, err := app.page.Locator(".page-head .actions button").Count()
	must(t, err)
	if head != 4 {
		t.Errorf("the server head offers %d buttons, want start/stop, Add client, Show config and the menu", head)
	}
	app.click(".page-head button[aria-haspopup='menu']")
	app.waitFor(".menu", 5*time.Second)
	got := app.menuEntries()
	if len(got) != 2 || !strings.Contains(got[0], "Edit server") || !strings.Contains(got[1], "Delete server") {
		t.Errorf("the server menu offers %v, want the edit and the delete the head does not draw", got)
	}
	app.noPageErrors()
}

// The DNS fact is what a client config carries. A server that answers DNS itself
// hands out its own tunnel address; the stored public resolvers are what the
// switch falls back to and are not what a client sees.
func TestTheDNSFactNamesWhatAClientGets(t *testing.T) {
	serverID := seedServer(t, "e2e-dns-fact")
	srv := getJSON[struct {
		ServerIP string `json:"server_ip"`
	}](t, "/api/servers/"+serverID+"/info")

	app := newApp(t)
	app.login()
	app.open("/panel/servers/" + serverID)

	value, err := app.page.Evaluate(`() => {
		const line = [...document.querySelectorAll(".card-body > div")]
			.find((f) => f.querySelector(":scope > span.caption")?.textContent.trim() === "DNS");
		return line ? line.querySelectorAll("span")[1].textContent.trim() : null;
	}`, nil)
	must(t, err)
	fact, _ := value.(string)
	if fact == "" {
		t.Fatal("the server page draws no DNS fact")
	}
	if !strings.Contains(fact, srv.ServerIP) {
		t.Errorf("the DNS fact reads %q, want the server's tunnel address %s", fact, srv.ServerIP)
	}
	for _, resolver := range []string{"9.9.9.9", "149.112.112.112"} {
		if strings.Contains(fact, resolver) {
			t.Errorf("the DNS fact reads %q while the server answers DNS itself", fact)
		}
	}
	app.noPageErrors()
}

// The sidebar has one thing to say about the backend, and it is a failure: an
// indicator reading "connected" whenever the page is open reports nothing the
// operator did not already know.
func TestTheSidebarIsQuietWhileTheBackendAnswers(t *testing.T) {
	app := newApp(t)
	app.login()

	if app.has("#transport:visible") {
		t.Errorf("the sidebar shows %q while the backend answers", app.text("#transport"))
	}
	app.noPageErrors()
}
