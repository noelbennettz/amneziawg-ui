// Package serverlist is the body of the page below the create form: one card
// per server, or a hint while there are none.
package serverlist

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/serverlist/serverentry"
	"amneziawg-web-ui/web-ui/internal/ui/testhook"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// List owns the cards on screen, keyed by server ID so a traffic snapshot can
// find the card it belongs to.
type List struct {
	env *env.Env

	box *fyne.Container
	// emptyCard holds the hint, and is hidden as a whole: hiding the label
	// alone would leave the card's surface drawn around nothing - a layout
	// measures a stack's invisible children too, and a card is a stack.
	emptyCard fyne.CanvasObject
	// create is the empty card's button, kept for the tests that check it
	// reaches the page's form.
	create *widgets.Button
	cards  map[string]*serverentry.Card
	narrow bool

	object fyne.CanvasObject
}

// New builds an empty list; Render fills it.
func New(e *env.Env) *List {
	l := &List{env: e, box: container.NewVBox(), cards: map[string]*serverentry.Card{}}

	// The empty state is the one place a first-time operator stands still and
	// asks what next, so it answers with the three steps and a way into the
	// first of them. It is a card of text, not a wizard: the form it opens is
	// the same form every other path opens.
	l.create = widgets.NewButton(lang.L("Create your first server"), theme.ConfirmIcon(), func() {
		if e.OpenCreate != nil {
			e.OpenCreate()
		}
	})
	l.create.Importance = widget.HighImportance
	testhook.Register("empty.create", l.create)

	hint := container.NewVBox(
		widgets.SectionTitle(lang.L("No servers yet")),
		widgets.MutedNote(lang.L("1. Create a server: a name and a port are enough, everything else is generated.")),
		widgets.MutedNote(lang.L("2. Open its card and press the + next to the start button.")),
		widgets.MutedNote(lang.L("3. Scan the QR code, or take the .conf or vpn:// link.")),
		l.create,
	)
	l.emptyCard = widgets.Card(hint)

	l.object = container.NewVBox(l.box, l.emptyCard)
	return l
}

// CanvasObject is the list as the page places it.
func (l *List) CanvasObject() fyne.CanvasObject {
	return l.object
}

// SetNarrow restacks the cards for a compact page: a row's actions drop under
// its name, and the peer rows fold with them.
func (l *List) SetNarrow(narrow bool) {
	l.narrow = narrow
	for _, card := range l.cards {
		card.SetNarrow(narrow)
	}
	l.box.Refresh()
}

// Render rebuilds every card from a fresh server list. Must run on the UI
// goroutine.
func (l *List) Render(servers []api.Server) {
	l.cards = map[string]*serverentry.Card{}
	l.box.Objects = nil

	for _, srv := range servers {
		card := serverentry.New(l.env, srv)
		card.SetNarrow(l.narrow)
		l.cards[srv.ID] = card
		l.box.Add(card.CanvasObject())
	}

	if len(servers) > 0 {
		l.emptyCard.Hide()
	} else {
		l.emptyCard.Show()
	}
	l.box.Refresh()
}

// ApplyTraffic pushes counters into the existing labels, so the page updates
// without rebuilding (and without losing scroll position or focus). Must run
// on the UI goroutine.
func (l *List) ApplyTraffic(iface map[string]api.InterfaceTraffic, peers map[string]map[string]api.ClientTraffic) bool {
	changed := false
	for id, card := range l.cards {
		traffic, ok := iface[id]
		if card.ApplyInterfaceTraffic(traffic, ok) {
			changed = true
		}
		if card.ApplyPeerTraffic(peers[id]) {
			changed = true
		}
	}
	return changed
}
