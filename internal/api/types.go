// Package api holds the transport structures shared by the Go/Fiber backend
// and the Fyne web frontend. Both sides live in one repository, so the JSON
// contract is declared exactly once here instead of being mirrored (and
// slowly drifting) in two places.
package api

import "encoding/json"

// UnknownPublicIP is the endpoint a generated config carries when the backend
// could not detect the host's public address. It is a placeholder, not an
// address: a client that imports a config with it cannot connect, so the UI
// warns about it and Refresh IP fills it in once detection works.
const UnknownPublicIP = "YOUR_SERVER_IP"

// ObfuscationParams holds AmneziaWG obfuscation parameters.
type ObfuscationParams struct {
	Jc   int `json:"Jc"`
	Jmin int `json:"Jmin"`
	Jmax int `json:"Jmax"`
	S1   int `json:"S1"`
	S2   int `json:"S2"`
	S3   int `json:"S3"`
	S4   int `json:"S4"`
	H1   int `json:"H1"`
	H2   int `json:"H2"`
	H3   int `json:"H3"`
	H4   int `json:"H4"`
	MTU  int `json:"MTU"`
	// HeaderProtectionKey is a 32-byte base64-encoded key used by the
	// AmneziaWG 3.0 header protection mechanism. Generated automatically
	// whenever obfuscation is enabled, and must match byte-for-byte between
	// server and client.
	HeaderProtectionKey string `json:"HeaderProtectionKey,omitempty"`

	// The following are optional AmneziaWG 3.0 "client-side" tuning knobs:
	// each side of the tunnel applies them to its own behavior, so they do
	// NOT need to match between server and client. All accept either a
	// plain integer or an "a-b" range (e.g. "5-10"); empty means "use the
	// engine default".
	ContentPaddingAddition string `json:"ContentPaddingAddition,omitempty"`
	RekeyAfterTime         string `json:"RekeyAfterTime,omitempty"`
	RekeyTimeout           string `json:"RekeyTimeout,omitempty"`
	RejectAfterTime        string `json:"RejectAfterTime,omitempty"`
	KeepaliveTimeout       string `json:"KeepaliveTimeout,omitempty"`
	MaxHandshakeAttempts   string `json:"MaxHandshakeAttempts,omitempty"`
	// PersistentKeepalive overrides the hardcoded "25" written to client
	// [Peer] sections; accepts a plain integer or "a-b" range. Empty means
	// keep the default of 25.
	PersistentKeepalive string `json:"PersistentKeepalive,omitempty"`

	// The following two are AmneziaWG 3.1 additions. Both are written into
	// the server .conf and every client config from the same stored values,
	// which keeps RandomTrailers - the one of the two that has to agree on
	// both ends - in sync without any manual copying.

	// RandomTrailers appends a random number of bytes to every packet, so a
	// handshake no longer has a fixed on-the-wire length. The receiver only
	// tolerates the extra bytes when it has the same flag on - a 3.0-era
	// client (amnezia-client < 5.0.1.5, older amneziawg-android/apple) will
	// silently drop the oversized handshake.
	RandomTrailers bool `json:"RandomTrailers"`

	// DisableCookies stops the interface from ever answering with a cookie
	// reply, and disables under-load MAC2 verification altogether, removing
	// the cookie exchange as a fingerprint. Purely local behavior, but it is
	// written to both sides for consistency.
	DisableCookies bool `json:"DisableCookies"`
}

