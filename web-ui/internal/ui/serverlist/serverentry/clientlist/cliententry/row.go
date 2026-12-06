// Package cliententry is one peer line inside a server card: the avatar and
// presence dot, the name and addresses, the state chip, the live counters and
// the actions behind the overflow menu.
package cliententry

import (
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/browser"
	"amneziawg-web-ui/web-ui/internal/ui/dialogs"
	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/serverlist/serverentry/clientlist/cliententry/clientdialogs"
	"amneziawg-web-ui/web-ui/internal/ui/style"
	"amneziawg-web-ui/web-ui/internal/ui/testhook"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// Row is one peer line. It keeps the labels the traffic feed updates in place,
// so a counter tick never rebuilds the row.
type Row struct {
	env    *env.Env
	server api.Server
	client api.Client

	online    *canvas.Circle
	rx        *canvas.Text
	tx        *canvas.Text
	handshake *canvas.Text
	endpoint  *canvas.Text
	// endpointDot is the separator in front of the endpoint, hidden with it.
	endpointDot *canvas.Text

	// chips is the slot the state lives in: the badges of what the client is,
	// replaced by the word for what is being done to it while a request is in
	// flight (see busy).
	chips *fyne.Container
	// meter is the quota bar under the allowance badge, nil for a client
	// without a limit. Hidden on a phone, where the badge's two figures are
	// all the room there is.
	meter     *widgets.Meter
	meterBox  fyne.CanvasObject
	menu      *widgets.Button
	busyState bool

	body     *widgets.PairBox
	actions  *widgets.SplitRowBox
	counters *widgets.PairBox
	object   fyne.CanvasObject
}

// New renders the row for client, a peer of server.
func New(e *env.Env, server api.Server, client api.Client) *Row {
	r := &Row{
		env:       e,
		server:    server,
		client:    client,
		online:    canvas.NewCircle(style.Muted),
		rx:        widgets.SmallText("—", style.Muted),
		tx:        widgets.SmallText("—", style.Muted),
		handshake: widgets.SmallText(handshakeText("—"), style.Muted),
		endpoint:  widgets.SmallText(endpointText("—"), style.Muted),
	}

	// The avatar is the client's initial on a tonal disc, with the presence
	// light pinned to its corner.
	initial := canvas.NewText(initialOf(client.Name), style.Text)
	initial.TextSize = style.SizeBody

	avatar := container.NewGridWrap(fyne.NewSize(36, 36), container.NewStack(
		widgets.RoundedRect(style.SurfaceAlt, 18),
		container.NewCenter(initial),
	))

	name := widgets.LabelText(client.Name, style.Text)
	name.TextStyle = fyne.TextStyle{Bold: true}

	meta := widgets.MetaLabel(addresses(client))

	// The state chips are rebuilt rather than edited in place: the row says
	// what the client is (active, out of traffic, expiring), and while a
	// request runs it says that instead (see busy).
	r.chips = container.NewHBox()
	r.renderChips()

	// The counters are themselves a pair on a phone: the two rates stay on
	// the line they open with, and the handshake and endpoint - which are
	// long, and which nobody reads at a glance - fold under them.
	rates := container.NewHBox(
		container.NewCenter(container.NewGridWrap(fyne.NewSize(9, 9), r.online)),
		container.NewCenter(widgets.SmallIcon(theme.DownloadIcon())), r.rx,
		container.NewCenter(widgets.SmallIcon(theme.UploadIcon())), r.tx,
	)
	// The endpoint is the peer's last observed address: worth having, but it
	// is the one part of the row that nothing else depends on, and on a phone
	// it is the difference between two lines of counters and three. It goes
	// away in the compact layout (see SetNarrow); the config dialog still
	// has it.
	r.endpointDot = widgets.SmallText("·", style.Border)
	when := container.NewHBox(
		widgets.SmallText("·", style.Border),
		r.handshake, r.endpointDot,
		r.endpoint,
	)
	r.counters = widgets.NewPair(style.Space2, 0, rates, when)

	toggleLabel := lang.L("Suspend…")
	if client.Status == "suspended" {
		toggleLabel = lang.L("Activate")
	}

	menu := widgets.MenuButton("client."+client.ID+".menu", clientMenuItems(e, server, client, r, toggleLabel))
	r.menu = menu
	testhook.Register("client."+client.ID+".menu", menu)

	// The right-hand side folds on a phone: the state chips and the menu keep
	// the top line, the counters - which say what the peer is doing rather
	// than what it is - take the next one.
	r.actions = widgets.NewSplitRow(style.Space2,
		container.NewCenter(r.chips),
		container.NewCenter(r.counters),
		container.NewCenter(menu),
	)

	r.body = widgets.NewPair(style.Space2, 44,
		container.NewBorder(nil, nil,
			container.NewHBox(container.NewCenter(avatar), widgets.Gap(style.Space2)),
			nil,
			container.NewVBox(name, meta),
		),
		r.actions,
	)

	r.object = container.NewPadded(container.NewPadded(r.body))
	return r
}

// CanvasObject is the row as the list places it.
func (r *Row) CanvasObject() fyne.CanvasObject { return r.object }

// renderChips rebuilds the state line: what the client is, its allowance - as
// a bar under two figures, because a quota that has to be read to its end is a
// quota nobody notices running out - and how long it has left.
func (r *Row) renderChips() {
	client := r.client
	chips := make([]fyne.CanvasObject, 0, 4)

	if client.Status == "suspended" {
		// The reason is what the operator acts on: a client that ran out of
		// traffic is given a new allowance, one that expired a new date, and
		// one suspended by hand is simply switched back on.
		switch client.SuspendReason {
		case "quota":
			chips = append(chips, container.NewCenter(widgets.StatusChip(lang.L("out of traffic"), style.Error)))
		case "expiry":
			chips = append(chips, container.NewCenter(widgets.StatusChip(lang.L("expired"), style.Error)))
		default:
			chips = append(chips, container.NewCenter(widgets.StatusChip(lang.L("suspended"), style.Warning)))
		}
	} else {
		chips = append(chips, container.NewCenter(widgets.StatusChip(lang.L("active"), style.Success)))
	}
	if client.ApplyISettings {
		chips = append(chips, container.NewCenter(widgets.Badge("I1-5", style.Accent)))
	}
	if client.TrafficLimit > 0 {
		// The allowance as it stands: the same two figures the editor holds,
		// so what is shown is what the pass compares against, and the bar
		// that turns amber at four fifths and red at the limit.
		ratio := float64(client.TrafficUsed) / float64(client.TrafficLimit)
		colour := style.Muted
		switch {
		case ratio >= 1:
			colour = style.Error
		case ratio >= 0.8:
			colour = style.Warning
		}
		used, limit := api.FormatBytes(float64(client.TrafficUsed)), api.FormatBytes(float64(client.TrafficLimit))
		badge := widgets.Badge(
			lang.L("{{.Used}} of {{.Limit}}", map[string]any{"Used": used, "Limit": limit}), colour)
		// The bar is a column under the badge rather than a chip of its own:
		// a VBox gives it the badge's width, so it reads as the same figure
		// drawn twice - once as text, once as length.
		r.meter = widgets.NewMeter(0, 3, ratio, colour)
		r.meterBox = r.meter
		chips = append(chips, container.NewCenter(container.NewVBox(container.NewCenter(badge), r.meter)))
	}
	if client.SuspendAt != nil {
		// Time left, not the moment it stops: "expires in 3d 4h" is what the
		// operator has to weigh, and a date in a chip makes them do the
		// subtraction. Once the moment has passed the pass just has not run
		// yet, and the chip says so.
		left := time.Until(time.Unix(int64(*client.SuspendAt), 0))
		if left <= 0 {
			chips = append(chips, container.NewCenter(widgets.Badge(lang.L("expired"), style.Error)))
		} else {
			colour := style.Muted
			if left < 72*time.Hour {
				colour = style.Warning
			}
			chips = append(chips, container.NewCenter(widgets.Badge(
				lang.L("expires in {{.When}}", map[string]any{"When": widgets.Uptime(left.Seconds())}), colour)))
		}
	}

	r.chips.Objects = chips
	r.chips.Refresh()
}

// busy replaces the state line with what is being done to the client, and takes
// the menu out of reach until the answer is back: these are awg commands, and
// a second tap while the first is running only queues a second one.
func (r *Row) busy(word string) {
	r.busyState = true
	r.chips.Objects = []fyne.CanvasObject{container.NewCenter(widgets.StatusChip(word, style.Warning))}
	r.chips.Refresh()
	r.menu.Disable()
}

// done puts the row back the way it was, for a request that failed. One that
// succeeded is followed by a reload, which builds the row from the new state.
func (r *Row) done() {
	if !r.busyState {
		return
	}
	r.busyState = false
	r.menu.Enable()
	r.renderChips()
}

// SetNarrow restacks the row for a compact page and drops the endpoint, which
// is the only part of it that fits nowhere: the row keeps two lines - the
// state and the actions, then the rates and the handshake.
func (r *Row) SetNarrow(narrow bool) {
	r.body.SetNarrow(narrow)
	r.actions.SetNarrow(narrow)
	r.counters.SetNarrow(narrow)

	if narrow {
		r.endpointDot.Hide()
		r.endpoint.Hide()
	} else {
		r.endpointDot.Show()
		r.endpoint.Show()
	}
	// The quota bar is the one part of the state line that can go: the badge's
	// two figures still say the same thing, and on a phone the line it would
	// take is the difference between one row and two.
	if r.meterBox != nil {
		if narrow {
			r.meterBox.Hide()
		} else {
			r.meterBox.Show()
		}
	}
	r.object.Refresh()
}

// ApplyOffline clears the presence light without touching the counters: the
// interface the peer lived on is gone, so nothing is connected, but the last
// numbers a client used are not erased by a stopped server.
func (r *Row) ApplyOffline() bool {
	if r.online.FillColor == style.Muted {
		return false
	}
	r.online.FillColor = style.Muted
	r.online.Refresh()
	return true
}

// Apply pushes one traffic snapshot into the labels. Must run on the UI
// goroutine.
func (r *Row) Apply(data api.ClientTraffic) bool {
	r.online.FillColor = style.Muted
	if data.Online {
		r.online.FillColor = style.Success
	}
	r.online.Refresh()

	endpoint := data.Endpoint
	if endpoint == "" {
		endpoint = "—"
	}
	handshake := handshakeText(data.LastHandshake)
	changed := r.rx.Text != data.Received || r.tx.Text != data.Sent ||
		r.handshake.Text != handshake || r.endpoint.Text != endpointText(endpoint)

	r.rx.Text = data.Received
	r.rx.Refresh()
	r.tx.Text = data.Sent
	r.tx.Refresh()

	r.handshake.Text = handshake
	r.handshake.Refresh()

	r.endpoint.Text = endpointText(endpoint)
	r.endpoint.Refresh()

	return changed
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func handshakeText(when string) string {
	return lang.L("handshake: {{.When}}", map[string]any{"When": when})
}

func endpointText(endpoint string) string {
	return lang.L("endpoint: {{.Endpoint}}", map[string]any{"Endpoint": endpoint})
}

// addresses is the client's own line: both stacks, the IPv6 half omitted when
// the server predates it.
func addresses(client api.Client) string {
	if client.ClientIPV6 == "" {
		return client.ClientIP
	}
	return client.ClientIP + " · " + client.ClientIPV6
}

// initialOf is the one letter the avatar shows.
func initialOf(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "?"
	}
	return strings.ToUpper(string([]rune(trimmed)[0]))
}

// ── Actions ──────────────────────────────────────────────────────────────────

func (r *Row) setSuspended(suspend bool) {
	e, client := r.env, r.client

	name := map[string]any{"Name": client.Name}
	question := lang.L("Activate \"{{.Name}}\" again?", name)
	if suspend {
		question = lang.L("Suspend \"{{.Name}}\"? The client loses its connection until reactivated.", name)
	}

	dialogs.Confirm(e.Win, lang.L("Change client state"), question, func() {
		word := lang.L("suspending…")
		if !suspend {
			word = lang.L("activating…")
		}
		r.busy(word)
		go func() {
			var err error
			if suspend {
				err = e.Backend.SuspendClient(r.server.ID, client.ID)
			} else {
				err = e.Backend.ActivateClient(r.server.ID, client.ID)
			}
			if err != nil {
				fyne.Do(r.done)
				e.Notify.Fail(err)
				return
			}
			if suspend {
				e.Notify.OK(lang.L("Client \"{{.Name}}\" suspended", name))
			} else {
				e.Notify.OK(lang.L("Client \"{{.Name}}\" activated", name))
			}
			e.Reload()
		}()
	})
}

func (r *Row) confirmDelete() {
	e, client := r.env, r.client

	name := map[string]any{"Name": client.Name}
	dialogs.Confirm(e.Win, lang.L("Delete client"), lang.L("Delete \"{{.Name}}\"?", name), func() {
		r.busy(lang.L("deleting…"))
		go func() {
			if err := e.Backend.DeleteClient(r.server.ID, client.ID); err != nil {
				fyne.Do(r.done)
				e.Notify.Fail(err)
				return
			}
			e.Notify.OK(lang.L("Client \"{{.Name}}\" deleted", name))
			e.Reload()
		}()
	})
}

// resetTraffic zeroes the counter behind a client's quota. The limit stays, so
// clientMenuItems is what the overflow menu offers. A client that came in with
// an imported server has no private key here, so the two entries that would
// hand its config out are left out rather than offered and refused: the device
// already has that config, and there is nothing to show.
func clientMenuItems(e *env.Env, server api.Server, client api.Client, r *Row, toggleLabel string) []widgets.MenuItem {
	items := make([]widgets.MenuItem, 0, 6)
	if !client.Imported {
		items = append(items,
			widgets.MenuItem{ID: "qr", Label: lang.L("QR / config"), Do: func() { clientdialogs.ShowConfig(e, server, client) }},
			widgets.MenuItem{ID: "download", Label: lang.L("Download .conf"), Do: func() { browser.OpenURL(e.Backend.ClientConfigURL(server.ID, client.ID)) }},
		)
	}
	return append(items,
		widgets.MenuItem{ID: "edit", Label: lang.L("Edit"), Do: func() { clientdialogs.ShowEditor(e, server, &client) }},
		widgets.MenuItem{ID: "resetTraffic", Label: lang.L("Reset traffic"), Do: r.resetTraffic},
		widgets.MenuItem{ID: "toggle", Label: toggleLabel, Do: func() { r.setSuspended(client.Status != "suspended") }},
		widgets.MenuItem{ID: "delete", Label: lang.L("Delete…"), Do: r.confirmDelete},
	)
}

// a client that was suspended for using it up is switched back on separately:
// the two decisions are the operator's, not one.
func (r *Row) resetTraffic() {
	e, client := r.env, r.client

	name := map[string]any{"Name": client.Name}
	dialogs.Confirm(e.Win, lang.L("Reset traffic"),
		lang.L("Reset the traffic counter of \"{{.Name}}\"?", name), func() {
			r.busy(lang.L("resetting…"))
			go func() {
				if err := e.Backend.ResetTraffic(r.server.ID, client.ID); err != nil {
					fyne.Do(r.done)
					e.Notify.Fail(err)
					return
				}
				e.Notify.OK(lang.L("Traffic counter of \"{{.Name}}\" reset", name))
				e.Reload()
			}()
		})
}
