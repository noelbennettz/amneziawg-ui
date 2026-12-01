// Package clientdialogs holds the dialogs a client row opens: the add/edit
// form and the configuration viewer with its QR code.
package clientdialogs

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	datepicker "github.com/sdassow/fyne-datepicker"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/dialogs"
	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/testhook"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// SuspendLayout is how the expiry is typed and shown: local time,
// to the minute.
const SuspendLayout = "2006-01-02 15:04"

// ShowEditor opens the add/edit form. A nil client means "add new".
func ShowEditor(e *env.Env, server api.Server, client *api.Client) {
	editing := client != nil

	name := widgets.NewEntry()
	testhook.Register("dialog.client.name", name)
	allowedIPs := widgets.EntryWithText("0.0.0.0/0, ::/0")
	suspendAt := widgets.EntryWithPlaceholder(SuspendLayout)
	trafficLimit := widgets.EntryWithPlaceholder("0")
	testhook.Register("dialog.client.trafficLimit", trafficLimit)

	var iBox fyne.CanvasObject
	applyI := widgets.NewSwitch(false, func(on bool) {
		if iBox == nil {
			return
		}
		if on {
			iBox.Show()
		} else {
			iBox.Hide()
		}
	})
	iEntries := make([]*widget.Entry, 5)
	for i := range iEntries {
		iEntries[i] = widget.NewEntry()
	}

	defaults := e.DefaultI()
	for i, entry := range iEntries {
		key := fmt.Sprintf("i%d", i+1)
		if value := defaults[key]; value != "" {
			entry.SetPlaceHolder(lang.L("server default: {{.Value}}", map[string]any{"Value": widgets.Truncate(value, 40)}))
		} else {
			entry.SetPlaceHolder(lang.L("leave empty to skip"))
		}
	}

	if editing {
		name.SetText(client.Name)
		name.Disable()
		if client.AllowedIPs != "" {
			allowedIPs.SetText(client.AllowedIPs)
		}
		applyI.SetChecked(client.ApplyISettings)
		for i, entry := range iEntries {
			entry.SetText(client.ISettings[fmt.Sprintf("i%d", i+1)])
		}
		if client.SuspendAt != nil {
			suspendAt.SetText(time.Unix(int64(*client.SuspendAt), 0).Local().Format(SuspendLayout))
		}
		if client.TrafficLimit > 0 {
			// Formatted the way the row shows it, so the figure the operator
			// reads is the one they can type back.
			trafficLimit.SetText(api.FormatBytes(float64(client.TrafficLimit)))
		}
	} else {
		name.SetPlaceHolder(lang.L("New Client"))
	}

	iGrid := container.NewVBox()
	for i, entry := range iEntries {
		iGrid.Add(widgets.Field(fmt.Sprintf("I%d", i+1), entry, ""))
	}
	iBox = widgets.InnerCard(container.NewVBox(
		container.NewCenter(widgets.SectionTitle(lang.L("Signature packets"))),
		iGrid,
	))
	iGrid.Add(widgets.MutedNote(lang.L("Each value describes one packet sent before the handshake, as a sequence of tags: " +
		"<b 0x...> static bytes, <t> a 4-byte timestamp, <r N> random bytes, <rc N> random letters, <rd N> random digits " +
		"(N up to 1000). Example: <b 0xd100000001><rc 8><t><r 50>. These are client-only parameters, they are never " +
		"written into the server config; empty values are skipped, and an empty I1 turns the whole set off. Keep each " +
		"packet under about 1472 bytes or it is fragmented on the way out, which is the signature this is meant to avoid. " +
		"A config that grows past the QR code limit can still be downloaded as a file.")))
	if !applyI.Checked() {
		iBox.Hide()
	}

	fields := []fyne.CanvasObject{
		widgets.Field(lang.L("Client name"), name, ""),
		widgets.Field(lang.L("Allowed IPs"), allowedIPs,
			lang.L("comma-separated ranges routed through the VPN; default 0.0.0.0/0, ::/0")),
		widgets.Field(lang.L("Traffic limit"), trafficLimit,
			lang.L("counted from the moment the limit is set; empty or 0 means no limit")),
	}

	// The expiry is offered on both forms: a client handed out for a week is
	// the usual case, and adding one and then reopening the editor to give it
	// a deadline is two steps where one will do.
	pick := widgets.NewButton("", theme.CalendarIcon(), func() { pickSuspendTime(e, suspendAt) })
	clear := widgets.NewButton("", theme.CancelIcon(), func() { suspendAt.SetText("") })
	fields = append(fields, widgets.Field(lang.L("Expires at"),
		container.NewBorder(nil, nil, nil, container.NewHBox(pick, clear), suspendAt),
		lang.L("local time, format {{.Layout}}; the client is suspended when this passes, empty means it never expires", map[string]any{"Layout": SuspendLayout})))

	if editing {
		created := time.Unix(int64(client.CreatedAt), 0).Local().Format("2006-01-02 15:04:05")
		fields = append(fields, widgets.Field(lang.L("Created"), widget.NewLabel(created), ""))
	}

	content := container.NewVBox(
		container.NewVBox(fields...),
		widgets.Separator(),
		widgets.ToggleRow(lang.L("Apply I-settings (custom signature packets I1-I5)"), applyI),
		iBox,
	)

	title := lang.L("Add client to {{.Server}}", map[string]any{"Server": server.Name})
	confirm := lang.L("Add client")
	if editing {
		title = lang.L("Edit client {{.Name}}", map[string]any{"Name": client.Name})
		confirm = lang.L("Save")
	}

	// The add form has three rows plus the expiry, the edit form one more plus
	// the I-settings, so the dialog only asks for the height it needs.
	height := float32(560)
	if editing {
		height = 680
	}
	// The fields are clamped to a narrow minimum so a phone can show them; the
	// form itself reads better wider, and the dialog clamps this to the window.
	dialogs.ShowForm(e.Win, title, confirm, lang.L("Cancel"), widgets.AtLeast(520, content), dialogs.Size(e.Win, 720, height), func() bool {
		settings := api.ISettings{}
		var problems []string
		for i, entry := range iEntries {
			value := strings.TrimSpace(entry.Text)
			if value == "" {
				continue
			}
			key := fmt.Sprintf("I%d", i+1)
			if problem := api.ValidateCPS(key, value); problem != "" {
				problems = append(problems, problem)
				continue
			}
			settings[strings.ToLower(key)] = value
		}
		// Only worth checking what will actually be written: with the box
		// unticked the values are kept but never reach a config.
		if applyI.Checked() && len(problems) > 0 {
			e.Notify.Fail(errors.New(strings.Join(problems, "\n")))
			return false
		}

		routes := strings.TrimSpace(allowedIPs.Text)
		if routes == "" {
			routes = "0.0.0.0/0, ::/0"
		}
		// The backend checks this too; doing it here turns a rejected edit
		// into a sentence in the dialog instead of a failed request.
		if problem := api.ValidateAllowedIPs(routes); problem != "" {
			e.Notify.Fail(errors.New(lang.L("Allowed IPs: {{.Problem}}", map[string]any{"Problem": problem})))
			return false
		}

		limit, problem := api.ParseByteSize(trafficLimit.Text)
		if problem != "" {
			e.Notify.Fail(errors.New(lang.L("Traffic limit: {{.Problem}}", map[string]any{"Problem": lang.L(problem)})))
			return false
		}
		expires := strings.TrimSpace(suspendAt.Text)

		if editing {
			save(e, server.ID, *client, routes, applyI.Checked(), settings, expires, limit)
			return true
		}
		add(e, server, strings.TrimSpace(name.Text), routes, applyI.Checked(), settings, expires, limit)
		return true
	})
}