// ObfuscationRequest is the obfuscation set inside a create request. Every
// number and both switches are optional: a field that is absent is generated,
// which is what the create form sends for a field the operator left empty. It
// is a separate type from ObfuscationParams because that one is also a stored
// value and a response, where a zero is a value rather than the absence of
// one - Jc = 0 is a legal junk count, and only a pointer can tell "the
// operator chose 0" from "the form did not send it".
//
// The timing knobs are UintRange, not *string: an empty value already means
// "use the engine default" on both sides, so there is nothing to tell apart,
// but a client may write a single value either as a JSON number or as the
// string the engine reads.
type ObfuscationRequest struct {
	Jc                     *int      `json:"Jc"`
	Jmin                   *int      `json:"Jmin"`
	Jmax                   *int      `json:"Jmax"`
	S1                     *int      `json:"S1"`
	S2                     *int      `json:"S2"`
	S3                     *int      `json:"S3"`
	S4                     *int      `json:"S4"`
	H1                     *int      `json:"H1"`
	H2                     *int      `json:"H2"`
	H3                     *int      `json:"H3"`
	H4                     *int      `json:"H4"`
	ContentPaddingAddition UintRange `json:"ContentPaddingAddition,omitempty"`
	RekeyAfterTime         UintRange `json:"RekeyAfterTime,omitempty"`
	RekeyTimeout           UintRange `json:"RekeyTimeout,omitempty"`
	RejectAfterTime        UintRange `json:"RejectAfterTime,omitempty"`
	KeepaliveTimeout       UintRange `json:"KeepaliveTimeout,omitempty"`
	MaxHandshakeAttempts   UintRange `json:"MaxHandshakeAttempts,omitempty"`
	PersistentKeepalive    UintRange `json:"PersistentKeepalive,omitempty"`
	HeaderProtectionKey    string    `json:"HeaderProtectionKey,omitempty"`
	// RandomTrailers and DisableCookies are pointers so that an absent field
	// takes its default (both on) while an explicit false is kept.
	RandomTrailers *bool `json:"RandomTrailers"`
	DisableCookies *bool `json:"DisableCookies"`
}

// UintRange is one of the timing knobs: awg(8) stores each as a single value or
// an "a-b" range, and the stored set keeps that as text. A request may send a
// single value as a bare JSON number - "an integer or a range" is what the
// parameter reference says, and 25 is how a form holds that value - so both
// encodings become the text Validate already checks. A string is read as it
// is, which is how a range travels.
type UintRange string

func (r *UintRange) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*r = UintRange(text)
		return nil
	}
	// A bare number, and null: the decoder's own error is what a request
	// carrying anything else should hear.
	var number json.Number
	if err := json.Unmarshal(data, &number); err != nil {
		return err
	}
	*r = UintRange(number.String())
	return nil
}

// Server holds a WireGuard server configuration.
//
// The private key is stored in web_config.json and written into the server's
// .conf. The HTTP layer blanks it in every list, status and edit response (see
// internal/httpapi/redact.go); the only JSON that carries it is the config
// endpoint that exists to hand a config out.
type Server struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Protocol         string `json:"protocol"`
	Port             int    `json:"port"`
	Status           string `json:"status"`
	Interface        string `json:"interface"`
	ConfigPath       string `json:"config_path"`
	ServerPublicKey  string `json:"server_public_key"`
	ServerPrivateKey string `json:"server_private_key"`
	Subnet           string `json:"subnet"`
	ServerIP         string `json:"server_ip"`
	// SubnetV6 is the ULA /64 the server owns and ServerIPV6 the address it
	// takes in it - the second half of a dual-stack tunnel. Both are empty
	// only in a config the v5 migration has not touched yet.
	SubnetV6           string             `json:"subnet_v6"`
	ServerIPV6         string             `json:"server_ipv6"`
	MTU                int                `json:"mtu"`
	PublicIP           string             `json:"public_ip"`
	Endpoint           string             `json:"endpoint"`
	ObfuscationEnabled bool               `json:"obfuscation_enabled"`
	ObfuscationParams  *ObfuscationParams `json:"obfuscation_params"`
	AutoStart          bool               `json:"auto_start"`
	DNS                []string           `json:"dns"`
	// DNSViaServer makes the server itself the clients' resolver: their
	// configs carry the server's tunnel address, and the server forwards
	// their queries to the resolver it was started with. DNS above stays
	// stored so turning the switch off brings the custom list back.
	DNSViaServer    bool     `json:"dns_via_server"`
	Clients         []Client `json:"clients"`
	UnboundNATIPs   []string `json:"unbound_nat_ips"`
	UnboundNATIPsV6 []string `json:"unbound_nat_ips_v6"`
	CreatedAt       float64  `json:"created_at"`
}

