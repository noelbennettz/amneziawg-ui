package settings

import (
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"

	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/testhook"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// Menu is the app bar's settings entry: the pages that are about the
// installation rather than about one server.
//
// It is a menu and not five buttons because the bar has room for one, and it
// is the gear rather than the three dots because a row's overflow menu and the
// panel's settings are different kinds of thing.
func Menu(e *env.Env) *widgets.Button {
	button := widgets.IconMenuButton("settings.menu", theme.SettingsIcon(), []widgets.MenuItem{
		{
			ID: "notifications", Label: lang.L("Notifications"), Icon: theme.MailSendIcon(),
			Do: func() { ShowWebhook(e) },
		},
		{
			ID: "downloads", Label: lang.L("Downloads"), Icon: theme.DownloadIcon(),
			Do: func() { ShowDownloads(e) },
		},
		{
			ID: "backup", Label: lang.L("Backup and restore"), Icon: theme.DocumentSaveIcon(),
			Do: func() { ShowBackup(e) },
		},
		{
			ID: "diagnostics", Label: lang.L("Diagnostics"), Icon: theme.WarningIcon(),
			Do: func() { ShowDiagnostics(e) },
		},
		{
			ID: "about", Label: lang.L("About"), Icon: theme.InfoIcon(),
			Do: func() { ShowAbout(e) },
		},
	})
	// The suite opens the pages by name; the button itself is a target so a
	// test can check that the bar really carries it.
	testhook.Register("settings.menu", button)
	return button
}