// pickSuspendTime opens a calendar over the editor and writes the chosen
// moment back into the entry, which stays the one source of truth: typing a
// time by hand keeps working, and the picker starts from whatever the entry
// holds, or from now when it holds nothing parseable.
//
// Only the calendar comes from fyne-datepicker. Its NewDateTimePicker loses
// the hour and minute: they are written into a variable of their own, while
// the confirm callback reads the date picker's, so the time the user set never
// reaches it. The time row is built here instead and joined with the date on
// confirm.
//
// The calendar stays in English in both languages: its "datepicker.*" keys
// sit in the translation files with the English text only because lang.X
// logs a "Translation failure" for every key a language lacks. Translated
// month names would also break it - on the arrows it selects
// time.Month.String(), which is English and matches none of the options.
func pickSuspendTime(e *env.Env, suspendAt *widget.Entry) {
	when := time.Now().Truncate(time.Minute)
	if parsed, err := time.ParseInLocation(SuspendLayout, strings.TrimSpace(suspendAt.Text), time.Local); err == nil {
		when = parsed
	}

	hour := widget.NewSelectEntry(twoDigits(24))
	hour.SetText(when.Format("15"))
	minute := widget.NewSelectEntry(twoDigits(60))
	minute.SetText(when.Format("04"))
	// A select entry asks for the width of its text alone, which clips two
	// digits against the dropdown arrow.
	field := fyne.NewSize(80, hour.MinSize().Height)
	timeRow := container.NewHBox(widget.NewLabel(lang.L("Time")),
		container.NewGridWrap(field, hour), widget.NewLabel(":"), container.NewGridWrap(field, minute))

	var date time.Time
	calendar := datepicker.NewDatePicker(when, time.Monday, func(chosen time.Time, _ bool) { date = chosen })

	content := container.NewBorder(nil, timeRow, nil, nil, calendar)
	dialogs.ShowForm(e.Win, lang.L("Expires at"), lang.L("OK"), lang.L("Cancel"), content, dialogs.Size(e.Win, 460, 520), func() bool {
		h, errH := strconv.Atoi(strings.TrimSpace(hour.Text))
		m, errM := strconv.Atoi(strings.TrimSpace(minute.Text))
		if errH != nil || errM != nil || h < 0 || h > 23 || m < 0 || m > 59 {
			e.Notify.Fail(errors.New(lang.L("time must be hours 00-23 and minutes 00-59")))
			return false
		}
		calendar.OnActioned(true)
		chosen := time.Date(date.Year(), date.Month(), date.Day(), h, m, 0, 0, time.Local)
		suspendAt.SetText(chosen.Format(SuspendLayout))
		return true
	})
}

