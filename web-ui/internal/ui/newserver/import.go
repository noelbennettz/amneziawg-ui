package newserver

// This file is the way into a server that already exists somewhere else: a
// .conf from another installation, pasted in, becomes a server whose interface
// parameters and peers are kept exactly as they are.

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/widget"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/dialogs"
	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/testhook"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// importPlaceholder is what an empty field shows: the shape of the thing, not
// a translation - a .conf is not prose.
const importPlaceholder = "[Interface]\nPrivateKey = <base64>\nAddress = 10.9.0.1/24\nListenPort = 54844\nMTU = 1420\nJc = 5\nJmin = 50\nJmax = 1000\nS1 = 24\n...\n\n[Peer]\nPublicKey = <base64>\nAllowedIPs = 10.9.0.2/32"

// ShowImport opens the dialog that takes such a config. Importing runs on its
// own goroutine: a request inside a click callback deadlocks the wasm page.
func ShowImport(e *env.Env) {
	name := widgets.EntryWithPlaceholder(lang.L("leave empty for \"Imported server\""))
	config := widget.NewMultiLineEntry()
	config.SetPlaceHolder(importPlaceholder)
	config.Wrapping = fyne.TextWrapWord
	testhook.Register("dialog.import.config", config)

	note := widgets.MutedNote(lang.L("The interface keeps its own keys, addresses and obfuscation parameters, and every [Peer] becomes a client, so the configs already handed out keep working. An imported peer has no private key on this panel: its own .conf cannot be shown again, and everything else about it works as usual."))

	content := container.NewBorder(nil, note, nil, nil, container.NewVBox(
		widgets.Field(lang.L("Server name"), name, ""),
		widgets.Field(lang.L("Server config (.conf)"), config, ""),
	))

	onConfirm := func() bool {
		text := strings.TrimSpace(config.Text)
		if text == "" {
			e.Notify.Warn(lang.L("Paste the server's .conf first."))
			return false
		}
		go func() {
			srv, err := e.Backend.ImportServer(api.ImportServerRequest{Name: name.Text, Config: text})
			if err != nil {
				e.Notify.Fail(err)
				return
			}
			e.Reload()
			e.Notify.OK(lang.L("Imported {{.Name}}", map[string]any{"Name": srv.Name}))
		}()
		return true
	}

	dialogs.ShowForm(e.Win, lang.L("Import a server"), lang.L("Import"), lang.L("Cancel"),
		content, dialogs.Size(e.Win, 720), onConfirm)
}
