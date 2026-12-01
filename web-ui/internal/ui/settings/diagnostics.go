package settings

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/browser"
	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/style"
	"amneziawg-web-ui/web-ui/internal/ui/testhook"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// The diagnostics page: what is wrong, what to do about it, and what happened
// while nobody was looking.
//
// The check texts come from the backend in English. They name addresses,
// percentages and firewall states that only exist at the moment of the answer,
// and the page's Copy button exists so they can go into a bug report exactly
// as they are; the labels around them are translated like the rest.

// ShowDiagnostics opens the diagnostics page.
//
// The checks are run before the page is shown, on a goroutine of this tap's
// own: a blocking request on the page's event loop deadlocks it, and a card
// that fills itself after it is on screen would have been measured for its
// placeholder.
func ShowDiagnostics(e *env.Env) {
	loadDiagnostics(e, nil)
}

// loadDiagnostics runs the checks and replaces previous with the page they
// make. Exact size, from a complete answer, every time.
func loadDiagnostics(e *env.Env, previous *widgets.Dialog) {
	go func() {
		diag, err := e.Backend.Diagnostics()
		fyne.Do(func() {
			if err != nil {
				e.Notify.Fail(err)
				return
			}
			if previous != nil {
				previous.Hide()
			}
			showDiagnosticsPage(e, diag)
		})
	}()
}

// showDiagnosticsPage draws one answer.
func showDiagnosticsPage(e *env.Env, diag api.Diagnostics) {
	summary := note(lang.L("Checked at {{.When}}.", map[string]any{
		"When": time.Unix(int64(diag.GeneratedAt), 0).Local().Format("15:04:05"),
	}))

	var view *widgets.Dialog
	runAgain := widgets.NewButton(lang.L("Run again"), theme.ViewRefreshIcon(), func() {
		loadDiagnostics(e, view)
	})
	runAgain.Importance = widget.MediumImportance

	copyReport := widgets.NewButton(lang.L("Copy report"), theme.ContentCopyIcon(), func() {
		browser.CopyText(reportText(diag), func(ok bool) {
			if !ok {
				e.Notify.Fail(fmt.Errorf("%s", lang.L("the browser refused to copy")))
			}
		})
	})
	copyReport.Importance = widget.LowImportance

	refreshIP := widgets.NewButton(lang.L("Refresh IP"), theme.ViewRefreshIcon(), func() {
		go func() {
			ip, err := e.Backend.RefreshIP()
			fyne.Do(func() {
				if err != nil {
					e.Notify.Fail(err)
					return
				}
				e.Notify.OK(lang.L("Public IP refreshed to {{.IP}}", map[string]any{"IP": ip}))
				loadDiagnostics(e, view)
				e.Reload()
			})
		}()
	})
	refreshIP.Importance = widget.LowImportance

	auditLog := widgets.NewButton(lang.L("Audit log"), theme.DocumentIcon(), func() {
		browser.OpenURL(e.Backend.AuditLogURL())
	})
	auditLog.Importance = widget.LowImportance

	content := container.NewVBox(
		container.NewVBox(container.NewHBox(runAgain, copyReport), summary),
		container.NewVBox(diagSections(diag)...),
		container.NewHBox(refreshIP, auditLog),
	)

	view = showPage(e, lang.L("Diagnostics"), content, 820, 720)
	testhook.Register("dialog.diagnostics.run", runAgain)
}

// diagSections renders one answer: what needs attention, what passed, the
// servers, the host, and the two histories.
func diagSections(diag api.Diagnostics) []fyne.CanvasObject {
	var problems, healthy []api.DiagnosticCheck
	for _, check := range diag.Checks {
		if check.Severity == "warn" || check.Severity == "fail" {
			problems = append(problems, check)
		} else {
			healthy = append(healthy, check)
		}
	}

	sections := []fyne.CanvasObject{}
	if len(problems) > 0 {
		sections = append(sections, section(lang.L("Needs attention"), checkRows(problems)...))
	} else {
		sections = append(sections, section(lang.L("Needs attention"),
			widgets.MutedNote(lang.L("Nothing needs attention: every check passed."))))
	}
	if len(healthy) > 0 {
		sections = append(sections, section(lang.L("Checked"), checkRows(healthy)...))
	}
	sections = append(sections, section(lang.L("Servers"), serverRows(diag.Servers)...))
	sections = append(sections, section(lang.L("Host"),
		widgets.MutedNote(fmt.Sprintf("%s · %s · %s",
			lang.N("{{.Count}} cores", diag.Host.CPU.Cores, map[string]any{"Count": diag.Host.CPU.Cores}),
			usageText(lang.L("RAM"), diag.Host.Memory),
			usageText(lang.L("Storage"), diag.Host.Storage))),
	))
	events := append(eventRows(diag.Events),
		widgets.MutedNote(lang.L("These are the same events a webhook would have been sent.")))
	sections = append(sections, section(lang.L("Recent events"), events...))
	if len(diag.Deliveries) > 0 {
		sections = append(sections, section(lang.L("Webhook deliveries"), deliveryRows(diag.Deliveries)...))
	}
	return sections
}