// twoDigits lists "00" up to n-1, the options of an hour or minute field.
func twoDigits(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%02d", i)
	}
	return out
}

func add(e *env.Env, server api.Server, name, allowedIPs string, applyI bool, settings api.ISettings, expires string, limit uint64) {
	if name == "" {
		name = lang.L("New Client")
	}
	when, err := expiryRequest(expires)
	if err != nil {
		e.Notify.Fail(err)
		return
	}

	req := api.AddClientRequest{
		Name:           name,
		ApplyISettings: applyI,
		ISettings:      settings,
		AllowedIPs:     allowedIPs,
		TrafficLimit:   limit,
	}
	if when != "" {
		req.SuspendAt = &when
	}

	go func() {
		if err := e.Backend.AddClient(server.ID, req); err != nil {
			e.Notify.Fail(err)
			return
		}
		e.Notify.OK(lang.L("Client \"{{.Name}}\" added", map[string]any{"Name": name}))
		e.Reload()
	}()
}

// expiryRequest reads the expiry entry: "" is a client that never expires,
// and anything else has to be the dialog's own layout.
func expiryRequest(expires string) (string, error) {
	if expires == "" {
		return "", nil
	}
	parsed, err := time.ParseInLocation(SuspendLayout, expires, time.Local)
	if err != nil {
		return "", errors.New(lang.L("expiry must look like {{.Layout}}", map[string]any{"Layout": SuspendLayout}))
	}
	return parsed.Format(time.RFC3339), nil
}

// save sends the whole editable state of a client in one request.
//
// It used to call the three narrower endpoints one after the other: the first
// was already applied when the second was refused, and the dialog still said
// the update had failed. The combined PUT either applies or it does not.
func save(e *env.Env, serverID string, client api.Client, allowedIPs string, applyI bool, settings api.ISettings, expires string, limit uint64) {
	when, err := expiryRequest(expires)
	if err != nil {
		e.Notify.Fail(err)
		return
	}
	if settings == nil {
		settings = api.ISettings{}
	}

	req := api.UpdateClientRequest{
		AllowedIPs:     &allowedIPs,
		ApplyISettings: &applyI,
		ISettings:      settings,
		// A non-nil pointer with an empty value clears the expiry; the dialog
		// always sends the field, so what it shows is what is stored.
		SuspendAt:    &when,
		TrafficLimit: &limit,
	}

	go func() {
		if err := e.Backend.UpdateClient(serverID, client.ID, req); err != nil {
			e.Notify.Fail(err)
			return
		}
		e.Notify.OK(lang.L("Client \"{{.Name}}\" updated", map[string]any{"Name": client.Name}))
		e.Reload()
	}()
}