// Client holds a WireGuard client configuration.
type Client struct {
	ID                 string             `json:"id"`
	Name               string             `json:"name"`
	ServerID           string             `json:"server_id"`
	ServerName         string             `json:"server_name"`
	Status             string             `json:"status"`
	CreatedAt          float64            `json:"created_at"`
	ClientPrivateKey   string             `json:"client_private_key"`
	ClientPublicKey    string             `json:"client_public_key"`
	PresharedKey       string             `json:"preshared_key"`
	ClientIP           string             `json:"client_ip"`
	ClientIPV6         string             `json:"client_ipv6"`
	ObfuscationEnabled bool               `json:"obfuscation_enabled"`
	ObfuscationParams  *ObfuscationParams `json:"obfuscation_params"`
	ApplyISettings     bool               `json:"apply_i_settings"`
	ISettings          map[string]string  `json:"i_settings"`
	AllowedIPs         string             `json:"allowed_ips"`

	// Imported marks a peer that came in with a server .conf from another
	// installation: the panel knows its public key, because that is all a
	// server config carries, and never had its private key. Such a peer can
	// be suspended, capped and deleted, but its own config cannot be handed
	// out again - the peer already has one.
	Imported bool `json:"imported,omitempty"`

	// SuspendAt is when the client expires, in epoch seconds; the pass that
	// fires it suspends the client and clears the field, so a client switched
	// back on by hand afterwards stays on.
	SuspendAt *float64 `json:"suspend_at,omitempty"`

	// TrafficLimit is how many bytes the client may use before the same pass
	// suspends it; 0 means no limit. TrafficUsed counts the bytes seen since
	// the counter was last reset, and TrafficRXBase/TrafficTXBase with
	// TrafficBaseAt are the peer counters and the moment they were read -
	// the reading the next pass differences against. A counter that went
	// backwards (interface restarted, peer re-added) rebaselines instead of
	// subtracting.
	TrafficLimit  uint64  `json:"traffic_limit"`
	TrafficUsed   uint64  `json:"traffic_used"`
	TrafficRXBase uint64  `json:"traffic_rx_base,omitempty"`
	TrafficTXBase uint64  `json:"traffic_tx_base,omitempty"`
	TrafficBaseAt float64 `json:"traffic_base_at,omitempty"`

	// SuspendReason is why the client is suspended: "manual", "expiry" or
	// "quota". Empty while it is active - and on a suspension recorded by a
	// release that did not name a reason.
	SuspendReason string `json:"suspend_reason,omitempty"`
}

// CreateServerRequest is the payload to create a new server.
type CreateServerRequest struct {
	Name     string `json:"name"`
	Port     int    `json:"port"`
	Subnet   string `json:"subnet"`
	SubnetV6 string `json:"subnet_v6"`
	MTU      int    `json:"mtu"`
	Endpoint string `json:"endpoint"`
	DNS      any    `json:"dns"`
	// DNSViaServer is the create form's switch: nil means on, because a new
	// server without a reason to use a public resolver should use the one
	// the container already has.
	DNSViaServer      *bool               `json:"dns_via_server"`
	Obfuscation       *bool               `json:"obfuscation"`
	ObfuscationParams *ObfuscationRequest `json:"obfuscation_params"`
	AutoStart         *bool               `json:"auto_start"`
}

// ImportServerRequest is a server .conf written by another installation: the
// panel keeps its interface parameters and its peers exactly as they are, so
// the clients already holding a config keep working.
type ImportServerRequest struct {
	// Name is what the card is called; empty takes the name in the config's
	// header comment, or "Imported server".
	Name string `json:"name"`
	// Config is the .conf itself.
	Config string `json:"config"`
	// AutoStart is whether the server is brought up as it is imported; nil
	// follows AUTO_START_SERVERS, like every other server.
	AutoStart *bool `json:"auto_start"`
}

// AddClientRequest is the payload to add a new client.
type AddClientRequest struct {
	Name           string            `json:"name"`
	ApplyISettings bool              `json:"apply_i_settings"`
	ISettings      map[string]string `json:"i_settings"`
	AllowedIPs     string            `json:"allowed_ips"`
	// SuspendAt is the client's expiry as an RFC 3339 time, and TrafficLimit
	// its quota in bytes. Both are optional; 0 and "" mean none, which is
	// what a client with neither a deadline nor a limit has.
	SuspendAt    *string `json:"suspend_at"`
	TrafficLimit uint64  `json:"traffic_limit"`
}

// UpdateAllowedIPsRequest is the payload to update client AllowedIPs.
type UpdateAllowedIPsRequest struct {
	AllowedIPs string `json:"allowed_ips"`
}

// UpdateISettingsRequest is the payload to update client I-settings.
type UpdateISettingsRequest struct {
	ApplyISettings *bool             `json:"apply_i_settings"`
	ISettings      map[string]string `json:"i_settings"`
}

// UpdateSuspendTimeRequest is the payload to set a client's expiry.
type UpdateSuspendTimeRequest struct {
	SuspendAt *string `json:"suspend_at"` // ISO 8601 or null
}

