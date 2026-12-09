package manager

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/events"
	"amneziawg-web-ui/internal/notify"
)

// The panel's own settings, and the events they subscribe to.
//
// Settings live in web_config.json next to the servers (see store.AppConfig),
// so they are backed up, restored and migrated with everything else, and every
// change goes through the same write lock. The HTTP layer masks the webhook
// address on the way out: the URL of an ntfy, Slack or Discord hook is the
// credential it is posted with.

const (
	// maxWebhookURL is what fits in a settings file and in a request body
	// without becoming a way to store a payload of one's choosing.
	maxWebhookURL = 2048
	// maxSecret is generous for an HMAC key and small enough to be a typo.
	maxSecret = 256
)

// Settings returns a copy of the panel settings.
func (m *Manager) Settings() api.PanelSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.cfg == nil {
		return api.PanelSettings{}
	}
	out := m.cfg.Settings
	out.Webhook.Events = slices.Clone(m.cfg.Settings.Webhook.Events)
	return out
}

// Events returns the recent events, newest first, for the diagnostics page.
func (m *Manager) Events(limit int) []api.Event {
	if m.events == nil {
		return []api.Event{}
	}
	return m.events.Recent(limit)
}

// Deliveries returns the recent webhook attempts, newest first.
func (m *Manager) Deliveries(limit int) []api.Delivery {
	if m.notifier == nil {
		return []api.Delivery{}
	}
	return m.notifier.Deliveries(limit)
}

// publish records an event on the bus. It is nil-safe because the tests that
// build a Manager by hand have no bus, and every publisher runs in a place
// (a background pass, a watchdog, a login handler) where a panic is worse than
// a missing notification.
func (m *Manager) publish(kind, severity, title, text string, data map[string]string) {
	if m.events == nil {
		return
	}
	m.events.Publish(api.Event{Kind: kind, Severity: severity, Title: title, Text: text, Data: data})
}

// PublishLoginBlocked reports that the login limiter has blocked an address.
// It is exported for main, which owns the auth guard: the limiter is the one
// part of the panel that sees an attack, and the operator should hear about it
// rather than find it in the audit log a week later.
func (m *Manager) PublishLoginBlocked(address string, wait time.Duration) {
	m.publish(events.LoginBlocked, events.SeverityWarning,
		"A login address was blocked",
		fmt.Sprintf("The login limiter blocked %s for %s after repeated failures.", address, wait.Round(time.Second)),
		map[string]string{"address": address})
}

// notifierConfig is the webhook as the notifier reads it, once per event, so a
// change made in the panel applies to the next one.
func (m *Manager) notifierConfig() notify.Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.cfg == nil {
		return notify.Config{}
	}
	w := m.cfg.Settings.Webhook
	return notify.Config{Enabled: w.Enabled, URL: w.URL, Secret: w.Secret, Kinds: slices.Clone(w.Events)}
}

// UpdateWebhook applies one edit of the webhook settings and saves the config.
// Everything is validated before anything is stored, so a refused value leaves
// the previous webhook working rather than half replaced.
func (m *Manager) UpdateWebhook(update api.WebhookUpdate) (api.PanelSettings, error) {
	m.mu.Lock()
	w := m.cfg.Settings.Webhook

	if update.Enabled != nil {
		w.Enabled = *update.Enabled
	}
	if update.URL != nil {
		address, err := validateWebhookURL(*update.URL)
		if err != nil {
			m.mu.Unlock()
			return api.PanelSettings{}, err
		}
		w.URL = address
	}
	if update.Secret != nil {
		if len(*update.Secret) > maxSecret {
			m.mu.Unlock()
			return api.PanelSettings{}, fmt.Errorf("%w: the signing secret is longer than %d characters", ErrInvalid, maxSecret)
		}
		w.Secret = *update.Secret
	}
	if update.Events != nil {
		kinds, err := validateKinds(*update.Events)
		if err != nil {
			m.mu.Unlock()
			return api.PanelSettings{}, err
		}
		w.Events = kinds
	}
	if w.Enabled && w.URL == "" {
		m.mu.Unlock()
		return api.PanelSettings{}, fmt.Errorf("%w: a webhook needs an address before it can be enabled", ErrInvalid)
	}

	m.cfg.Settings.Webhook = w
	m.mu.Unlock()

	m.saveOrLog("settings")
	return m.Settings(), nil
}

// TestWebhook posts a sample event and returns what the receiver answered.
// The overrides are what is on the dialog's screen, so a webhook can be tried
// before it is saved - and a wrong address shows up as a failure here rather
// than as silence later.
func (m *Manager) TestWebhook(update *api.WebhookUpdate) (api.Delivery, error) {
	cfg := m.notifierConfig()
	if update != nil {
		if update.URL != nil && strings.TrimSpace(*update.URL) != "" {
			address, err := validateWebhookURL(*update.URL)
			if err != nil {
				return api.Delivery{}, err
			}
			cfg.URL = address
		}
		if update.Secret != nil {
			cfg.Secret = *update.Secret
		}
	}
	if cfg.URL == "" {
		return api.Delivery{}, fmt.Errorf("%w: there is no webhook address to test", ErrInvalid)
	}
	// A notifier built for this call when there is none: the tests construct
	// a Manager by hand, and the sample has nothing to do with the queue.
	notifier := m.notifier
	if notifier == nil {
		notifier = notify.New(func() notify.Config { return notify.Config{} })
	}

	return notifier.Send(cfg, api.Event{
		ID:       "test",
		Kind:     "test",
		Severity: events.SeverityInfo,
		Title:    "Test notification",
		Text:     "If this arrived, the webhook works.",
		Time:     float64(time.Now().Unix()),
	}), nil
}

// validateWebhookURL accepts what a receiver can actually be: an http or https
// URL with a host. "" clears the webhook, which is why it is not an error.
func validateWebhookURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > maxWebhookURL {
		return "", fmt.Errorf("%w: the webhook address is longer than %d characters", ErrInvalid, maxWebhookURL)
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fmt.Errorf("%w: the webhook address must be an http:// or https:// URL", ErrInvalid)
	}
	return parsed.String(), nil
}

// validateKinds keeps only the kinds the panel publishes, without duplicates:
// a subscription that can never fire is a setting that lies.
func validateKinds(kinds []string) ([]string, error) {
	out := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		if !events.Known(kind) {
			return nil, fmt.Errorf("%w: %q is not an event this panel publishes", ErrInvalid, kind)
		}
		if !slices.Contains(out, kind) {
			out = append(out, kind)
		}
	}
	return out, nil
}
