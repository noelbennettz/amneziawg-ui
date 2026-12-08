// Package clientlist is the block of peer rows at the bottom of a server
// card, with the heading that counts them and, once there are enough of them
// to hunt through, a filter and an order.
package clientlist

import (
	"sort"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/widget"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/serverlist/serverentry/clientlist/cliententry"
	"amneziawg-web-ui/web-ui/internal/ui/style"
	"amneziawg-web-ui/web-ui/internal/ui/testhook"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// toolbarFrom is how many clients a server needs before the filter and the
// order appear: two peers are read at a glance, and a search field over them
// is furniture.
const toolbarFrom = 5

// attentionWindow is how close an expiry has to be for the client to be pinned
// to the top of the list with the ones that are already off.
const attentionWindow = 72 * time.Hour

// order is one way of sorting the rows.
type order int

const (
	byName order = iota
	byUsage
	byExpiry
	byStatus
)

// entry is one client and the row that draws it.
type entry struct {
	client  api.Client
	object  fyne.CanvasObject
	visible bool
}

// List is the peers of one server, keyed by client ID so a traffic snapshot
// can find its row.
type List struct {
	all  []*entry
	rows map[string]*cliententry.Row

	// box holds the rows currently shown, in order; group is the heading that
	// separates the ones that need attention from the rest, and is empty when
	// there is nothing to separate.
	box   *fyne.Container
	group *fyne.Container

	field *widget.Entry
	sort  *widgets.Button

	query string
	by    order

	// narrow is the arrangement the page is in. It is remembered because the
	// toolbar and the rows have to start in the right shape: the page builds
	// this list from data that arrives after its first breakpoint pass.
	narrow bool
	// toolbarBox holds whichever arrangement of the filter and the order menu
	// is current. On a phone the two side by side are wider than the screen,
	// and on this page a wider child is not a scroll bar but a page laid out
	// past its edge with the right-hand side clipped.
	toolbarBox *fyne.Container

	object fyne.CanvasObject
}

// New renders the peers of server.
func New(e *env.Env, server api.Server) *List {
	l := &List{
		rows:  map[string]*cliententry.Row{},
		box:   container.NewVBox(),
		group: container.NewVBox(),
		by:    byName,
	}

	clients := server.Clients
	if len(clients) == 0 {
		l.object = container.NewPadded(widgets.SmallText(lang.L("No clients yet."), style.Muted))
		return l
	}

	for _, client := range clients {
		row := cliententry.New(e, server, client)
		row.SetNarrow(l.narrow)
		l.rows[client.ID] = row
		l.all = append(l.all, &entry{client: client, object: row.CanvasObject(), visible: true})
	}

	items := []fyne.CanvasObject{l.group, l.box}
	if len(clients) >= toolbarFrom {
		items = append([]fyne.CanvasObject{l.toolbar()}, items...)
	}

	l.arrange()
	l.object = container.NewVBox(items...)
	return l
}

// toolbar is the filter field and the order menu.
func (l *List) toolbar() fyne.CanvasObject {
	l.field = widgets.NewEntry()
	l.field.SetPlaceHolder(lang.L("Filter clients"))
	l.field.OnChanged = func(text string) {
		l.query = strings.TrimSpace(text)
		l.arrange()
	}

	// The items are built when the menu opens, so the one in force is the one
	// that is checked: a menu of four orders that does not say which of them
	// the list is in has to be read twice.
	l.sort = widgets.TextMenuButton(l.orderLabel(), func() []widgets.MenuItem {
		return []widgets.MenuItem{
			{ID: "name", Label: l.optionLabel(lang.L("Sort by name"), byName), Do: func() { l.setOrder(byName) }},
			{ID: "usage", Label: l.optionLabel(lang.L("Sort by usage"), byUsage), Do: func() { l.setOrder(byUsage) }},
			{ID: "expiry", Label: l.optionLabel(lang.L("Sort by expiry"), byExpiry), Do: func() { l.setOrder(byExpiry) }},
			{ID: "status", Label: l.optionLabel(lang.L("Sort by status"), byStatus), Do: func() { l.setOrder(byStatus) }},
		}
	})
	testhook.Register("clients.sort", l.sort)
	testhook.Register("clients.filter", l.field)

	l.toolbarBox = container.NewStack(l.toolbarShape())

	return l.toolbarBox
}

// toolbarShape is the toolbar in the arrangement the page is in: the field on
// one line with the order menu at its right when there is room, and the field
// across the card with the menu under it on a phone.
func (l *List) toolbarShape() fyne.CanvasObject {
	if l.narrow {
		return container.NewVBox(l.field, container.NewCenter(l.sort))
	}

	return container.NewBorder(nil, nil, nil, container.NewCenter(l.sort),
		container.NewGridWrap(fyne.NewSize(filterWidth, filterHeight), l.field))
}

// filterWidth caps the filter field: a search box that spans a 1300-point card
// reads as a form field for the whole page rather than for the list under it.
// The height is the M3 field's own, which is the button target the rest of the
// toolbar is set in.
const (
	filterWidth  float32 = 340
	filterHeight float32 = 40
)

// optionLabel is one row of the order menu, checked when it is the one in
// force.
func (l *List) optionLabel(label string, which order) string {
	if l.by == which {
		return "✓ " + label
	}
	return "  " + label
}

// orderLabel is the button's own word: which order the list is in.
func (l *List) orderLabel() string {
	switch l.by {
	case byUsage:
		return lang.L("Sort by usage")
	case byExpiry:
		return lang.L("Sort by expiry")
	case byStatus:
		return lang.L("Sort by status")
	default:
		return lang.L("Sort by name")
	}
}

func (l *List) setOrder(which order) {
	l.by = which
	if l.sort != nil {
		l.sort.SetText(l.orderLabel())
	}
	l.arrange()
}

// arrange applies the filter and the order, and lays the rows out again: the
// ones that need attention first, under a heading that says why they are up
// there, then the rest.
func (l *List) arrange() {
	pinned, rest := make([]*entry, 0, len(l.all)), make([]*entry, 0, len(l.all))
	for _, item := range l.all {
		item.visible = l.matches(item.client)
		if !item.visible {
			continue
		}
		if needsAttention(item.client) {
			pinned = append(pinned, item)
		} else {
			rest = append(rest, item)
		}
	}
	l.sortEntries(pinned)
	l.sortEntries(rest)

	rows := make([]fyne.CanvasObject, 0, len(l.all))
	rows = append(rows, objectsOf(pinned)...)
	rows = append(rows, objectsOf(rest)...)
	for _, item := range l.all {
		// Every row stays in the container so that it keeps its position and
		// its traffic counters; the filter hides the ones that do not match,
		// and the layout skips what is hidden.
		if !item.visible {
			rows = append(rows, item.object)
			item.object.Hide()
		} else {
			item.object.Show()
		}
	}
	l.box.Objects = rows
	l.box.Refresh()

	if len(pinned) > 0 && len(rest) > 0 {
		l.group.Objects = []fyne.CanvasObject{
			container.NewPadded(widgets.SmallText(
				lang.N("{{.Count}} need attention", len(pinned), map[string]any{"Count": len(pinned)}),
				style.Warning)),
		}
		l.group.Show()
	} else {
		l.group.Hide()
	}
}

func objectsOf(entries []*entry) []fyne.CanvasObject {
	out := make([]fyne.CanvasObject, len(entries))
	for i, item := range entries {
		out[i] = item.object
	}
	return out
}

// matches is the filter: the name or the addresses, so "10.9.0.7" finds a
// client whose name nobody remembers.
func (l *List) matches(client api.Client) bool {
	if l.query == "" {
		return true
	}
	needle := strings.ToLower(l.query)
	haystack := strings.ToLower(strings.Join([]string{
		client.Name, client.ClientIP, client.ClientIPV6, client.Status,
	}, " "))
	return strings.Contains(haystack, needle)
}

// needsAttention is what pins a client to the top: it is off, it is about to
// be off, or it has nearly used up what it was given.
func needsAttention(client api.Client) bool {
	if client.Status == "suspended" {
		return true
	}
	if client.SuspendAt != nil {
		if time.Until(time.Unix(int64(*client.SuspendAt), 0)) < attentionWindow {
			return true
		}
	}
	if client.TrafficLimit > 0 && float64(client.TrafficUsed) >= 0.8*float64(client.TrafficLimit) {
		return true
	}
	return false
}

// sortEntries orders one group in place. Every order falls back to the name, so
// that two clients with the same figure do not swap places between renders -
// which looks like the page redrawing itself for no reason.
func (l *List) sortEntries(entries []*entry) {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i].client, entries[j].client
		switch l.by {
		case byUsage:
			if a.TrafficUsed != b.TrafficUsed {
				return a.TrafficUsed > b.TrafficUsed
			}
		case byExpiry:
			// No expiry sorts last: a client with no deadline is not urgent.
			ae, be := a.SuspendAt != nil, b.SuspendAt != nil
			if ae != be {
				return ae
			}
			if ae && *a.SuspendAt != *b.SuspendAt {
				return *a.SuspendAt < *b.SuspendAt
			}
		case byStatus:
			if a.Status != b.Status {
				return a.Status == "suspended"
			}
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
}

// CanvasObject is the block as the card places it.
func (l *List) CanvasObject() fyne.CanvasObject {
	return l.object
}

// SetNarrow restacks every peer row and the toolbar for a compact page.
func (l *List) SetNarrow(narrow bool) {
	changed := l.narrow != narrow
	l.narrow = narrow
	if l.toolbarBox != nil && changed {
		l.toolbarBox.Objects = []fyne.CanvasObject{l.toolbarShape()}
	}
	for _, row := range l.rows {
		row.SetNarrow(narrow)
	}
	if l.object != nil {
		// The fold changes the block's height, and the scroll above it has
		// to see that in its next measurement.
		l.object.Refresh()
	}
}

// ApplyTraffic pushes a per-client snapshot into the rows. A peer the
// snapshot does not mention has simply never connected. Must run on the UI
// goroutine.
func (l *List) ApplyTraffic(traffic map[string]api.ClientTraffic) bool {
	if traffic == nil {
		// The server is down or quiet - it contributed no snapshot at all.
		// Its peers are gone from the kernel, so nothing is online, but the
		// last counters are still the truth about each client: clearing the
		// presence lights is all this pass should do, or stopping a server
		// would look like every peer had been reset.
		changed := false
		for _, row := range l.rows {
			if row.ApplyOffline() {
				changed = true
			}
		}
		return changed
	}

	changed := false
	for id, row := range l.rows {
		data, ok := traffic[id]
		if !ok {
			continue
		}
		if row.Apply(data) {
			changed = true
		}
	}
	return changed
}