// UpdateServerRequest is the payload of PUT /api/servers/{id}: the settings of
// an existing server that can change without recreating it. Every field is
// optional, and nil leaves it alone.
//
// The subnet, the port and the keys are not here on purpose: changing any of
// them invalidates every config already handed out, which is what deleting and
// recreating the server is for. The endpoint is here because it is the one
// that changes by itself - a new VPS address or a name the operator only got
// round to pointing at the panel after the server existed.
type UpdateServerRequest struct {
	// Endpoint is the host clients dial; "" clears it, so the server follows
	// the detected public address again.
	Endpoint *string `json:"endpoint"`
	// DNS is the resolver list written into new client configs. It is kept
	// while DNSViaServer is on, so turning the switch off restores it.
	DNS *[]string `json:"dns"`
	// DNSViaServer switches the clients between that list and the server's
	// own tunnel address.
	DNSViaServer *bool `json:"dns_via_server"`
	// MTU may only change while the interface is down.
	MTU       *int  `json:"mtu"`
	AutoStart *bool `json:"auto_start"`
}

// UpdateClientRequest is the payload of PUT /api/servers/{id}/clients/{id}:
// everything about a client the editor can change, in one write. The three
// separate endpoints still exist, but the dialog uses this one so a rejected
// value cannot leave half of the edit applied.
type UpdateClientRequest struct {
	AllowedIPs     *string           `json:"allowed_ips"`
	ApplyISettings *bool             `json:"apply_i_settings"`
	ISettings      map[string]string `json:"i_settings"`
	// SuspendAt is an RFC 3339 time, "" clears the expiry, and an omitted
	// field leaves it as it is.
	SuspendAt *string `json:"suspend_at"`
	// TrafficLimit is the quota in bytes; 0 removes it. TrafficUsed sets the
	// counter behind it - 0 restarts it, and an omitted field leaves both
	// alone. Setting the counter also drops the sample it is differenced
	// against, so the first pass after a reset baselines instead of
	// counting the client's earlier traffic.
	TrafficLimit *uint64 `json:"traffic_limit"`
	TrafficUsed  *uint64 `json:"traffic_used"`
}

// ClientTraffic holds traffic statistics for a single client. Online is a
// handshake recent enough that the session keys are still live.
type ClientTraffic struct {
	Received      string `json:"received"`
	Sent          string `json:"sent"`
	LastHandshake string `json:"last_handshake"`
	Endpoint      string `json:"endpoint"`
	Online        bool   `json:"online"`
}

// InterfaceTraffic holds the RX/TX counters of one WireGuard interface: the
// human-readable totals a server card shows, and the raw byte counts behind
// them, which the dashboard sums over the servers and turns into a rate by
// differencing consecutive polls. The backend keeps no history - the page
// holds the window it draws.
type InterfaceTraffic struct {
	RX      string `json:"rx"`
	TX      string `json:"tx"`
	RXBytes uint64 `json:"rx_bytes"`
	TXBytes uint64 `json:"tx_bytes"`
	// UptimeSeconds is how long the interface has been up, as far as the
	// backend has seen it.
	UptimeSeconds float64 `json:"uptime_seconds"`
}

// ISettings are the optional I1-I5 signature packets, keyed "i1".."i5".
type ISettings = map[string]string

// ── Response payloads ────────────────────────────────────────────────────────

// ServerInfo is the payload of GET /api/servers/:id/info. PublicIP is the
// address the backend detected; Endpoint is what clients are actually told to
// connect to - the operator's own host name or address when they set one, the
// detected address otherwise. The two differ exactly while a custom endpoint
// is in force, and showing only the first made a working host name look as if
// the next Refresh IP had overwritten it.
type ServerInfo struct {
	ID                 string             `json:"id"`
	Name               string             `json:"name"`
	Protocol           string             `json:"protocol"`
	Port               int                `json:"port"`
	Status             string             `json:"status"`
	Interface          string             `json:"interface"`
	ConfigPath         string             `json:"config_path"`
	PublicIP           string             `json:"public_ip"`
	Endpoint           string             `json:"endpoint"`
	ServerIP           string             `json:"server_ip"`
	Subnet             string             `json:"subnet"`
	SubnetV6           string             `json:"subnet_v6"`
	ServerIPV6         string             `json:"server_ipv6"`
	MTU                int                `json:"mtu"`
	ObfuscationEnabled bool               `json:"obfuscation_enabled"`
	ObfuscationParams  *ObfuscationParams `json:"obfuscation_params"`
	ClientsCount       int                `json:"clients_count"`
	Clients            []Client           `json:"clients"`
	CreatedAt          float64            `json:"created_at"`
	PublicKey          string             `json:"public_key"`
	// DNS is what a client config receives, so it is the server's tunnel
	// address while DNSViaServer is on. The stored custom list is not
	// repeated here; the edit dialog reads it from the server itself.
	DNS              []string  `json:"dns"`
	DNSViaServer     bool      `json:"dns_via_server"`
	DefaultISettings ISettings `json:"default_i_settings"`
}

