package wgconf

// This file reads a server .conf written by another installation: the
// interface block and the peers in it. It is deliberately strict about what it
// accepts - a key it silently dropped would be a tunnel whose behaviour changed
// without anybody noticing - and it preserves the parameters rather than
// generating new ones, because every client already has a config that was made
// against these.

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"amneziawg-web-ui/internal/api"
)

// ImportedPeer is one [Peer] block of such a config.
type ImportedPeer struct {
	// Name is the comment above the block, when there is one.
	Name         string
	PublicKey    string
	PresharedKey string
	// AllowedIPs are the addresses routed to this peer. The panel's model is
	// one address per stack, so anything that is not a single host is refused
	// rather than narrowed.
	AllowedIPs []string
}

// ImportedServer is a server .conf taken from another installation, as far as
// this panel can represent it.
type ImportedServer struct {
	PrivateKey string
	// Addresses are the CIDR entries of the Address line, in the order given.
	Addresses  []string
	ListenPort int
	// MTU is 0 when the config did not carry one.
	MTU int
	// Obfuscation is nil for a plain WireGuard config.
	Obfuscation *api.ObfuscationParams
	Peers       []ImportedPeer
}

// MaxImportedPeers bounds how many peers one import may carry. A VPN server
// with more clients than this is not what this panel is for, and the limit is
// what keeps a posted file from being a resource problem.
const MaxImportedPeers = 512

// obfuscationKeys maps the .conf spelling of a parameter to where it goes.
var obfuscationKeys = map[string]func(*api.ObfuscationParams, string) error{
	"Jc":                     setObfInt(func(p *api.ObfuscationParams) *int { return &p.Jc }),
	"Jmin":                   setObfInt(func(p *api.ObfuscationParams) *int { return &p.Jmin }),
	"Jmax":                   setObfInt(func(p *api.ObfuscationParams) *int { return &p.Jmax }),
	"S1":                     setObfInt(func(p *api.ObfuscationParams) *int { return &p.S1 }),
	"S2":                     setObfInt(func(p *api.ObfuscationParams) *int { return &p.S2 }),
	"S3":                     setObfInt(func(p *api.ObfuscationParams) *int { return &p.S3 }),
	"S4":                     setObfInt(func(p *api.ObfuscationParams) *int { return &p.S4 }),
	"H1":                     setObfInt(func(p *api.ObfuscationParams) *int { return &p.H1 }),
	"H2":                     setObfInt(func(p *api.ObfuscationParams) *int { return &p.H2 }),
	"H3":                     setObfInt(func(p *api.ObfuscationParams) *int { return &p.H3 }),
	"H4":                     setObfInt(func(p *api.ObfuscationParams) *int { return &p.H4 }),
	"HeaderProtectionKey":    setObfString(func(p *api.ObfuscationParams) *string { return &p.HeaderProtectionKey }),
	"ContentPaddingAddition": setObfString(func(p *api.ObfuscationParams) *string { return &p.ContentPaddingAddition }),
	"RekeyAfterTime":         setObfString(func(p *api.ObfuscationParams) *string { return &p.RekeyAfterTime }),
	"RekeyTimeout":           setObfString(func(p *api.ObfuscationParams) *string { return &p.RekeyTimeout }),
	"RejectAfterTime":        setObfString(func(p *api.ObfuscationParams) *string { return &p.RejectAfterTime }),
	"KeepaliveTimeout":       setObfString(func(p *api.ObfuscationParams) *string { return &p.KeepaliveTimeout }),
	"MaxHandshakeAttempts":   setObfString(func(p *api.ObfuscationParams) *string { return &p.MaxHandshakeAttempts }),
	"PersistentKeepalive":    setObfString(func(p *api.ObfuscationParams) *string { return &p.PersistentKeepalive }),
}

func setObfInt(field func(*api.ObfuscationParams) *int) func(*api.ObfuscationParams, string) error {
	return func(p *api.ObfuscationParams, value string) error {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("%q is not a number", value)
		}
		*field(p) = parsed
		return nil
	}
}

func setObfString(field func(*api.ObfuscationParams) *string) func(*api.ObfuscationParams, string) error {
	return func(p *api.ObfuscationParams, value string) error {
		*field(p) = value
		return nil
	}
}

