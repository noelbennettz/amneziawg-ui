package api

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

// This file and generate.go hold the AmneziaWG rules both sides of the app
// need: the create form checks them before a request goes out, the backend
// checks them again before it writes a config file. They live here with the
// wire types, for the same reason those do - a rule stated twice is a rule
// that drifts, and the two copies disagreeing is exactly the bug the user
// would see as "the form let me, the server did not".
//
// The limits are what the engine accepts, not what the docs advise: the
// recommended values belong in the form's captions, and a deliberate
// departure from them is a legitimate config nothing here should block.
// Sources are the AmneziaWG 3.1 parameter reference
// (docs.amnezia.org/documentation/amnezia-wg) and amneziawg-go itself.
const (
	// MinPort and MaxPort bound a server's UDP listen port; awg-quick fails
	// on anything outside them, but only once the server is started.
	MinPort = 1
	MaxPort = 65535

	// MinMTU and MaxMTU bound a server's tunnel MTU.
	MinMTU = 1280
	MaxMTU = 1440

	// MaxUint16 caps Jc, Jmin, Jmax, S1-S4 and both ends of every range-typed
	// timing knob: that is the width awg(8) stores them in.
	MaxUint16 = 65535

	// MinPadding is what AmneziaWG 3.x header protection needs from each of
	// S1-S4: the cipher takes its 12-byte nonce from the start of that
	// padding.
	MinPadding = 12

	// MinHeader and MaxHeader bound H1-H4, which are uint32 and must differ
	// from each other. 1-4 are the plain WireGuard message types, which
	// AmneziaWG reads as "custom headers off" - what the 3.1 docs recommend
	// leaving them at when header protection is on, so they are accepted
	// rather than rejected.
	MinHeader = 1
	MaxHeader = 4294967295

	// MaxCPSCount caps the byte count of <r>, <rc> and <rd>. It is this
	// application's ceiling: amneziawg-go accepts any non-negative count.
	MaxCPSCount = 1000
)

// Validate reports every rule the parameter set breaks at the given MTU, so a
// form can show them together rather than one per attempt. An empty result
// means the engine will accept it.
func (p *ObfuscationParams) Validate(mtu int) []string {
	if p == nil {
		return []string{"obfuscation parameters are required"}
	}

	var problems []string

	for _, field := range []struct {
		name  string
		value int
		lo    int
	}{
		{"Jc", p.Jc, 0},
		{"Jmin", p.Jmin, 1},
		{"Jmax", p.Jmax, 1},
		{"S1", p.S1, MinPadding},
		{"S2", p.S2, MinPadding},
		{"S3", p.S3, MinPadding},
		{"S4", p.S4, MinPadding},
	} {
		if field.value < field.lo || field.value > MaxUint16 {
			problems = append(problems, fmt.Sprintf("%s (%d) must be in [%d, %d]", field.name, field.value, field.lo, MaxUint16))
		}
	}

	if !(p.Jmin < p.Jmax && p.Jmax <= mtu) {
		problems = append(problems, fmt.Sprintf("Jmin (%d) must be less than Jmax (%d), and Jmax <= MTU (%d)", p.Jmin, p.Jmax, mtu))
	}
	if p.S1 > mtu-148 {
		problems = append(problems, fmt.Sprintf("S1 (%d) must fit MTU-148 (%d)", p.S1, mtu-148))
	}
	if p.S2 > mtu-92 {
		problems = append(problems, fmt.Sprintf("S2 (%d) must fit MTU-92 (%d)", p.S2, mtu-92))
	}
	// S4 rides on every transport packet, so the whole packet has to fit the
	// path the tunnel runs over: tunnel MTU + transport overhead + S4 must
	// stay under the 1500 a normal path carries. Without this the generator
	// happily emitted S4=15 for a 1440 MTU - 1515 bytes on the wire, which is
	// fragmented on every full-size packet, the exact signature AmneziaWG
	// exists to avoid. Above about 1425 there is no room left for the 12-byte
	// minimum padding, so obfuscation and that MTU cannot both hold.
	if p.S4 > AssumedPathMTU-TransportPacketBytes-mtu {
		problems = append(problems, fmt.Sprintf(
			"S4 (%d) does not fit a %d-byte path: tunnel MTU %d + %d bytes of transport overhead + S4 must stay under %d",
			p.S4, AssumedPathMTU, mtu, TransportPacketBytes, AssumedPathMTU))
	}
	// The one combination the engine cannot tell apart: S2+92 would land on
	// S1+148.
	if p.S1+56 == p.S2 {
		problems = append(problems, fmt.Sprintf("S1 + 56 (%d) must not equal S2 (%d)", p.S1+56, p.S2))
	}

	// H1-H4 replace the message type field of every packet type, and the
	// engine refuses two that overlap.
	seen := map[int]string{}
	for _, header := range []struct {
		name  string
		value int
	}{{"H1", p.H1}, {"H2", p.H2}, {"H3", p.H3}, {"H4", p.H4}} {
		switch other, clash := seen[header.value]; {
		case header.value < MinHeader || header.value > MaxHeader:
			problems = append(problems, fmt.Sprintf("%s (%d) must be in [%d, %d]", header.name, header.value, MinHeader, MaxHeader))
		case clash:
			problems = append(problems, fmt.Sprintf("%s (%d) must differ from %s", header.name, header.value, other))
		default:
			seen[header.value] = header.name
		}
	}

	for _, knob := range [][2]string{
		{"ContentPaddingAddition", p.ContentPaddingAddition},
		{"RekeyAfterTime", p.RekeyAfterTime},
		{"RekeyTimeout", p.RekeyTimeout},
		{"RejectAfterTime", p.RejectAfterTime},
		{"KeepaliveTimeout", p.KeepaliveTimeout},
		{"MaxHandshakeAttempts", p.MaxHandshakeAttempts},
		{"PersistentKeepalive", p.PersistentKeepalive},
	} {
		if knob[1] == "" {
			continue // empty means "use the engine default"
		}
		if problem := ValidateUintRange(knob[0], knob[1]); problem != "" {
			problems = append(problems, problem)
		}
	}

	// The header protection key is the one free-form string in this set, and
	// it is written into the server's .conf as "HeaderProtectionKey = <it>".
	// Anything but a 32-byte base64 key - a newline above all - would put a
	// line of the caller's choosing in the [Interface] section, and awg-quick
	// runs PostUp/PreUp from there as root. So the shape is checked here, not
	// sanitised later: a mangled key is a tunnel that will not come up, and
	// failing the request is the honest answer.
	if p.HeaderProtectionKey != "" {
		if problem := ValidateKey("HeaderProtectionKey", p.HeaderProtectionKey); problem != "" {
			problems = append(problems, problem)
		}
	}

	return problems
}