// ServerConfig is the payload of GET /api/servers/:id/config.
type ServerConfig struct {
	ServerID      string `json:"server_id"`
	ServerName    string `json:"server_name"`
	ConfigPath    string `json:"config_path"`
	ConfigContent string `json:"config_content"`
	Interface     string `json:"interface"`
	PublicKey     string `json:"public_key"`
}

// ClientConfigs is the payload of GET
// /api/servers/:id/clients/:clientId/config-both.
type ClientConfigs struct {
	ServerID          string   `json:"server_id"`
	ClientID          string   `json:"client_id"`
	ClientName        string   `json:"client_name"`
	CleanConfig       string   `json:"clean_config"`
	FullConfig        string   `json:"full_config"`
	CleanLength       int      `json:"clean_length"`
	FullLength        int      `json:"full_length"`
	CreatedAt         float64  `json:"created_at"`
	CreatedAtReadable string   `json:"created_at_readable"`
	SuspendAt         *float64 `json:"suspend_at"`
	SuspendAtReadable string   `json:"suspend_at_readable"`
	// TrafficLimit and TrafficUsed are the client's allowance and what it has
	// used of it, carried so the config page can show them next to the
	// expiry instead of sending the reader back to the row.
	TrafficLimit uint64 `json:"traffic_limit"`
	TrafficUsed  uint64 `json:"traffic_used"`
}

// ErrorResponse is what every failing endpoint returns.
type ErrorResponse struct {
	Error string `json:"error"`
}

// ClientResult is the payload of the endpoints that create or change one
// client: the client as it now stands, plus - where the change affects it -
// the regenerated .conf.
type ClientResult struct {
	Client  *Client `json:"client"`
	Config  string  `json:"config,omitempty"`
	Message string  `json:"message,omitempty"`
}

// ActionResult is the payload of the endpoints that just do something to a
// server or client and have nothing to return but the outcome.
type ActionResult struct {
	Status   string `json:"status"`
	ServerID string `json:"server_id,omitempty"`
	ClientID string `json:"client_id,omitempty"`
	Message  string `json:"message,omitempty"`
}

// IptablesTest is the payload of GET /api/system/iptables-test.
type IptablesTest struct {
	ServerID      string            `json:"server_id"`
	ServerName    string            `json:"server_name"`
	Interface     string            `json:"interface"`
	Subnet        string            `json:"subnet"`
	SubnetV6      string            `json:"subnet_v6"`
	IptablesCheck map[string]string `json:"iptables_check"`
	NAT4          NATStatus         `json:"nat4"`
	NAT6          NATStatus         `json:"nat6"`
}

// NATStatus is one family's way out of the host, as the firewall script
// decided it. State is one of:
//
//	ok           a default route and a routable source: NAT works
//	ula-only     IPv6 has only a unique local address (a Docker bridge
//	             network hands out exactly that), so clients get the tunnel
//	             and no IPv6 internet
//	no-route     no default route in this family: no forwarding rules were
//	             written
//	no-address   the uplink has no address of this family to masquerade onto
//	unavailable  ip6tables, or its nat table, is missing
//	failed       iptables rejected the rules
//	unknown      the firewall script could not be asked
//
// Uplink and Source are what the script read off the routing table; both are
// empty when there is no route.
type NATStatus struct {
	State  string `json:"state"`
	Uplink string `json:"uplink,omitempty"`
	Source string `json:"source,omitempty"`
}

// AmneziaLink is the payload of GET /api/servers/:id/clients/:clientId/link.
type AmneziaLink struct {
	VPNURL string `json:"vpn_url"`
}

// PublicIP is the payload of POST /api/system/refresh-ip.
type PublicIP struct {
	Address string `json:"public_ip"`
}

