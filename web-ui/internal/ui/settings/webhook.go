package settings

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/dialogs"
	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/testhook"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// The notifications page: one webhook, the kinds it is told about, and a
// button that posts a sample so the address is proven before it matters.
//
// One generic webhook is the whole integration story on purpose. The payload
// carries the sentence in "text" - which ntfy, Slack and Discord all read -
// and the fields a script sorts on in "data", so a receiver needs no adapter
// from this side.

// kinds is the closed set the panel publishes, in the order the page lists
// them. It mirrors internal/events.Kinds; the labels are the page's own.
var kinds = []struct {
	kind  string
	label string
}{
	{"client.expired", "A client expired"},
	{"client.quota_reached", "A client used up its traffic"},
	{"server.unexpected_stop", "A server stopped on its own"},
	{"login.bruteforce", "An address was blocked at login"},
	{"backup.restored", "A backup was restored"},
	{"panel.started", "The panel started"},
}

// ShowWebhook opens the notifications page.
//
// The settings are read on a goroutine, not on the one the tap arrived on: a
// blocking request there stops the page's whole event loop - Go's wasm HTTP
// waits for the browser, and the browser is waiting for this call.
func ShowWebhook(e *env.Env) {
	go func() {
		current, err := e.Backend.Settings()
		if err != nil {
			e.Notify.Fail(err)
			return
		}
		fyne.Do(func() { showWebhook(e, current) })
	}()
}

func showWebhook(e *env.Env, current api.SettingsView) {
	w := current.Webhook

	enabled := widgets.NewSwitch(w.Enabled, nil)

	address := widgets.NewEntry()
	if w.URL != "" {
		address.SetPlaceHolder(w.URL)
	} else {
		address.SetPlaceHolder("https://ntfy.sh/…")
	}
	testhook.Register("dialog.webhook.url", address)

	secret := widget.NewPasswordEntry()
	if w.HasSecret {
		secret.SetPlaceHolder(lang.L("a secret is set - type a new one to replace it"))
	} else {
		secret.SetPlaceHolder(lang.L("optional: signs every request"))
	}
	testhook.Register("dialog.webhook.secret", secret)

	// Clearing is its own decision: an empty entry means "leave it alone", so
	// removing what is stored needs a button that says so.
	clearedURL, clearedSecret := false, false

	removeAddress := widgets.NewButton(lang.L("Remove"), theme.CancelIcon(), func() {
		clearedURL = true
		address.SetText("")
		address.SetPlaceHolder(lang.L("the stored address will be removed when you save"))
	})
	removeAddress.Importance = widget.LowImportance

	removeSecret := widgets.NewButton(lang.L("Remove"), theme.CancelIcon(), func() {
		clearedSecret = true
		secret.SetText("")
		secret.SetPlaceHolder(lang.L("the stored secret will be removed when you save"))
	})
	removeSecret.Importance = widget.LowImportance

	// No stored list means every kind, which is what a fresh webhook should
	// get: an integration that starts silent looks broken.
	chosen := map[string]bool{}
	for _, kind := range w.Events {
		chosen[kind] = true
	}
	all := len(w.Events) == 0

	checks := make([]*widget.Check, len(kinds))
	kindRows := container.NewVBox()
	for i, entry := range kinds {
		box := widget.NewCheck(lang.L(entry.label), nil)
		box.SetChecked(all || chosen[entry.kind])
		checks[i] = box
		kindRows.Add(box)
	}

	result := note(lang.L("Send a test to see what the receiver answers."))

	var test *widgets.Button
	test = widgets.NewButton(lang.L("Send test"), theme.MailSendIcon(), func() {
		test.Disable()
		go func() {
			delivery, err := e.Backend.TestWebhook(api.UpdateSettingsRequest{Webhook: &api.WebhookUpdate{
				URL:    addressOverride(address.Text, clearedURL),
				Secret: secretOverride(secret.Text, clearedSecret),
			}})
			fyne.Do(func() {
				test.Enable()
				if err != nil {
					result.SetText(lang.L("Test failed: {{.Error}}", map[string]any{"Error": err.Error()}))
				} else {
					result.SetText(deliveryLine(delivery))
				}
			})
		}()
	})

	content := container.NewVBox(
		section(lang.L("Webhook"),
			widgets.ToggleRow(lang.L("Send events to a webhook"), enabled),
			widgets.Field(lang.L("Address"), container.NewBorder(nil, nil, nil, removeAddress, address),
				lang.L("the panel POSTs a JSON body here; an ntfy, Slack or Discord hook carries its token in the address, so it is shown masked")),
			widgets.Field(lang.L("Signing secret"), container.NewBorder(nil, nil, nil, removeSecret, secret),
				lang.L("when set, every request carries X-AWG-Signature: sha256=<hmac of the body>")),
		),
		section(lang.L("Events"), kindRows,
			widgets.MutedNote(lang.L("Unticking everything is the same as ticking everything: a webhook with no list gets every event.")),
		),
		section(lang.L("Test"),
			container.NewHBox(test),
			result,
			widgets.MutedNote(lang.L("Delivery is best effort: one retry, no queue, and a failed delivery is a line here rather than silence. The last fifty attempts are on the Diagnostics page.")),
		),
	)

	dialogs.ShowForm(e.Win, lang.L("Notifications"), lang.L("Save"), lang.L("Cancel"),
		widgets.AtLeast(640, content), dialogs.Size(e.Win, 820, 720), func() bool {
			on := enabled.Checked()
			update := api.WebhookUpdate{
				Enabled: &on,
				URL:     addressOverride(address.Text, clearedURL),
				Secret:  secretOverride(secret.Text, clearedSecret),
			}
			wanted := make([]string, 0, len(kinds))
			for i, box := range checks {
				if box.Checked {
					wanted = append(wanted, kinds[i].kind)
				}
			}
			update.Events = &wanted

			if _, err := e.Backend.UpdateSettings(api.UpdateSettingsRequest{Webhook: &update}); err != nil {
				e.Notify.Fail(err)
				return false
			}
			e.Notify.OK(lang.L("Notifications updated"))
			return true
		})
}

// addressOverride is what to send for the address field: nil leaves the stored
// one alone, "" removes it, anything else replaces it.
func addressOverride(typed string, cleared bool) *string {
	if cleared {
		return new("")
	}
	if value := strings.TrimSpace(typed); value != "" {
		return &value
	}
	return nil
}

// secretOverride is the same contract for the signing secret.
func secretOverride(typed string, cleared bool) *string {
	if cleared {
		return new("")
	}
	if typed != "" {
		return &typed
	}
	return nil
}

// deliveryLine words what the receiver answered, so a status is not just a
// number.
func deliveryLine(d api.Delivery) string {
	if d.Status >= 200 && d.Status < 300 {
		return lang.L("Delivered: {{.Status}} in {{.Millis}} ms", map[string]any{"Status": d.Status, "Millis": d.Millis})
	}
	if d.Error != "" {
		return lang.L("Not delivered: {{.Error}}", map[string]any{"Error": d.Error})
	}
	return lang.L("Not delivered: the receiver answered {{.Status}}", map[string]any{"Status": d.Status})
}
