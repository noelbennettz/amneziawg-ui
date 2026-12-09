package httpapi

import (
	"net/url"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/api"
)

// The panel's own settings. The read path masks the webhook: its URL is the
// credential the receiver is posted with, and a settings page that shows it in
// full is a screenshot away from handing it over.

func (h *Handlers) getSettings(c fiber.Ctx) error {
	return c.JSON(settingsView(h.mgr.Settings()))
}

func (h *Handlers) updateSettings(c fiber.Ctx) error {
	var req api.UpdateSettingsRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}
	if req.Webhook == nil {
		return c.JSON(settingsView(h.mgr.Settings()))
	}

	settings, err := h.mgr.UpdateWebhook(*req.Webhook)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(settingsView(settings))
}

// testWebhook posts a sample with the values on the dialog's screen, so a
// webhook can be tried before it is saved.
func (h *Handlers) testWebhook(c fiber.Ctx) error {
	var req api.UpdateSettingsRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}

	delivery, err := h.mgr.TestWebhook(req.Webhook)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(delivery)
}

// settingsView is the stored settings as the page may see them.
func settingsView(s api.PanelSettings) api.SettingsView {
	w := s.Webhook
	events := w.Events
	if events == nil {
		events = []string{}
	}
	return api.SettingsView{Webhook: api.WebhookView{
		Enabled:   w.Enabled,
		URL:       maskURL(w.URL),
		HasSecret: w.Secret != "",
		Events:    events,
	}}
}

// maskURL keeps the scheme and host - enough to see which service it is - and
// drops everything after them, which is the token.
func maskURL(raw string) string {
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "…"
	}
	return parsed.Scheme + "://" + parsed.Host + "/…"
}
