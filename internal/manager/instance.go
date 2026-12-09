package manager

// The installation's own identity, and the switch that publishes it to a
// central control panel. The field itself lives in web_config.json (see
// store.AppConfig); this file is the reading side of it.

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

// ControllerMode reports whether WEB_UI_CONTROLLER published the controller
// surface. The HTTP layer asks before it answers the instance document; the
// switch is read once at startup and never changes while the process runs.
func (m *Manager) ControllerMode() bool {
	return m.settings.ControllerMode
}
