package e2e

import (
	"net/http"
	"testing"
	"time"

	"amneziawg-web-ui/web-ui/api"
)

// The client list grows a filter and an order once a server has five peers, and
// both of them work on the rows that are on screen: a list of thirty clients
// that can only be read top to bottom is the one screen of this panel an
// operator actually hunts through.
func TestClientListFiltersAndSorts(t *testing.T) {
	servers := getJSON[[]api.Server](t, "/api/servers")
	server := servers[0]
	path := "/api/servers/" + server.ID + "/clients"

	// Four more peers, so the toolbar appears; the first one came from the
	// client test. Two of them carry what pins a row: an allowance nearly used
	// up, and a deadline two days away.
	expiring := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	extra := []api.AddClientRequest{
		{Name: "phablet", TrafficLimit: 50 << 30},
		{Name: "desktop", SuspendAt: &expiring},
		{Name: "tablet"},
		{Name: "router"},
	}
	for _, req := range extra {
		if code := apiPost(t, path, req); code != http.StatusOK {
			t.Fatalf("adding %s -> %d", req.Name, code)
		}
	}

	clients := getJSON[[]api.Client](t, path)
	if len(clients) < 5 {
		t.Fatalf("the server has %d clients, want at least 5", len(clients))
	}

	// Spend most of phablet's allowance, so the row shows the bar amber rather
	// than empty: the figure exists only on the update path.
	spent := uint64(45 << 30)
	for _, c := range clients {
		if c.Name == "phablet" {
			if code := apiPut(t, path+"/"+c.ID, api.UpdateClientRequest{TrafficUsed: &spent}); code != http.StatusOK {
				t.Fatalf("setting traffic_used -> %d", code)
			}
		}
	}

	a := startApp(t)

	if _, ok := a.rect("clients.sort"); !ok {
		t.Fatal("no order button with five clients on the server")
	}
	if _, ok := a.rect("clients.filter"); !ok {
		t.Fatal("no filter field with five clients on the server")
	}
	a.shot("23-client-toolbar")

	// Typing a word that matches one client hides the others.
	target, other := clients[0], clients[1]
	a.tapAndType("clients.filter", target.Name)

	eventually(t, 10*time.Second, "only the matching client is left", func() bool {
		_, otherShown := a.rect("client." + other.ID + ".menu")
		_, targetShown := a.rect("client." + target.ID + ".menu")
		return targetShown && !otherShown
	})
	a.shot("24-client-filtered")

	a.noPageErrors()
}