// ignoredInterfaceKeys are the ones a foreign config may carry and this panel
// drops without changing what the tunnel does: routing and resolver settings
// that belong to awg-quick on a host rather than to the interface, and the
// SaveConfig flag the panel always writes as false.
var ignoredInterfaceKeys = map[string]bool{"SaveConfig": true, "DNS": true}

// ignoredPeerKeys are the peer-side equivalents.
var ignoredPeerKeys = map[string]bool{"Endpoint": true, "PersistentKeepalive": true}

// refusedKeys are the ones that would change what the interface does if they
// were dropped silently: scripts that run as root, routing tables, marks.
var refusedKeys = map[string]bool{
	"PostUp": true, "PostDown": true, "PreUp": true, "PreDown": true,
	"Table": true, "FwMark": true,
}

// ParseServerConf reads a server .conf. Errors name the line they came from:
// the whole point of the exercise is that the operator can fix the file rather
// than guess what the panel did not like.
func ParseServerConf(text string) (*ImportedServer, error) {
	out := &ImportedServer{}
	obf := &api.ObfuscationParams{}
	obfSet := map[string]bool{}
	randomTrailers, disableCookies := false, false
	boolSet := map[string]bool{}

	var (
		peers    []ImportedPeer
		section  string
		haveIfce bool
		// lastComment is the comment directly above the current line, which
		// is how other tools label a [Peer] block.
		lastComment string
	)

	for index, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			lastComment = strings.TrimSpace(strings.TrimLeft(line[1:], " "))
			continue
		}

		if strings.HasPrefix(line, "[") {
			switch strings.ToLower(line) {
			case "[interface]":
				if haveIfce {
					return nil, lineError(index, "a second [Interface] section")
				}
				haveIfce, section = true, "interface"
			case "[peer]":
				if !haveIfce {
					return nil, lineError(index, "[Peer] before [Interface]")
				}
				if len(peers) >= MaxImportedPeers {
					return nil, lineError(index, fmt.Sprintf("more than %d peers", MaxImportedPeers))
				}
				section = "peer"
				peers = append(peers, ImportedPeer{Name: peerName(lastComment)})
			default:
				return nil, lineError(index, fmt.Sprintf("%q is not a section this panel understands", line))
			}
			lastComment = ""
			continue
		}

		key, value, ok := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		lastComment = ""
		if !ok || key == "" {
			return nil, lineError(index, fmt.Sprintf("%q is not a key = value line", line))
		}
		if refusedKeys[key] {
			return nil, lineError(index, fmt.Sprintf("%s would change how the interface runs, which an import cannot keep; remove it from the source config first", key))
		}

		switch section {
		case "interface":
			if err := parseInterfaceLine(out, obf, obfSet, key, value, &randomTrailers, &disableCookies, boolSet, index); err != nil {
				return nil, err
			}
		case "peer":
			if err := parsePeerLine(&peers[len(peers)-1], key, value, index); err != nil {
				return nil, err
			}
		default:
			return nil, lineError(index, fmt.Sprintf("%s appears before any section", key))
		}
	}

	if !haveIfce {
		return nil, errors.New("the config has no [Interface] section")
	}
	if out.PrivateKey == "" {
		return nil, errors.New("the [Interface] section has no PrivateKey")
	}
	if len(out.Addresses) == 0 {
		return nil, errors.New("the [Interface] section has no Address")
	}
	if out.ListenPort == 0 {
		return nil, errors.New("the [Interface] section has no ListenPort")
	}

	obfuscation, err := finishObfuscation(obf, obfSet, randomTrailers, disableCookies, boolSet)
	if err != nil {
		return nil, err
	}
	out.Obfuscation = obfuscation
	out.Peers = peers

	return out, nil
}