// SystemStatus is the payload of GET /api/system/status.
type SystemStatus struct {
	AWGAvailable  bool   `json:"awg_available"`
	PublicIP      string `json:"public_ip"`
	TotalServers  int    `json:"total_servers"`
	TotalClients  int    `json:"total_clients"`
	ActiveServers int    `json:"active_servers"`
	// InstanceID is this installation's stable identity, generated once and
	// kept on the config volume: the About page shows it, and a central
	// control panel keys on it when WEB_UI_CONTROLLER publishes the instance
	// document.
	InstanceID string `json:"instance_id"`
	// UptimeSeconds is how long the backend process has been running.
	UptimeSeconds float64           `json:"uptime_seconds"`
	Timestamp     float64           `json:"timestamp"`
	Environment   SystemEnvironment `json:"environment"`
}

// SystemEnvironment reports the defaults the backend was started with.
type SystemEnvironment struct {
	WebUIPort        string `json:"web_ui_port"`
	AutoStartServers bool   `json:"auto_start_servers"`
	DefaultMTU       int    `json:"default_mtu"`
	DefaultSubnet    string `json:"default_subnet"`

	DefaultPort int    `json:"default_port"`
	DefaultDNS  string `json:"default_dns"`
}

// SystemMetrics is one instantaneous reading of the host the backend runs
// on, carried in every TrafficSnapshot. CPU comes as cumulative time, like
// the traffic counters come as cumulative bytes, so the page computes the
// load over its own polling interval and the backend stores nothing between
// calls.
type SystemMetrics struct {
	CPU     CPUMetrics   `json:"cpu"`
	Memory  UsageMetrics `json:"memory"`
	Storage UsageMetrics `json:"storage"`
}

// CPUMetrics is the processor: the logical core count and the busy and total
// CPU seconds since boot, summed over all cores. The load between two
// readings is the ratio of their busy and total deltas.
type CPUMetrics struct {
	Cores        int     `json:"cores"`
	BusySeconds  float64 `json:"busy_seconds"`
	TotalSeconds float64 `json:"total_seconds"`
}

// UsageMetrics is a capacity and how much of it is in use, in bytes. Total
// is zero when the reading is unavailable.
type UsageMetrics struct {
	Total uint64 `json:"total"`
	Used  uint64 `json:"used"`
}

// TrafficSnapshot is the /api/traffic response the page polls: interface
// counters per server, peer counters per server and client, and the host's
// own gauges, so one poll feeds both the cards and the dashboard.
type TrafficSnapshot struct {
	Timestamp     float64                             `json:"timestamp"`
	ClientTraffic map[string]map[string]ClientTraffic `json:"client_traffic"`
	ServerTraffic map[string]InterfaceTraffic         `json:"server_traffic"`
	System        SystemMetrics                       `json:"system"`
}

// ── Settings, events and diagnostics ────────────────────────────────────────

// WebhookConfig is the stored webhook: the address the panel posts to, the
// secret it signs with, and which kinds of event it wants. The URL carries a
// token in most services (ntfy, Slack, Discord all do), so the HTTP layer
// masks it in every response - see SettingsView.
type WebhookConfig struct {
	Enabled bool     `json:"enabled"`
	URL     string   `json:"url"`
	Secret  string   `json:"secret"`
	Events  []string `json:"events"`
}

// PanelSettings is the panel's own configuration, stored next to the servers
// in web_config.json so that a backup of the volume carries it.
type PanelSettings struct {
	Webhook WebhookConfig `json:"webhook"`
}

// SettingsView is what GET /api/settings answers: the webhook with its secret
// blanked and its URL reduced to scheme and host.
type SettingsView struct {
	Webhook WebhookView `json:"webhook"`
}

// WebhookView is one webhook as the page may see it.
type WebhookView struct {
	Enabled bool `json:"enabled"`
	// URL is masked: "https://ntfy.sh/…" keeps the service and drops the
	// token. Empty when nothing is configured.
	URL       string   `json:"url"`
	HasSecret bool     `json:"has_secret"`
	Events    []string `json:"events"`
}

// UpdateSettingsRequest is the payload of PUT /api/settings. Every field is
// optional and an omitted one is left alone.
type UpdateSettingsRequest struct {
	Webhook *WebhookUpdate `json:"webhook"`
}