// keyBytes is what every WireGuard key is: 32 bytes of curve25519 material.
const keyBytes = 32

// ValidateKey checks that value is a base64 key of the right size, and nothing
// else. It is the only shape that may be written into a config as a bare
// value, which makes it the one place a newline could have turned data into a
// directive.
func ValidateKey(name, value string) string {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil || len(key) != keyBytes {
		return fmt.Sprintf("%s must be a base64-encoded %d-byte key", name, keyBytes)
	}
	return ""
}

// MaxAllowedIPs bounds the routes one client config may carry. A client needs
// a handful - the full tunnel is two - and a list nobody can read is one the
// .conf, the QR code and the vpn:// link all repeat.
const MaxAllowedIPs = 64

// ValidateAllowedIPs reports the first problem in a client's AllowedIPs field,
// or "" when it is fine. The field is a comma separated list of IPv4 or IPv6
// CIDRs and is written into the client's .conf verbatim: an entry the engine
// cannot parse is a tunnel that will not start on the user's machine, which is
// not something the panel should hand out and call "updated". An empty value
// is the full-tunnel default and is accepted.
func ValidateAllowedIPs(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}

	entries := 0
	for entry := range strings.SplitSeq(trimmed, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return "AllowedIPs has an empty entry - remove the stray comma"
		}
		ip, _, err := net.ParseCIDR(entry)
		if err != nil || ip == nil {
			return fmt.Sprintf("AllowedIPs entry %q is not a CIDR such as 10.0.0.0/24 or ::/0", entry)
		}
		entries++
		if entries > MaxAllowedIPs {
			return fmt.Sprintf("AllowedIPs has more than %d entries", MaxAllowedIPs)
		}
	}
	return ""
}

var uintRangePattern = regexp.MustCompile(`^(\d+)(?:-(\d+))?$`)

// ValidateUintRange checks one of the optional timing knobs against what
// awg(8) stores it in - a pair of uint16s - and returns an empty string when
// the value is fine. The pattern alone would let "70000" or "64-0" through.
func ValidateUintRange(key, value string) string {
	match := uintRangePattern.FindStringSubmatch(value)
	if match == nil {
		return fmt.Sprintf("%s (%s) must be an integer or an \"a-b\" range", key, value)
	}

	lo, err := strconv.Atoi(match[1])
	if err != nil || lo > MaxUint16 {
		return fmt.Sprintf("%s (%s) must be in [0, %d]", key, value, MaxUint16)
	}
	if match[2] == "" {
		return ""
	}

	hi, err := strconv.Atoi(match[2])
	if err != nil || hi > MaxUint16 {
		return fmt.Sprintf("%s (%s) must be in [0, %d]", key, value, MaxUint16)
	}
	if hi < lo {
		return fmt.Sprintf("%s (%s) is a reversed range: the second bound must not be smaller than the first", key, value)
	}
	return ""
}

// ── Custom signature packets (I1-I5) ─────────────────────────────────────────