// checkRows is one row per check: the dot, the title, the detail, and what to
// do about it.
func checkRows(checks []api.DiagnosticCheck) []fyne.CanvasObject {
	rows := make([]fyne.CanvasObject, 0, len(checks))
	for _, check := range checks {
		dot := canvas.NewCircle(severityColor(check.Severity))
		head := container.NewHBox(
			container.NewCenter(container.NewGridWrap(fyne.NewSize(10, 10), dot)),
			widgets.LabelText(check.Title, style.Text),
		)
		lines := []fyne.CanvasObject{head, widgets.MutedNote(check.Detail)}
		if check.Action != "" {
			lines = append(lines, widgets.MutedNote(lang.L("What to do: {{.Action}}", map[string]any{"Action": check.Action})))
		}
		rows = append(rows, container.NewPadded(container.NewVBox(lines...)))
	}
	return rows
}

// serverRows is one block per server: what it is, where it stands, and when a
// client last reached it.
func serverRows(servers []api.DiagnosticServer) []fyne.CanvasObject {
	if len(servers) == 0 {
		return []fyne.CanvasObject{widgets.MutedNote(lang.L("No servers yet."))}
	}
	rows := make([]fyne.CanvasObject, 0, len(servers))
	for _, srv := range servers {
		handshake := lang.L("never")
		if srv.LastHandshake >= 0 {
			handshake = lang.L("{{.Ago}} ago", map[string]any{"Ago": widgets.Uptime(srv.LastHandshake)})
		}
		line := fmt.Sprintf("%s · %s · %s · %s", srv.Name, srv.Interface, lang.L(srv.Status),
			lang.L("last handshake {{.When}}", map[string]any{"When": handshake}))
		detail := lang.L("{{.Clients}} clients · clients dial {{.Endpoint}} · detected {{.Detected}}", map[string]any{
			"Clients": srv.Clients, "Endpoint": orDash(srv.Endpoint), "Detected": orDash(srv.Detected),
		})
		rows = append(rows, container.NewPadded(container.NewVBox(
			widgets.LabelText(line, style.Text), widgets.MutedNote(detail))))
	}
	return rows
}

// eventRows is the ring: what the panel told itself happened.
func eventRows(items []api.Event) []fyne.CanvasObject {
	if len(items) == 0 {
		return []fyne.CanvasObject{widgets.MutedNote(lang.L("Nothing has happened yet."))}
	}
	rows := make([]fyne.CanvasObject, 0, len(items))
	for _, item := range items {
		when := time.Unix(int64(item.Time), 0).Local().Format("01-02 15:04")
		rows = append(rows, widgets.MutedNote(fmt.Sprintf("%s · %s · %s", when, item.Kind, item.Title)))
	}
	return rows
}

// deliveryRows is what the webhook receiver answered, which is the only way to
// tell "nothing happened" from "nothing arrived".
func deliveryRows(items []api.Delivery) []fyne.CanvasObject {
	rows := make([]fyne.CanvasObject, 0, len(items))
	for _, item := range items {
		when := time.Unix(int64(item.Time), 0).Local().Format("01-02 15:04")
		rows = append(rows, widgets.MutedNote(fmt.Sprintf("%s · %s · %s", when, item.Kind, deliveryLine(item))))
	}
	return rows
}

// reportText is what Copy report puts on the clipboard: the same rows, flat,
// in the English the backend wrote them in - a bug report reads the same in
// any language, and this is the text that goes into one.
func reportText(diag api.Diagnostics) string {
	var b strings.Builder
	fmt.Fprintf(&b, "amneziawg-ui diagnostics, %s\n\n", time.Unix(int64(diag.GeneratedAt), 0).UTC().Format(time.RFC3339))
	for _, check := range diag.Checks {
		fmt.Fprintf(&b, "[%s] %s: %s", check.Severity, check.Title, check.Detail)
		if check.Action != "" {
			fmt.Fprintf(&b, " (action: %s)", check.Action)
		}
		b.WriteString("\n")
	}
	b.WriteString("\nservers:\n")
	for _, srv := range diag.Servers {
		fmt.Fprintf(&b, "  %s (%s, %s): %d clients, endpoint %s, detected %s, last handshake %.0fs\n",
			srv.Name, srv.Interface, srv.Status, srv.Clients, orDash(srv.Endpoint), orDash(srv.Detected), srv.LastHandshake)
	}
	b.WriteString("\nevents:\n")
	for _, item := range diag.Events {
		fmt.Fprintf(&b, "  %s %s %s\n", time.Unix(int64(item.Time), 0).UTC().Format(time.RFC3339), item.Kind, item.Title)
	}
	if len(diag.Deliveries) > 0 {
		b.WriteString("\nwebhook deliveries:\n")
		for _, item := range diag.Deliveries {
			fmt.Fprintf(&b, "  %s %s status=%d %s %dms\n", time.Unix(int64(item.Time), 0).UTC().Format(time.RFC3339),
				item.Kind, item.Status, item.Error, item.Millis)
		}
	}
	return b.String()
}

// severityColor is the dot M3 would use for each state: green for a check that
// passed, amber for one that wants a look, red for one that is broken.
func severityColor(severity string) color.Color {
	switch severity {
	case "ok":
		return style.Success
	case "warn":
		return style.Warning
	case "fail":
		return style.Error
	default:
		return style.Muted
	}
}

func usageText(label string, usage api.UsageMetrics) string {
	if usage.Total == 0 {
		return label + " —"
	}
	return fmt.Sprintf("%s %s / %s", label,
		api.FormatBytes(float64(usage.Used)), api.FormatBytes(float64(usage.Total)))
}

func orDash(value string) string {
	if value == "" {
		return "—"
	}
	return value
}