// WebhookUpdate changes a webhook. URL "" clears it; Secret nil keeps the one
// stored and Secret "" removes it; Events nil keeps the set, and an empty
// list means every kind.
type WebhookUpdate struct {
	Enabled *bool     `json:"enabled"`
	URL     *string   `json:"url"`
	Secret  *string   `json:"secret"`
	Events  *[]string `json:"events"`
}

// Event is one thing worth telling somebody about: it is what the panel keeps
// in its ring buffer for the diagnostics page and what leaves in a webhook
// payload. Time is epoch seconds.
type Event struct {
	ID       string            `json:"id"`
	Kind     string            `json:"kind"`
	Severity string            `json:"severity"`
	Title    string            `json:"title"`
	Text     string            `json:"text"`
	Data     map[string]string `json:"data,omitempty"`
	Time     float64           `json:"time"`
}

// Delivery is one attempt to hand an event to the webhook, kept so that a
// receiver that answers 500 is visible as such instead of as silence.
type Delivery struct {
	Time   float64 `json:"time"`
	Kind   string  `json:"kind"`
	Status int     `json:"status"`
	Error  string  `json:"error,omitempty"`
	Millis int64   `json:"millis"`
}

// DiagnosticCheck is one line of the diagnostics page. Severity is "ok",
// "warn", "fail" or "info"; Action says what to do about a warn or a fail and
// is empty for a check that passed.
type DiagnosticCheck struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Action   string `json:"action,omitempty"`
}

// DiagnosticServer is one server as the diagnostics page reads it: what the
// operator set, what was detected, and whether a client has reached it lately.
type DiagnosticServer struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Interface     string  `json:"interface"`
	Status        string  `json:"status"`
	Endpoint      string  `json:"endpoint"`
	Detected      string  `json:"detected"`
	Clients       int     `json:"clients"`
	LastHandshake float64 `json:"last_handshake"` // seconds ago, negative when never
}

// Diagnostics is the payload of GET /api/system/diagnostics.
type Diagnostics struct {
	GeneratedAt float64            `json:"generated_at"`
	Checks      []DiagnosticCheck  `json:"checks"`
	Servers     []DiagnosticServer `json:"servers"`
	Host        SystemMetrics      `json:"host"`
	Events      []Event            `json:"events"`
	Deliveries  []Delivery         `json:"deliveries"`
}

// BackupRequest is the payload of POST /api/backup: the passphrase the archive
// is encrypted with. It is not stored anywhere.
type BackupRequest struct {
	Passphrase string `json:"passphrase"`
}

// BackupResult is what a restore answers.
type BackupResult struct {
	Restored bool   `json:"restored"`
	Servers  int    `json:"servers"`
	Clients  int    `json:"clients"`
	Message  string `json:"message"`
}