// cpsTags is the tag set amneziawg-go's obfBuilders map holds, and the value
// is whether the tag takes a byte count as its argument. b/t/r/rc/rd are the
// five the AmneziaWG docs describe; d, ds and dz are in the same map but copy
// or measure a source buffer, and an I-packet is built with no source, so they
// contribute nothing there. They are accepted anyway - the engine accepts
// them, and refusing a config it would have run is not this app's job.
var cpsTags = map[string]bool{
	"b": false, "t": false, "d": false, "ds": false,
	"r": true, "rc": true, "rd": true, "dz": true,
}

// ValidateISettings reports the problems in a whole I1-I5 set. An empty entry
// means "skip this packet", which is how I2-I5 ship by default.
func ValidateISettings(settings ISettings) []string {
	var problems []string
	for key := range settings {
		switch key {
		case "i1", "i2", "i3", "i4", "i5":
		default:
			// The renderer writes i1-i5 and nothing else, so a key spelled
			// any other way would be stored and silently dropped - a typo
			// the operator would only notice as a packet that never goes out.
			problems = append(problems, fmt.Sprintf("%q is not one of i1-i5", key))
		}
	}
	for i := 1; i <= 5; i++ {
		key := fmt.Sprintf("i%d", i)
		if spec := strings.TrimSpace(settings[key]); spec != "" {
			if problem := ValidateCPS(strings.ToUpper(key), spec); problem != "" {
				problems = append(problems, problem)
			}
		}
	}
	return problems
}

// ValidateCPS checks one I1-I5 value against the grammar amneziawg-go parses
// in newObfChain, so a typo is caught before it reaches a client .conf and
// surfaces there as a tunnel that will not start. It returns an empty string
// when the value is fine, and prefixes any problem with key.
//
// It is stricter than the engine on exactly one point: a non-empty value that
// holds no tags at all parses cleanly upstream and quietly produces no packet,
// which can only ever be a mistake.
func ValidateCPS(key, spec string) string {
	fail := func(format string, args ...any) string {
		return fmt.Sprintf("%s: %s", key, fmt.Sprintf(format, args...))
	}

	// A value is written into a client .conf as "I<n> = <value>", so a
	// newline would end the line and start a directive of the caller's
	// choosing - PostUp runs on the machine that imports that config. The
	// grammar below already treats anything outside a tag as filler, which
	// is exactly why this has to be a separate check.
	for _, r := range spec {
		if r < 0x20 || r == 0x7f {
			return fail("control characters (a newline above all) are not part of a packet spec")
		}
	}

	tags := 0
	for rest := spec; ; {
		open := strings.IndexByte(rest, '<')
		if open == -1 {
			break
		}
		closing := strings.IndexByte(rest[open:], '>')
		if closing == -1 {
			return fail("tag %q is missing its closing \">\"", rest[open:])
		}

		fields := strings.Fields(rest[open+1 : open+closing])
		rest = rest[open+closing+1:]
		if len(fields) == 0 {
			return fail("empty tag \"<>\"")
		}

		name := fields[0]
		takesCount, known := cpsTags[name]
		if !known {
			return fail("unknown tag \"<%s>\"; the tags are <b 0x...>, <t>, <r N>, <rc N> and <rd N>", name)
		}

		switch {
		case name == "b":
			if problem := checkHexTag(fields); problem != "" {
				return fail("%s", problem)
			}
		case takesCount:
			if problem := checkCountTag(name, fields); problem != "" {
				return fail("%s", problem)
			}
		}
		tags++
	}

	if tags == 0 {
		return fail("no tags - a value like \"<b 0x00ff><r 20>\" is what builds the packet, and text outside tags is ignored")
	}
	return ""
}

func checkHexTag(fields []string) string {
	if len(fields) < 2 {
		return "<b> needs a hex sequence, e.g. <b 0xf6ab3267fa>"
	}
	digits := strings.TrimPrefix(fields[1], "0x")
	switch {
	case digits == "":
		return "<b> needs a hex sequence, e.g. <b 0xf6ab3267fa>"
	case len(digits)%2 != 0:
		return fmt.Sprintf("<b %s> has an odd number of hex digits - one byte is two of them", fields[1])
	}
	if _, err := hex.DecodeString(digits); err != nil {
		return fmt.Sprintf("<b %s> is not hexadecimal", fields[1])
	}
	return ""
}

func checkCountTag(name string, fields []string) string {
	if len(fields) < 2 {
		return fmt.Sprintf("<%s> needs a byte count, e.g. <%s 20>", name, name)
	}
	count, err := strconv.Atoi(fields[1])
	if err != nil {
		return fmt.Sprintf("<%s %s> needs a byte count", name, fields[1])
	}
	if count < 0 || count > MaxCPSCount {
		return fmt.Sprintf("<%s %d> must be in [0, %d]", name, count, MaxCPSCount)
	}
	return ""
}
