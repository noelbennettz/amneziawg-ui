package settings

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	qrcode "github.com/skip2/go-qrcode"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/browser"
	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/testhook"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// The downloads page: the artifacts an operator hands out, assembled in the
// browser out of the endpoints that already exist.
//
// Nothing here is a backup. A bundle carries client configs and links and no
// server private key, which is what makes it safe to send on - and why backup
// is a page of its own.

// ShowDownloads opens the download bundle page. The server list is read off the
// tap's goroutine for the same reason the webhook page reads its settings
// there: a blocking request on the page's own event loop deadlocks it.
func ShowDownloads(e *env.Env) {
	go func() {
		servers, err := e.Backend.Servers()
		if err != nil {
			e.Notify.Fail(err)
			return
		}
		fyne.Do(func() { showDownloads(e, servers) })
	}()
}

func showDownloads(e *env.Env, servers []api.Server) {
	names := []string{lang.L("All servers")}
	byName := map[string]api.Server{}
	for _, srv := range servers {
		names = append(names, srv.Name)
		byName[srv.Name] = srv
	}
	picker := widget.NewSelect(names, nil)
	picker.SetSelectedIndex(0)
	testhook.Register("dialog.downloads.scope", picker)

	withConfig := widget.NewCheck(lang.L("Client .conf files"), nil)
	withConfig.SetChecked(true)
	withLinks := widget.NewCheck(lang.L("vpn:// links"), nil)
	withQR := widget.NewCheck(lang.L("QR code images"), nil)
	withCSV := widget.NewCheck(lang.L("CSV of the clients"), nil)
	withCSV.SetChecked(true)

	total := totalClients(servers)
	count := widgets.MutedNote(lang.N("{{.Count}} clients", total, map[string]any{"Count": total}))
	result := note(lang.L("Choose what to include and download one .zip."))

	var download *widgets.Button
	download = widgets.NewButton(lang.L("Download .zip"), theme.DownloadIcon(), func() {
		serverID := ""
		if srv, ok := byName[picker.Selected]; ok {
			serverID = srv.ID
		}
		opts := bundleOptions{config: withConfig.Checked, links: withLinks.Checked, qr: withQR.Checked, csv: withCSV.Checked}
		download.Disable()
		go func() {
			name, data, err := buildBundle(e, servers, serverID, opts)
			fyne.Do(func() {
				download.Enable()
				if err != nil {
					result.SetText(lang.L("The bundle could not be built: {{.Error}}", map[string]any{"Error": err.Error()}))
					return
				}
				browser.SaveBytes(name, "application/zip", data)
				result.SetText(lang.L("Downloaded {{.Name}} ({{.Size}}).", map[string]any{
					"Name": name, "Size": api.FormatBytes(float64(len(data))),
				}))
			})
		}()
	})

	content := container.NewVBox(
		section(lang.L("Scope"), picker, count),
		section(lang.L("Contents"),
			withConfig, withLinks, withQR, withCSV,
			widgets.MutedNote(lang.L("The bundle holds client artifacts only: no server private key leaves the panel this way.")),
		),
		section(lang.L("Download"), container.NewHBox(download), result),
	)

	showPage(e, lang.L("Downloads"), content, 720, 560)
}

// bundleOptions is what the operator ticked.
type bundleOptions struct {
	config, links, qr, csv bool
}

// buildBundle assembles the zip. It is one request per client, which is why it
// happens on a goroutine with the button disabled rather than inside a tap.
func buildBundle(e *env.Env, servers []api.Server, serverID string, opts bundleOptions) (string, []byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	var rows strings.Builder
	rows.WriteString("server,client,ipv4,ipv6,expires,limit_bytes,used_bytes,status,created\n")

	used := map[string]bool{}
	for _, srv := range servers {
		if serverID != "" && srv.ID != serverID {
			continue
		}
		folder := safeName(srv.Name, "server") + "/"
		var links []string

		for _, client := range srv.Clients {
			stem := folder + uniqueName(used, folder, client, srv.ID)

			if opts.config || opts.qr {
				text, err := e.Backend.ClientConfigText(srv.ID, client.ID)
				if err != nil {
					return "", nil, err
				}
				if opts.config {
					if err := addZipFile(zw, stem+".conf", []byte(text)); err != nil {
						return "", nil, err
					}
				}
				if opts.qr {
					png, err := qrcode.Encode(text, qrcode.Medium, 640)
					if err != nil {
						return "", nil, fmt.Errorf("%s: %w", client.Name, err)
					}
					if err := addZipFile(zw, stem+".png", png); err != nil {
						return "", nil, err
					}
				}
			}
			if opts.links {
				if link := e.Backend.AmneziaLink(srv.ID, client.ID); link != "" {
					links = append(links, client.Name+"\t"+link)
				}
			}
			if opts.csv {
				rows.WriteString(strings.Join([]string{
					csvField(srv.Name), csvField(client.Name), client.ClientIP, client.ClientIPV6,
					expiryField(client.SuspendAt), strconv.FormatUint(client.TrafficLimit, 10),
					strconv.FormatUint(client.TrafficUsed, 10), client.Status,
					time.Unix(int64(client.CreatedAt), 0).UTC().Format(time.RFC3339),
				}, ",") + "\n")
			}
		}

		if opts.links && len(links) > 0 {
			if err := addZipFile(zw, folder+"links.txt", []byte(strings.Join(links, "\n")+"\n")); err != nil {
				return "", nil, err
			}
		}
	}

	if opts.csv {
		if err := addZipFile(zw, "clients.csv", []byte(rows.String())); err != nil {
			return "", nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return "", nil, err
	}

	name := fmt.Sprintf("amneziawg-ui-clients-%s.zip", time.Now().UTC().Format("20060102-1504"))
	return name, buf.Bytes(), nil
}

func addZipFile(zw *zip.Writer, name string, data []byte) error {
	file, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return err
}

// uniqueName keeps two clients called "phone" from overwriting each other. The
// name is what the operator recognises; the ids are what make it unique.
func uniqueName(used map[string]bool, folder string, client api.Client, serverID string) string {
	base := safeName(client.Name, "client")
	name := base
	if used[folder+name] {
		name = base + "-" + serverID + client.ID
	}
	used[folder+name] = true
	return name
}

// safeName strips what a filesystem minds: separators, control characters, and
// the characters a zip reader on Windows refuses.
func safeName(name, fallback string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r < 32, strings.ContainsRune(`/\:*?"<>|`, r):
			b.WriteRune('-')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), " .-")
	if out == "" {
		return fallback
	}
	return out
}

// csvField quotes a value the way a spreadsheet expects.
func csvField(value string) string {
	if !strings.ContainsAny(value, ",\"\n") {
		return value
	}
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

// expiryField is the expiry as RFC 3339, or empty for a client without one.
func expiryField(at *float64) string {
	if at == nil {
		return ""
	}
	return time.Unix(int64(*at), 0).UTC().Format(time.RFC3339)
}

func totalClients(servers []api.Server) int {
	n := 0
	for _, srv := range servers {
		n += len(srv.Clients)
	}
	return n
}