// BuildInfo is the payload of GET /api/version, which the About page shows.
// It mirrors internal/version.Info, so the two sides agree on the JSON: the
// backend fills it from the linker, the page reads it back.
type BuildInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"build_time"`
	Go        string `json:"go"`
}

// ControllerAPIVersion is the revision of the controller contract: the shape
// of InstanceInfo and the meaning of the capability names in it. A central
// control panel reads it before anything else and refuses a revision it does
// not speak, which is what lets the document grow without a second endpoint.
//
// Revision 2 added the two modes, InstanceController.Mode, and the optional
// inventory a heartbeat carries. Revision 3 added the reply: a push-mode
// installation executes scoped requests the panel hands back with the beat.
// Revision 4 added enrolment: the reply may carry a credential the installation
// stores and uses from then on, so the value it started with can be a join key
// that stops working once it has been used. A revision 3 installation ignores
// that field and keeps sending the join key, which is why the number had to
// move rather than the field merely appearing.
const ControllerAPIVersion = 4

// InstanceInfo is what GET /api/instance answers, and the whole of the
// controller surface in this release: this installation's identity, what it
// holds, and which parts of the REST API a central control panel may drive.
// The write side is the existing API - servers, clients, traffic - reached
// with the same credentials; nothing here changes state.
type InstanceInfo struct {
	// InstanceID is the stable string generated on the config volume. It
	// survives restarts, renames and address changes, and a backup carries
	// it, so a controller can tell one installation from another for good.
	InstanceID string `json:"instance_id"`
	// APIVersion is ControllerAPIVersion at the moment of the answer.
	APIVersion int    `json:"api_version"`
	Version    string `json:"version"`
	Commit     string `json:"commit"`

	TotalServers  int `json:"total_servers"`
	TotalClients  int `json:"total_clients"`
	ActiveServers int `json:"active_servers"`
	// UptimeSeconds is how long the backend process has been running.
	UptimeSeconds float64 `json:"uptime_seconds"`
	// Timestamp is when this document was composed, in epoch seconds: what
	// tells a receiver how old a heartbeat is.
	Timestamp float64 `json:"timestamp"`

	// Capabilities names the areas a controller may use, one per REST group.
	// A name that is absent is a route group this build does not serve.
	Capabilities []string `json:"capabilities"`
	// Controller is how the management half is switched, and how much of it
	// exists: see InstanceController.
	Controller InstanceController `json:"controller"`
	// Inventory is what the installation holds, server by server and client
	// by client, and it is only ever carried by a heartbeat - GET
	// /api/instance answers without it, because a controller that can call in
	// reads /api/servers instead.
	//
	// It exists because push mode has no call-in: a panel that only receives
	// beats would otherwise know the counts and never the names. Nothing in
	// it is a secret: no private key, no preshared key, no config - the types
	// below have nowhere to put one.
	Inventory *InstanceInventory `json:"inventory,omitempty"`
}

// InstanceInventory is one installation's servers and clients as a panel sees
// them from a beat: enough to draw a fleet and decide what to ask for, and
// nothing that would let the receiver build a working tunnel on its own.
type InstanceInventory struct {
	Servers []InventoryServer `json:"servers"`
}

// InventoryServer is one server in a beat: identity, where it listens, how it
// stands, and its clients.
type InventoryServer struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Protocol     string `json:"protocol"`
	Status       string `json:"status"`
	PublicIP     string `json:"public_ip"`
	Endpoint     string `json:"endpoint"`
	Port         int    `json:"port"`
	Subnet       string `json:"subnet"`
	ClientsCount int    `json:"clients_count"`
	// Clients is the same list the panel's own dialog shows, minus every
	// key: a beat that carried a client private key would turn every
	// receiver into a credential store.
	Clients []InventoryClient `json:"clients"`
}

// InventoryClient is one client in a beat: who it is, whether it is on, what it
// has used and when it expires. Its addresses come with it because that is what
// a fleet view sorts and searches by; its keys never do.
type InventoryClient struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Status        string   `json:"status"`
	ClientIP      string   `json:"client_ip"`
	AllowedIPs    string   `json:"allowed_ips"`
	CreatedAt     float64  `json:"created_at"`
	TrafficUsed   uint64   `json:"traffic_used"`
	TrafficLimit  uint64   `json:"traffic_limit"`
	SuspendAt     *float64 `json:"suspend_at,omitempty"`
	SuspendReason string   `json:"suspend_reason,omitempty"`
	Imported      bool     `json:"imported,omitempty"`
}

// InstanceController is the management half of the instance document: the
// switch that published it, the credentials it accepts, and how much of the API
// a token reaches. All of it is deployment configuration, set where the
// container is started rather than anywhere a session can write.
type InstanceController struct {
	// Enabled is the switch: true in a document that was served at all,
	// because the answer to a disabled installation is 403. It says nothing
	// about a beat, which arrives without the switch.
	Enabled bool `json:"enabled"`
	// Mode is what the installation's configuration amounts to: "pull" when a
	// panel may call in, "push" when it only posts beats, "both" when it does
	// the two. A receiver reads it to know whether the reply's writer can be
	// called back - in push mode there is no inbound surface to call.
	Mode string `json:"mode"`
	// TokenAuth says "Authorization: Bearer <token>" is accepted on this
	// installation, so a panel needs no admin password. False means the
	// admin credential is the only way in - always false in push mode, where
	// the token is only ever sent.
	TokenAuth bool `json:"token_auth"`
	// Heartbeat says this installation posts its document, and its
	// inventory, to the receiver it was started with.
	Heartbeat bool `json:"heartbeat"`
	// RPC says the reply to a beat may carry work: scoped requests this
	// installation executes and reports on the next beat. False means the
	// panel may only read what the beat carries, which is what an older
	// build of this panel does.
	RPC bool `json:"rpc"`
	// Scopes names what the token may use. The write side of those areas is
	// the existing REST API, and this list is the whole of it: the panel's
	// settings, its audit log and backup/restore are outside every scope.
	Scopes []string `json:"scopes"`
}
