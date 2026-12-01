package settings

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/browser"
	"amneziawg-web-ui/web-ui/internal/ui/dialogs"
	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/testhook"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// The backup page: one encrypted file out, the same file back in.
//
// The archive is the volume - config, server configs, parked peers, the admin
// hash - sealed with the passphrase typed here. The passphrase is not stored
// anywhere, so a backup nobody remembers the passphrase of is a backup nobody
// can restore; the page says so rather than discovering it later.

// ShowBackup opens the backup and restore page.
func ShowBackup(e *env.Env) {
	// ── Backup ──
	passphrase := widget.NewPasswordEntry()
	passphrase.SetPlaceHolder(lang.L("at least 8 characters"))
	testhook.Register("dialog.backup.passphrase", passphrase)

	backupStatus := note(lang.L("The archive holds web_config.json, the server configs, the parked peers and the admin password hash."))

	var download *widgets.Button
	download = widgets.NewButton(lang.L("Download backup"), theme.DownloadIcon(), func() {
		download.Disable()
		go func() {
			data, err := e.Backend.Backup(passphrase.Text)
			fyne.Do(func() {
				download.Enable()
				if err != nil {
					backupStatus.SetText(lang.L("The backup failed: {{.Error}}", map[string]any{"Error": err.Error()}))
					return
				}
				browser.SaveBytes("amneziawg-ui.backup", "application/octet-stream", data)
				backupStatus.SetText(lang.L("Downloaded a {{.Size}} archive. Keep the passphrase: the file cannot be opened without it.", map[string]any{
					"Size": api.FormatBytes(float64(len(data))),
				}))
			})
		}()
	})

	// ── Restore ──
	restorePass := widget.NewPasswordEntry()
	restorePass.SetPlaceHolder(lang.L("the passphrase the archive was made with"))
	testhook.Register("dialog.backup.restorePassphrase", restorePass)

	var pickedName string
	var picked []byte
	chosen := note(lang.L("No file chosen."))

	restoreStatus := note(lang.L("A restore replaces everything the panel holds. Stop the servers first: the panel refuses otherwise."))

	restore := widgets.NewButton(lang.L("Restore"), theme.HistoryIcon(), nil)
	restore.Importance = widget.HighImportance
	restore.Disable()
	restore.OnTapped = func() {
		dialogs.Confirm(e.Win, lang.L("Restore a backup"),
			lang.L("Replace every server, client and setting with the contents of {{.Name}}?", map[string]any{"Name": pickedName}),
			func() {
				restore.Disable()
				go func() {
					result, err := e.Backend.Restore(restorePass.Text, pickedName, picked)
					fyne.Do(func() {
						restore.Enable()
						if err != nil {
							restoreStatus.SetText(lang.L("The restore failed: {{.Error}}", map[string]any{"Error": err.Error()}))
							return
						}
						restoreStatus.SetText(lang.L("Restored {{.Servers}} servers and {{.Clients}} clients.", map[string]any{
							"Servers": result.Servers, "Clients": result.Clients,
						}))
						e.Notify.OK(lang.L("Backup restored"))
						e.Reload()
					})
				}()
			})
	}

	choose := widgets.NewButton(lang.L("Choose file…"), theme.FolderOpenIcon(), func() {
		browser.PickFile(".backup,application/octet-stream", func(name string, data []byte, ok bool) {
			fyne.Do(func() {
				if !ok {
					return
				}
				pickedName, picked = name, data
				chosen.SetText(lang.L("{{.Name}} ({{.Size}})", map[string]any{
					"Name": name, "Size": api.FormatBytes(float64(len(data))),
				}))
				restore.Enable()
			})
		})
	})

	content := container.NewVBox(
		section(lang.L("Backup"),
			widgets.Field(lang.L("Passphrase"), passphrase,
				lang.L("it encrypts the archive and is not stored anywhere; without it the file cannot be opened")),
			container.NewHBox(download),
			backupStatus,
			widgets.MutedNote(lang.L("WEB_UI_PASSWORD and WEB_UI_TOTP_SECRET are environment variables, not volume state: a restore onto a new container keeps the credentials that container was started with.")),
		),
		section(lang.L("Restore"),
			container.NewHBox(choose, chosen),
			widgets.Field(lang.L("Passphrase"), restorePass, ""),
			container.NewHBox(restore),
			restoreStatus,
			widgets.MutedNote(lang.L("The tree that is replaced is kept beside the volume as restore-<time>/ until the restore succeeds.")),
		),
	)

	showPage(e, lang.L("Backup and restore"), content, 760, 640)
}