func parseInterfaceLine(out *ImportedServer, obf *api.ObfuscationParams, obfSet map[string]bool, key, value string, randomTrailers, disableCookies *bool, boolSet map[string]bool, index int) error {
	switch key {
	case "PrivateKey":
		if err := checkKey(value); err != nil {
			return lineError(index, "PrivateKey: "+err.Error())
		}
		out.PrivateKey = value
	case "Address":
		for _, entry := range strings.Split(value, ",") {
			if entry = strings.TrimSpace(entry); entry != "" {
				out.Addresses = append(out.Addresses, entry)
			}
		}
	case "ListenPort":
		port, err := strconv.Atoi(value)
		if err != nil || port < 1 || port > 65535 {
			return lineError(index, fmt.Sprintf("ListenPort %q is not a port", value))
		}
		out.ListenPort = port
	case "MTU":
		mtu, err := strconv.Atoi(value)
		if err != nil {
			return lineError(index, fmt.Sprintf("MTU %q is not a number", value))
		}
		out.MTU = mtu
	case "RandomTrailers", "DisableCookies":
		on, err := parseBool(value)
		if err != nil {
			return lineError(index, fmt.Sprintf("%s: %v", key, err))
		}
		if key == "RandomTrailers" {
			*randomTrailers = on
		} else {
			*disableCookies = on
		}
		boolSet[key] = true
	default:
		if ignoredInterfaceKeys[key] {
			return nil
		}
		setter, ok := obfuscationKeys[key]
		if !ok {
			return lineError(index, fmt.Sprintf("%s is not a key this panel understands", key))
		}
		if err := setter(obf, value); err != nil {
			return lineError(index, fmt.Sprintf("%s: %v", key, err))
		}
		obfSet[key] = true
	}

	return nil
}

func parsePeerLine(peer *ImportedPeer, key, value string, index int) error {
	switch key {
	case "PublicKey":
		if err := checkKey(value); err != nil {
			return lineError(index, "PublicKey: "+err.Error())
		}
		peer.PublicKey = value
	case "PresharedKey":
		if err := checkKey(value); err != nil {
			return lineError(index, "PresharedKey: "+err.Error())
		}
		peer.PresharedKey = value
	case "AllowedIPs":
		for _, entry := range strings.Split(value, ",") {
			if entry = strings.TrimSpace(entry); entry != "" {
				peer.AllowedIPs = append(peer.AllowedIPs, entry)
			}
		}
	default:
		if ignoredPeerKeys[key] {
			return nil
		}
		return lineError(index, fmt.Sprintf("%s is not a peer key this panel understands", key))
	}

	return nil
}

// finishObfuscation decides whether the config describes an obfuscated
// interface at all. A config with any of the parameters is AmneziaWG, and the
// panel only speaks the 3.x shape: Jc/Jmin/Jmax, four paddings and header
// protection with its key. Anything older is refused rather than imported with
// parameters its clients do not expect.
func finishObfuscation(obf *api.ObfuscationParams, obfSet map[string]bool, randomTrailers, disableCookies bool, boolSet map[string]bool) (*api.ObfuscationParams, error) {
	if len(obfSet) == 0 && len(boolSet) == 0 {
		return nil, nil
	}
	if !obfSet["HeaderProtectionKey"] {
		return nil, errors.New("the config carries AmneziaWG parameters but no HeaderProtectionKey: it was written for AmneziaWG 2.0 or earlier, which this panel cannot reproduce")
	}
	for _, key := range []string{"Jc", "Jmin", "Jmax", "S1", "S2", "S3", "S4", "H1", "H2", "H3", "H4"} {
		if !obfSet[key] {
			return nil, fmt.Errorf("the config carries AmneziaWG parameters but no %s", key)
		}
	}
	obf.RandomTrailers = randomTrailers
	obf.DisableCookies = disableCookies

	return obf, nil
}

// checkKey accepts what awg accepts: 32 bytes, base64.
func checkKey(value string) error {
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(raw) != 32 {
		return errors.New("not a 32-byte base64 key")
	}

	return nil
}

func parseBool(value string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "on", "true", "yes", "1":
		return true, nil
	case "off", "false", "no", "0":
		return false, nil
	}

	return false, fmt.Errorf("%q is not on or off", value)
}

func lineError(index int, message string) error {
	return fmt.Errorf("line %d: %s", index+1, message)
}

// peerName turns the comment above a [Peer] block into a name, or "" when the
// comment is not a label at all - the panel's own markers ("# Client: name
// [id:…]") and anything with markup in it are left to the fallback.
func peerName(comment string) string {
	comment = strings.TrimSpace(comment)
	if comment == "" || strings.ContainsAny(comment, "|#;=") || strings.HasPrefix(strings.ToLower(comment), "client:") {
		return ""
	}

	return comment
}
