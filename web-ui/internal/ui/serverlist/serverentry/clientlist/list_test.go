package clientlist

import (
	"testing"
	"time"

	"fyne.io/fyne/v2/test"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/env"
)

// serverWith builds a server holding the named clients, in the order given.
func serverWith(clients ...api.Client) api.Server {
	for i := range clients {
		clients[i].ServerID = "srv"
		clients[i].ClientIP = "10.9.0." + string(rune('2'+i))
	}
	return api.Server{ID: "srv", Name: "srv", Clients: clients}
}

// names is the order the rows are actually laid out in.
func names(l *List) []string {
	byObject := map[any]string{}
	for _, item := range l.all {
		byObject[item.object] = item.client.Name
	}
	out := make([]string, 0, len(l.box.Objects))
	for _, o := range l.box.Objects {
		if !o.Visible() {
			continue
		}
		out = append(out, byObject[o])
	}
	return out
}

func expired(secondsFromNow float64) *float64 {
	when := float64(time.Now().Unix()) + secondsFromNow
	return &when
}

// A client that is off pins to the top of the list, whatever the order, and the
// heading says how many are up there.
func TestSuspendedClientsPinToTheTop(t *testing.T) {
	test.NewApp()

	l := New(&env.Env{}, serverWith(
		api.Client{ID: "1", Name: "zoe"},
		api.Client{ID: "2", Name: "adam", Status: "suspended", SuspendReason: "quota"},
		api.Client{ID: "3", Name: "mia"},
	))

	if got := names(l); len(got) != 3 || got[0] != "adam" {
		t.Errorf("order = %v, want the suspended client first", got)
	}
	if !l.group.Visible() {
		t.Error("the heading that says why adam is up there is hidden")
	}
}

// The filter matches an address as well as a name: a client whose name nobody
// remembers is still findable by the IP in its config.
func TestFilterMatchesNamesAndAddresses(t *testing.T) {
	test.NewApp()

	l := New(&env.Env{}, serverWith(
		api.Client{ID: "1", Name: "phone", ClientIP: "10.9.0.2"},
		api.Client{ID: "2", Name: "laptop", ClientIP: "10.9.0.3"},
	))
	l.query = "10.9.0.3"
	l.arrange()

	if got := names(l); len(got) != 1 || got[0] != "laptop" {
		t.Errorf("filtered order = %v, want just the laptop", got)
	}
}

// Soonest expiry first, and a client with no deadline after every one that has
// one: no date is not urgent.
func TestExpiryOrderPutsTheDeadlineLast(t *testing.T) {
	test.NewApp()

	l := New(&env.Env{}, serverWith(
		api.Client{ID: "1", Name: "none"},
		api.Client{ID: "2", Name: "later", SuspendAt: expired(72 * 3600 * 6)},
		api.Client{ID: "3", Name: "soon", SuspendAt: expired(72 * 3600)},
	))
	l.setOrder(byExpiry)

	if got := names(l); len(got) != 3 || got[0] != "soon" || got[2] != "none" {
		t.Errorf("order = %v, want soon, later, none", got)
	}
}

// Usage order is the heaviest consumer first.
func TestUsageOrderPutsTheHeaviestFirst(t *testing.T) {
	test.NewApp()

	l := New(&env.Env{}, serverWith(
		api.Client{ID: "1", Name: "light", TrafficUsed: 10},
		api.Client{ID: "2", Name: "heavy", TrafficUsed: 900},
		api.Client{ID: "3", Name: "middle", TrafficUsed: 500},
	))
	l.setOrder(byUsage)

	if got := names(l); len(got) != 3 || got[0] != "heavy" || got[2] != "light" {
		t.Errorf("order = %v, want heavy, middle, light", got)
	}
}

// What counts as needing attention: off, expiring within three days, or four
// fifths of an allowance gone.
func TestNeedsAttention(t *testing.T) {
	cases := []struct {
		name   string
		client api.Client
		want   bool
	}{
		{"suspended", api.Client{Status: "suspended"}, true},
		{"expires tomorrow", api.Client{SuspendAt: expired(24 * 3600)}, true},
		{"no deadline", api.Client{SuspendAt: expired(30 * 24 * 3600)}, false},
		{"almost used up", api.Client{TrafficLimit: 100, TrafficUsed: 80}, true},
		{"plenty left", api.Client{TrafficLimit: 100, TrafficUsed: 10}, false},
		{"no limit", api.Client{}, false},
	}
	for _, c := range cases {
		if got := needsAttention(c.client); got != c.want {
			t.Errorf("%s: needsAttention = %v, want %v", c.name, got, c.want)
		}
	}
}

// The toolbar is the widest thing in a list of five clients, and the page
// scroll lays its content out at the content's minimum width: a toolbar that
// stays on one line on a phone widens the whole page past the screen - the
// cards to the right are clipped, and the breakpoint the compact layout is
// made of never sees the phone's width again.
func TestToolbarFoldsOnANarrowPage(t *testing.T) {
	test.NewApp()

	l := New(&env.Env{}, serverWith(
		api.Client{ID: "c1", Name: "laptop"},
		api.Client{ID: "c2", Name: "phablet"},
		api.Client{ID: "c3", Name: "desktop"},
		api.Client{ID: "c4", Name: "tablet"},
		api.Client{ID: "c5", Name: "router"},
	))
	if l.toolbarBox == nil {
		t.Fatal("five clients did not bring out the filter and the order menu")
	}

	if wide := l.object.MinSize().Width; wide <= narrowPage {
		t.Errorf("the wide block is %.0f wide, want it wider than a phone (%d) so this test means something",
			wide, narrowPage)
	}

	l.SetNarrow(true)
	if got := l.object.MinSize().Width; got > narrowPage {
		t.Errorf("on a phone the block is %.0f wide, want at most %d: the toolbar has to fold",
			got, narrowPage)
	}
}

// narrowPage is the phone the compact layout is tested at, in points.
const narrowPage = 390
