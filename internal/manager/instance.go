package manager

// The installation's own identity, and the switch that publishes it to a
// central control panel. The field itself lives in web_config.json (see
// store.AppConfig); this file is the reading side of it.

import "amneziawg-web-ui/internal/config"

// InstanceID is the stable identity of this installation: the value generated
// once onto the config volume (see store.ensureInstanceID) and reported to a
// central control panel. It is empty only for a Manager built by hand in a
// test.
func (m *Manager) InstanceID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.cfg == nil {
		return ""
	}
	return m.cfg.InstanceID
}

// Controller is the settings the process started with: the switch, the token a
// central control panel authenticates with, and where and how often to post
// heartbeats. Read once at startup; nothing in a session can change it.
func (m *Manager) Controller() config.Controller {
	return m.settings.Controller
}
