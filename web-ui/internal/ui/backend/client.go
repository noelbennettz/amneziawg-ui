// Package backend is the REST client for the Go/Fiber server the page was
// served by. It knows the endpoints and the wire types, nothing about the
// widgets that call it.
package backend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/browser"
)

// apiBase prefixes every backend endpoint path.
const apiBase = "/api"

// Client is a thin REST client for the Go/Fiber backend. Requests are
// relative to the page origin, so the browser sends the session cookie it was
// given at the login page along with each of them.
type Client struct {
	base string
	http *http.Client
}

func New() *Client {
	return &Client{
		base: strings.TrimSuffix(browser.Origin(), "/"),
		http: &http.Client{Timeout: 30 * time.Second},
	}
}

// URL turns an API path into an absolute URL, for the places where the
// browser has to fetch something itself (downloads, new tabs).
func (b *Client) URL(path string) string {
	return b.base + path
}

func (b *Client) do(method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}

	contentType := ""
	if body != nil {
		contentType = "application/json"
	}
	data, err := b.send(method, path, reader, contentType)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("unexpected response from %s: %w", path, err)
	}
	return nil
}

// raw is do without the JSON: a backup comes back as an encrypted archive and
// a client config as text/plain.
func (b *Client) raw(method, path string, body io.Reader) ([]byte, error) {
	return b.send(method, path, body, "")
}

// upload is raw with a body whose content type is neither JSON nor unset,
// which is what a multipart restore needs.
func (b *Client) upload(path string, body io.Reader, contentType string) ([]byte, error) {
	return b.send(http.MethodPost, path, body, contentType)
}

// send is the one place a request is made: token, status handling and the
// session that has ended are decided once.
func (b *Client) send(method, path string, body io.Reader, contentType string) ([]byte, error) {
	req, err := http.NewRequest(method, b.URL(path), body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	// A write carries the double-submit token: the session cookie alone is
	// an ambient credential, and the browser sends it to anything that asks.
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("X-CSRF-Token", browser.CSRFToken())
	}

	resp, err := b.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		// A 401 is not a failed request, it is the end of the session: the
		// cookie lasts 12 hours and then everything the panel asks for is
		// refused. Showing "authentication required" in a snackbar over a
		// page that can no longer do anything reads as a broken backend, so
		// the browser goes where the password is asked for instead.
		if resp.StatusCode == http.StatusUnauthorized {
			browser.Navigate("/login")
		}
		return nil, fmt.Errorf("%s", apiError(data, resp.StatusCode))
	}
	return data, nil
}

// apiError digs the "error" field out of a failed JSON response, falling back
// to the raw body (trimmed) or the status code.
func apiError(body []byte, status int) string {
	var payload struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err == nil && payload.Error != "" {
		return payload.Error
	}
	if text := strings.TrimSpace(string(body)); text != "" {
		if len(text) > 200 {
			text = text[:200] + "…"
		}
		return text
	}
	return fmt.Sprintf("HTTP %d", status)
}

func (b *Client) get(path string, out any) error { return b.do(http.MethodGet, path, nil, out) }
func (b *Client) del(path string) error          { return b.do(http.MethodDelete, path, nil, nil) }

func (b *Client) post(path string, body, out any) error {
	return b.do(http.MethodPost, path, body, out)
}

func (b *Client) put(path string, body, out any) error {
	return b.do(http.MethodPut, path, body, out)
}

// ── Endpoints ────────────────────────────────────────────────────────────────

func (b *Client) SystemStatus() (api.SystemStatus, error) {
	var out api.SystemStatus
	return out, b.get(apiBase+"/system/status", &out)
}

func (b *Client) RefreshIP() (string, error) {
	var out api.PublicIP
	err := b.post(apiBase+"/system/refresh-ip", nil, &out)
	return out.Address, err
}

func (b *Client) Servers() ([]api.Server, error) {
	var out []api.Server
	return out, b.get(apiBase+"/servers", &out)
}

func (b *Client) CreateServer(req api.CreateServerRequest) (api.Server, error) {
	var out api.Server
	return out, b.post(apiBase+"/servers", req, &out)
}

// ImportServer sends a server .conf taken from another installation; the
// answer is the server it became, peers included.
func (b *Client) ImportServer(req api.ImportServerRequest) (api.Server, error) {
	var out api.Server
	return out, b.post(apiBase+"/servers/import", req, &out)
}

func (b *Client) UpdateServer(id string, req api.UpdateServerRequest) (api.Server, error) {
	var out api.Server
	return out, b.put(apiBase+"/servers/"+id, req, &out)
}

func (b *Client) DeleteServer(id string) error { return b.del(apiBase + "/servers/" + id) }

func (b *Client) StartServer(id string) error {
	return b.post(apiBase+"/servers/"+id+"/start", nil, nil)
}

func (b *Client) StopServer(id string) error {
	return b.post(apiBase+"/servers/"+id+"/stop", nil, nil)
}

func (b *Client) ServerInfo(id string) (api.ServerInfo, error) {
	var out api.ServerInfo
	return out, b.get(apiBase+"/servers/"+id+"/info", &out)
}

func (b *Client) ServerConfig(id string) (api.ServerConfig, error) {
	var out api.ServerConfig
	return out, b.get(apiBase+"/servers/"+id+"/config", &out)
}

// Traffic returns every counter the page shows in one call.
func (b *Client) Traffic() (api.TrafficSnapshot, error) {
	var out api.TrafficSnapshot
	return out, b.get(apiBase+"/traffic", &out)
}

