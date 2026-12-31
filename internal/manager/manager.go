// Package manager holds the backend's state - the servers, their clients and
// what the kernel currently says about them - and every operation on it. It
// is the only package that takes the config lock, and it never shells out
// itself: the host is reached through awg.Tools, the disk through store and
// wgconf.
package manager

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/awg"
	"amneziawg-web-ui/internal/config"
	"amneziawg-web-ui/internal/dnsproxy"
	"amneziawg-web-ui/internal/events"
	"amneziawg-web-ui/internal/notify"
	"amneziawg-web-ui/internal/publicip"
	"amneziawg-web-ui/internal/store"
	"amneziawg-web-ui/internal/sysinfo"
)

// Manager orchestrates all AmneziaWG operations.
type Manager struct {
	settings config.Settings
	store    *store.Store
	tools    *awg.Tools
	host     sysinfo.Host

	// started is when this process came up; the panel's uptime counts
	// from it.
	started time.Time

	// cfg is the live config. Every read and write goes through mu; nothing
	// handed out of this package points into it.
	cfg *store.AppConfig

	// publicIP is re-detected on demand from an HTTP handler while other
	// requests are generating configs from it, so it lives behind mu rather
	// than as a bare field.
	publicIP string
	// detect finds the host's public address. It is a field so tests can
	// answer without the network; New points it at publicip.Detect.
	detect func() string

	mu sync.RWMutex

	// statuses caches observed interface states, keyed by interface name;
	// see serverStatus. Guarded by statusMu, not mu, so a status lookup
	// never waits on a config write.
	statuses map[string]statusObservation
	statusMu sync.Mutex

	// traffic is the latest snapshot published by the background sampler.
	// Requests only read this pointer; they never run awg or wait on a
	// collector. collectMu serialises collection between the sampler and a
	// first lazy request before the sampler has produced anything. Neither
	// lock is ever taken while mu is held.
	traffic   atomic.Pointer[api.TrafficSnapshot]
	collectMu sync.Mutex

	// hostMetrics is the cached host reading carried in traffic snapshots
	// and diagnostics. It changes slowly enough that reading /proc and
	// statfs on every traffic poll bought nothing.
	hostMetrics   api.SystemMetrics
	hostMetricsAt time.Time
	hostMetricsMu sync.Mutex

	// quiet is when to ask awg about an interface again after it had nothing
	// to say: a stopped server costs two processes per poll and has no
	// counters. Guarded by quietMu, never taken while mu is held.
	quiet   map[string]time.Time
	quietMu sync.Mutex

	// events is the panel's record of what happened, published by the
	// suspender, the watchdog, the login limiter and a restore. It is nil in
	// the tests that build a Manager by hand, and every publish goes through
	// a nil-safe helper for that reason.
	events *events.Bus
	// notifier posts those events to the configured webhook on its own
	// goroutine, so a receiver that hangs cannot hold up a pass.
	notifier *notify.Notifier

	// diag caches the diagnostics answer for a moment: the page refreshes
	// itself, and every answer runs the iptables script once per server.
	diag   api.Diagnostics
	diagAt time.Time
	diagMu sync.Mutex

	// forwarders are the DNS proxies answering on the servers' tunnel
	// addresses, keyed by interface. A nil map means "no forwarders in this
	// manager", which is what the hand-built test managers get; production
	// initialises it in New.
	forwarders   map[string]*dnsproxy.Forwarder
	forwardersMu sync.Mutex
	// forwardersOpMu serialises start/stop/reconcile as a whole. A toggle
	// and a stop arriving together must not leave a listener behind after
	// the switch was turned off.
	forwardersOpMu sync.Mutex
}

// New loads the config from st and brings it up to the current schema. It
// does not touch the host: see Start for that.
//
// A config file that cannot be read or parsed stops the start instead of
// yielding an empty panel: the migration below saves what it was given, and
// saving an empty config over the operator's file would take every server,
// client and private key with it.
func New(settings config.Settings, st *store.Store, tools *awg.Tools) (*Manager, error) {
	m := &Manager{
		settings:   settings,
		store:      st,
		tools:      tools,
		host:       sysinfo.Default(settings.WireguardConfigDir),
		started:    time.Now(),
		statuses:   map[string]statusObservation{},
		forwarders: map[string]*dnsproxy.Forwarder{},
		detect: func() string {
			return publicip.Detect(tools.RouteSourceIP, tools.RouteSourceIP6)
		},
	}

	cfg, err := st.Load()
	if err != nil {
		return nil, err
	}
	m.cfg = cfg
	if store.Migrate(m.cfg) {
		m.saveOrLog("schema migration")
	}

	// The event bus is the panel telling itself what happened; the notifier is
	// its only consumer, and reads the webhook configuration per event so a
	// change made in the panel takes effect without a restart.
	m.events = events.New(eventLimit)
	m.notifier = notify.New(m.notifierConfig)
	m.events.Subscribe(m.notifier.Handle)

	return m, nil
}

// eventLimit is how far back the diagnostics page can look.
const eventLimit = 50

// Start does what a booting backend does once the config is in memory:
// detects the public address, brings auto-start servers up and launches the
// scheduled-suspension checker. It returns once the servers are up; the
// checker keeps running in the background for the life of the process.
func (m *Manager) Start() {
	m.setPublicIP(m.detectPublicIP())

	// The address files come before any server is brought up: awg-quick reads
	// the .conf on the way up, and a server that starts IPv4-only because of a
	// stale file would need a restart to gain its IPv6 address.
	m.reconcileIPv6Conf()

	// Same idea for the peers: the .conf and the config store are written one
	// after the other, and a crash in between leaves them disagreeing - a
	// peer that still connects but that the panel cannot see, or a client the
	// panel lists whose block the tunnel never got. Settle it before anything
	// is started from those files.
	m.reconcilePeers()

	if m.settings.AutoStart {
		m.autoStartServers()
	}

	// A server that was already up when this process started - a restart in
	// host-network mode leaves the interface behind - still needs its DNS
	// proxy, even though auto-start has nothing to do for it.
	m.reconcileDNSForwarders()

	if m.notifier != nil {
		go m.notifier.Run()
	}
	m.publish(events.PanelStarted, events.SeverityInfo,
		"The panel started",
		"The backend came up and its servers were reconciled.",
		map[string]string{"servers": fmt.Sprintf("%d", m.ServerCount())})

	go m.runTrafficSampler()
	go m.runSuspender()

	fmt.Printf("=== Environment Configuration ===\n")
	fmt.Printf("WEB_UI_PORT: %d\n", m.settings.WebUIPort)
	fmt.Printf("AUTO_START: %v\n", m.settings.AutoStart)
	fmt.Printf("DEFAULT_MTU: %d\n", m.settings.DefaultMTU)
	fmt.Printf("DEFAULT_SUBNET: %s\n", m.settings.DefaultSubnet)
	fmt.Printf("DEFAULT_PORT: %d\n", m.settings.DefaultPort)
	fmt.Printf("DNS_SERVERS: %v\n", m.settings.DNSServers)
	fmt.Printf("Detected public IP: %s\n", m.PublicIP())
}

// SaveConfig writes the config to disk. It takes the read lock itself, so it
// must not be called with mu held.
func (m *Manager) SaveConfig() error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.store.Save(m.cfg)
}

// saveOrLog saves the config where the caller has no way to report a failure.
// what names the operation whose result was about to be persisted, so the log
// line says which change is at risk of being lost on the next restart.
func (m *Manager) saveOrLog(what string) {
	if err := m.SaveConfig(); err != nil {
		fmt.Printf("Failed to persist %s: %v\n", what, err)
	}
}
