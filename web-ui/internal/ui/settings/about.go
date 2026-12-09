package settings

import (
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/browser"
	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/style"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// The About page: the facts a bug report asks for, where an operator looks for
// them instead of running docker inspect.
//
// The version line under the app bar used to be this, always on screen. It is
// information about the build, not about the VPN, and the bar is scarce.

// ShowAbout opens the About page. The build and the status are read on the
// tap's goroutine: a blocking request on the page's own event loop - Go's wasm
// HTTP waits for the browser, and the browser waits for this call - deadlocks
// the panel.
func ShowAbout(e *env.Env) {
	go func() {
		build, buildErr := e.Backend.BuildInfo()
		status, statusErr := e.Backend.SystemStatus()
		fyne.Do(func() { showAbout(e, build, buildErr, status, statusErr) })
	}()
}

func showAbout(e *env.Env, build api.BuildInfo, buildErr error, status api.SystemStatus, statusErr error) {
	meta := fyne.CurrentApp().Metadata()

	version := lang.L("unknown")
	if meta.Version != "" {
		version = fmt.Sprintf("v%s · %s", meta.Version, lang.L("build {{.Build}}", map[string]any{"Build": meta.Build}))
	}

	commit, built, toolchain := "—", "—", "—"
	if buildErr == nil {
		commit, toolchain = build.Commit, build.Go
		if build.BuildTime != "" && build.BuildTime != "unknown" {
			built = build.BuildTime
		}
	}
	// A plain `go build` knows none of the three, and "unknown" in a column
	// reads as a broken build rather than as one nobody stamped.
	for _, value := range []*string{&commit, &toolchain} {
		if *value == "" || *value == "unknown" || *value == "dev" {
			*value = "—"
		}
	}

	uptime, publicIP, counts := "—", "—", "—"
	instanceID := "—"
	if statusErr == nil {
		uptime = widgets.Uptime(status.UptimeSeconds)
		if status.PublicIP != "" {
			publicIP = status.PublicIP
		}
		if status.InstanceID != "" {
			instanceID = status.InstanceID
		}
		counts = lang.L("{{.Servers}} servers · {{.Clients}} clients", map[string]any{
			"Servers": status.TotalServers, "Clients": status.TotalClients,
		})
	}

	source := widgets.NewButton(lang.L("Source and documentation"), theme.InfoIcon(), func() {
		browser.OpenURL("https://github.com/noelbennettz/amneziawg-ui")
	})
	source.Importance = widget.LowImportance

	content := container.NewVBox(
		section(lang.L("This panel"),
			widgets.Field(lang.L("Version"), widget.NewLabel(version), ""),
			widgets.Field(lang.L("Commit"), widgets.MonoText(widgets.LabelText(commit, style.Text)), ""),
			widgets.Field(lang.L("Built"), widget.NewLabel(built), ""),
			widgets.Field(lang.L("Toolchain"), widget.NewLabel(toolchain), ""),
			widgets.Field(lang.L("Instance ID"), widgets.MonoText(widgets.LabelText(instanceID, style.Text)),
				lang.L("names this installation to a central control panel")),
			widgets.Field(lang.L("Licence"), widget.NewLabel("AGPL-3.0"), ""),
		),
		section(lang.L("Right now"),
			widgets.Field(lang.L("Backend uptime"), widget.NewLabel(uptime), ""),
			widgets.Field(lang.L("Public IP"), widgets.MonoText(widgets.LabelText(publicIP, style.Text)),
				lang.L("what new client configs are told to dial, unless a server sets its own endpoint")),
			widgets.Field(lang.L("What it holds"), widget.NewLabel(counts), ""),
		),
		section(lang.L("Where things are"),
			widgets.MutedNote(lang.L("Everything the panel knows lives on the /etc/amnezia volume: web_config.json, the server configs, the parked peers, the admin password hash and, when it is on, the audit log.")),
			widgets.MutedNote(lang.L("The image is built from the commit above and signed; the browser and the container are the two halves of the same release.")),
			container.NewHBox(source),
		),
	)

	showPage(e, lang.L("About"), content, 720)
}