func (b *Client) AddClient(serverID string, req api.AddClientRequest) error {
	return b.post(apiBase+"/servers/"+serverID+"/clients", req, nil)
}

func (b *Client) DeleteClient(serverID, clientID string) error {
	return b.del(apiBase + "/servers/" + serverID + "/clients/" + clientID)
}

func (b *Client) UpdateClient(serverID, clientID string, req api.UpdateClientRequest) error {
	return b.put(apiBase+"/servers/"+serverID+"/clients/"+clientID, req, nil)
}

func (b *Client) SuspendClient(serverID, clientID string) error {
	return b.post(apiBase+"/servers/"+serverID+"/clients/"+clientID+"/suspend", nil, nil)
}

func (b *Client) ActivateClient(serverID, clientID string) error {
	return b.post(apiBase+"/servers/"+serverID+"/clients/"+clientID+"/activate", nil, nil)
}

// ResetTraffic zeroes a client's traffic counter, leaving its limit in place.
func (b *Client) ResetTraffic(serverID, clientID string) error {
	return b.post(apiBase+"/servers/"+serverID+"/clients/"+clientID+"/reset-traffic", nil, nil)
}

func (b *Client) ClientConfigs(serverID, clientID string) (api.ClientConfigs, error) {
	var out api.ClientConfigs
	return out, b.get(apiBase+"/servers/"+serverID+"/clients/"+clientID+"/config-both", &out)
}

// AmneziaLink returns the native vpn:// link, or an empty string when the
// backend cannot build one (the UI then just disables that view).
func (b *Client) AmneziaLink(serverID, clientID string) string {
	var out api.AmneziaLink
	if err := b.get(apiBase+"/servers/"+serverID+"/clients/"+clientID+"/link", &out); err != nil {
		return ""
	}
	return out.VPNURL
}

func (b *Client) DefaultISettings() (api.ISettings, error) {
	out := api.ISettings{}
	return out, b.get(apiBase+"/default-i-settings", &out)
}

// ── Settings, diagnostics, backups ───────────────────────────────────────────

// Settings returns the panel's own settings, with the webhook masked.
func (b *Client) Settings() (api.SettingsView, error) {
	var out api.SettingsView
	return out, b.get(apiBase+"/settings", &out)
}

// UpdateSettings changes the webhook and answers with the masked result.
func (b *Client) UpdateSettings(req api.UpdateSettingsRequest) (api.SettingsView, error) {
	var out api.SettingsView
	return out, b.put(apiBase+"/settings", req, &out)
}

// TestWebhook posts a sample event with the values on screen.
func (b *Client) TestWebhook(req api.UpdateSettingsRequest) (api.Delivery, error) {
	var out api.Delivery
	return out, b.post(apiBase+"/settings/webhook/test", req, &out)
}

// Diagnostics runs the panel's health checks.
func (b *Client) Diagnostics() (api.Diagnostics, error) {
	var out api.Diagnostics
	return out, b.get(apiBase+"/system/diagnostics", &out)
}

// BuildInfo returns the running build's identity, for the About page.
func (b *Client) BuildInfo() (api.BuildInfo, error) {
	var out api.BuildInfo
	return out, b.get(apiBase+"/version", &out)
}

// ClientConfigText renders one client's .conf, for the download bundle.
func (b *Client) ClientConfigText(serverID, clientID string) (string, error) {
	data, err := b.raw(http.MethodGet, apiBase+"/servers/"+url.PathEscape(serverID)+
		"/clients/"+url.PathEscape(clientID)+"/config", nil)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// Backup asks for an encrypted archive of the panel's state. The body is a
// passphrase, not a file, so it is a POST that answers with bytes.
func (b *Client) Backup(passphrase string) ([]byte, error) {
	body, err := json.Marshal(api.BackupRequest{Passphrase: passphrase})
	if err != nil {
		return nil, err
	}
	return b.raw(http.MethodPost, apiBase+"/backup", bytes.NewReader(body))
}

// Restore uploads an archive and answers what came back.
func (b *Client) Restore(passphrase, name string, data []byte) (api.BackupResult, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("passphrase", passphrase); err != nil {
		return api.BackupResult{}, err
	}
	part, err := form.CreateFormFile("file", name)
	if err != nil {
		return api.BackupResult{}, err
	}
	if _, err := part.Write(data); err != nil {
		return api.BackupResult{}, err
	}
	if err := form.Close(); err != nil {
		return api.BackupResult{}, err
	}

	raw, err := b.upload(apiBase+"/backup/restore", &body, form.FormDataContentType())
	if err != nil {
		return api.BackupResult{}, err
	}
	var out api.BackupResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return api.BackupResult{}, fmt.Errorf("unexpected response from the restore: %w", err)
	}
	return out, nil
}

// AuditLogURL is where the security log can be downloaded.
func (b *Client) AuditLogURL() string { return b.URL(apiBase + "/system/audit-log") }

// ClientConfigURL is the download endpoint for a client .conf file.
func (b *Client) ClientConfigURL(serverID, clientID string) string {
	return b.URL(apiBase + "/servers/" + url.PathEscape(serverID) + "/clients/" + url.PathEscape(clientID) + "/config")
}

// ServerConfigURL is the download endpoint for a server .conf file.
func (b *Client) ServerConfigURL(serverID string) string {
	return b.URL(apiBase + "/servers/" + url.PathEscape(serverID) + "/config/download")
}
