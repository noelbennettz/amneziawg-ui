// Package serverentry is one server's card: its name, addresses and counters,
// the start/stop control, the actions behind the overflow menu, and its
// clients.
package serverentry

import (
	"fmt"
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/dialogs"
	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/serverlist/serverentry/clientlist"
	"amneziawg-web-ui/web-ui/internal/ui/serverlist/serverentry/clientlist/cliententry/clientdialogs"
	"amneziawg-web-ui/web-ui/internal/ui/serverlist/serverentry/serverdialogs"
	"amneziawg-web-ui/web-ui/internal/ui/style"
	"amneziawg-web-ui/web-ui/internal/ui/testhook"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// Card is one server's card. It keeps the labels the traffic feed updates in
// place, and the client rows below them.
type Card struct {
	env    *env.Env
	server api.Server

	rx     *canvas.Text
	tx     *canvas.Text
	uptime *canvas.Text

	// status is the state chip's slot: what the server is, or what is being
	// done to it while a start or a stop is in flight.
	status *fyne.Container
	toggle *widgets.Button

	head    *widgets.PairBox
	actions *widgets.SplitRowBox
	clients *clientlist.List

	object fyne.CanvasObject
}

// New renders the card for server as the list last fetched it.
func New(e *env.Env, srv api.Server) *Card {
	c := &Card{env: e, server: srv}

	title := widgets.CardTitle(srv.Name)

	meta := widgets.MetaLabel(serverMeta(srv))

	// The avatar is the tonal disc M3 puts at the head of a list row.
	avatar := container.NewStack(
		widgets.RoundedRect(style.SurfaceHigh, 18),
		container.NewCenter(widgets.Icon(style.ServerIcon(), 20)),
	)

	c.rx = widgets.SmallText("—", style.Muted)
	c.tx = widgets.SmallText("—", style.Muted)
	c.uptime = widgets.SmallText("", style.Muted)
	throughput := container.NewHBox(
		container.NewCenter(widgets.SmallIcon(theme.DownloadIcon())), c.rx,
		container.NewCenter(widgets.SmallIcon(theme.UploadIcon())), c.tx,
		c.uptime,
	)

	// The badge is set in the case the translation gives it: upper case would
	// shout in some languages and not in others.
	//
	// It sits in a slot of its own because it is also where the card says what
	// it is doing: starting and stopping a server is an awg run that takes a
	// moment, and the state line is the place that answers "what is this
	// server doing" (see setStatus).
	c.status = container.NewStack(widgets.StatusChip(lang.L(srv.Status), statusColor(srv.Status)))

	startStop := widgets.IconButton(theme.MediaPlayIcon(), func() { c.setRunning(true) })
	if srv.Status == "running" {
		startStop.SetIcon(theme.MediaStopIcon())
		startStop.OnTapped = func() { c.setRunning(false) }
	}
	c.toggle = startStop

	// Adding a peer is the card's other everyday action, so it stands beside
	// start/stop as an icon: a labelled button under the peer list was a
	// second focal point in a card that already has one.
	addClient := addClientButton(e, srv)

	menu := widgets.MenuButton("server."+srv.ID+".menu", []widgets.MenuItem{
		{ID: "config", Label: lang.L("Show config"), Do: func() { serverdialogs.ShowConfig(e, srv.ID) }},
		{ID: "edit", Label: lang.L("Edit server…"), Do: func() { serverdialogs.ShowEdit(e, srv) }},
		{ID: "toggle", Label: serverToggleLabel(srv), Do: func() { c.setRunning(srv.Status != "running") }},
		{ID: "delete", Label: lang.L("Delete server…"), Do: c.confirmDelete},
	})

	// The header is a row: the server on the left, what it is doing and the
	// actions on the right. On a phone it folds twice - the whole right-hand
	// group drops under the name (widgets.Pair), and inside it the traffic
	// counters take a line of their own under the state (widgets.SplitRow).
	c.actions = widgets.NewSplitRow(style.Space3,
		container.NewCenter(c.status),
		container.NewCenter(throughput),
		container.NewHBox(
			container.NewCenter(addClient),
			container.NewCenter(startStop),
			container.NewCenter(menu),
		),
	)

	// A border rather than a row: the avatar takes its 36 points and the name
	// and meta get everything left over. An HBox would give the text block its
	// minimum width instead, which is the width of its longest word - the meta
	// then wraps into four lines in the middle of a 1300-point card.
	c.head = widgets.NewPair(style.Space3, 44,
		container.NewBorder(nil, nil,
			container.NewHBox(
				container.NewCenter(container.NewGridWrap(fyne.NewSize(36, 36), avatar)),
				widgets.Gap(style.Space2),
			),
			nil,
			container.NewVBox(title, meta),
		),
		c.actions,
	)

	clientsHead := widgets.SmallText(lang.L("Clients ({{.Count}})", map[string]any{"Count": len(srv.Clients)}), style.Muted)

	testhook.Register("server."+srv.ID+".menu", menu)
	testhook.Register("server."+srv.ID+".toggle", startStop)
	testhook.Register("server."+srv.ID+".addClient", addClient)

	c.clients = clientlist.New(e, srv)

	content := container.NewVBox(
		c.head,
		widgets.Separator(),
		clientsHead,
		c.clients.CanvasObject(),
	)

	c.object = widgets.Card(content)
	return c
}

// CanvasObject is the card as the list places it.
func (c *Card) CanvasObject() fyne.CanvasObject { return c.object }

// SetNarrow restacks the header and the peer rows for a compact page.
func (c *Card) SetNarrow(narrow bool) {
	c.head.SetNarrow(narrow)
	c.actions.SetNarrow(narrow)
	c.clients.SetNarrow(narrow)
	c.object.Refresh()
}

// ApplyInterfaceTraffic updates the RX/TX counters and the uptime of the
// interface; ok is false for a server whose interface is down. Must run on the
// UI goroutine.
func (c *Card) ApplyInterfaceTraffic(traffic api.InterfaceTraffic, ok bool) bool {
	rx, tx, uptime := "—", "—", 0.0
	if ok {
		rx, tx, uptime = traffic.RX, traffic.TX, traffic.UptimeSeconds
	}
	when := uptimeText(uptime)
	changed := c.rx.Text != rx || c.tx.Text != tx || c.uptime.Text != when

	c.rx.Text = rx
	c.rx.Refresh()
	c.tx.Text = tx
	c.tx.Refresh()
	c.uptime.Text = when
	c.uptime.Refresh()

	return changed
}

// uptimeText is the trailing uptime of the counter line; empty while the
// uptime is zero, which is a down interface or one not polled yet.
func uptimeText(uptime float64) string {
	if uptime <= 0 {
		return ""
	}
	return "·  " + lang.L("up {{.Uptime}}", map[string]any{"Uptime": widgets.Uptime(uptime)})
}

// ApplyPeerTraffic hands the per-client snapshot down to the rows. Must run
// on the UI goroutine.
func (c *Card) ApplyPeerTraffic(traffic map[string]api.ClientTraffic) bool {
	return c.clients.ApplyTraffic(traffic)
}

// ── Helpers ──────────────────────────────────────────────────────────────────

// serverMeta is the one line under the server's name: the facts an operator
// scans for, addresses in monospace.
func serverMeta(srv api.Server) string {
	meta := fmt.Sprintf("Port %d · %s", srv.Port, srv.Subnet)
	if srv.SubnetV6 != "" {
		meta += " · " + srv.SubnetV6
	}
	return meta + fmt.Sprintf(" · MTU %d", srv.MTU)
}

func addClientButton(e *env.Env, srv api.Server) *widgets.Button {
	// An icon, like start/stop beside it: the action is one tap away in the
	// header, and the peer list below keeps its heading to itself.
	return widgets.IconButton(theme.ContentAddIcon(), func() {
		clientdialogs.ShowEditor(e, srv, nil)
	})
}

func serverToggleLabel(srv api.Server) string {
	if srv.Status == "running" {
		return lang.L("Stop server")
	}
	return lang.L("Start server")
}

func statusColor(status string) color.NRGBA {
	if status == "running" {
		return style.Success
	}
	return style.Muted
}

// ── Actions ──────────────────────────────────────────────────────────────────

// setStatus replaces the state chip: the card says what the server is, and
// while a request runs it says what is being done to it.
func (c *Card) setStatus(text string, colour color.NRGBA) {
	c.status.Objects = []fyne.CanvasObject{widgets.StatusChip(text, colour)}
	c.status.Refresh()
}

func (c *Card) setRunning(start bool) {
	e, srv := c.env, c.server

	// Bring a server up or take it down is several awg commands: the button
	// goes out of reach and the state line says what is happening, so a second
	// tap cannot queue a second run and the page is not lying about standing
	// still.
	word := lang.L("stopping…")
	if start {
		word = lang.L("starting…")
	}
	c.toggle.Disable()
	c.setStatus(word, style.Warning)

	go func() {
		var err error
		if start {
			err = e.Backend.StartServer(srv.ID)
		} else {
			err = e.Backend.StopServer(srv.ID)
		}
		if err != nil {
			fyne.Do(func() {
				c.toggle.Enable()
				c.setStatus(lang.L(srv.Status), statusColor(srv.Status))
			})
			e.Notify.Fail(err)
			return
		}
		name := map[string]any{"Name": srv.Name}
		if start {
			e.Notify.OK(lang.L("Server \"{{.Name}}\" started", name))
		} else {
			e.Notify.OK(lang.L("Server \"{{.Name}}\" stopped", name))
		}
		e.Reload()
	}()
}

func (c *Card) confirmDelete() {
	e, srv := c.env, c.server

	name := map[string]any{"Name": srv.Name}
	dialogs.Confirm(e.Win, lang.L("Delete server"),
		lang.L("Delete \"{{.Name}}\" and all of its clients?", name),
		func() {
			go func() {
				if err := e.Backend.DeleteServer(srv.ID); err != nil {
					e.Notify.Fail(err)
					return
				}
				e.Notify.OK(lang.L("Server \"{{.Name}}\" deleted", name))
				e.Reload()
			}()
		})
}
