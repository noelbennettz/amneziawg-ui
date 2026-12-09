// Package wgconf renders and edits the WireGuard .conf files the backend
// writes: the server interface, the peer blocks appended to it, and the
// client configs handed out. It knows the file format and nothing about the
// servers and clients the files describe.
package wgconf

import (
	"fmt"
	"strings"

	"amneziawg-web-ui/internal/api"
)

// Peer blocks in a server's .conf are introduced by a comment that names the
// client they belong to, and that comment is how this code finds a block
// again when the client is removed or suspended. The client's name is not an
// identity: two clients may share one, and a name is free text that can
// contain anything the operator typed. So the marker carries the client ID as
// well, and every lookup matches on that.
//
//	# Client: alice [id:ab12cd]
//	[Peer]
//	PublicKey = ...
//
// A comment without an ID - hand-written, or left by something else - still
// delimits a block, so removing the peer above it cannot swallow it, but it
// never matches a client.

const peerMarkerPrefix = "# Client:"

// PeerMarker renders the comment introducing a client's peer block.
func PeerMarker(name, clientID string) string {
	return fmt.Sprintf("%s %s [id:%s]", peerMarkerPrefix, name, clientID)
}

// ParsePeerMarker splits a marker line into the client name and ID. ok is
// false for any other line; id is empty for a marker that carries none.
func ParsePeerMarker(line string) (name, id string, ok bool) {
	trimmed := strings.TrimSpace(line)
	rest, ok := strings.CutPrefix(trimmed, peerMarkerPrefix)
	if !ok {
		return "", "", false
	}
	rest = strings.TrimSpace(rest)

	if strings.HasSuffix(rest, "]") {
		if head, tail, found := strings.Cut(rest[:len(rest)-1], "[id:"); found {
			return strings.TrimSpace(head), strings.TrimSpace(tail), true
		}
	}
	return rest, "", true
}

// MarkerMatches reports whether a marker line introduces this client's block.
// Only the ID decides: a name is neither unique nor trusted input.
func MarkerMatches(line string, client *api.Client) bool {
	_, id, ok := ParsePeerMarker(line)
	return ok && id != "" && id == client.ID
}

// SplitPeerBlock finds the client's peer block and returns the config lines
// with the block removed, plus the block itself. The block runs from its
// marker to the line before the next block, trailing blank lines excluded, so
// removing it cannot swallow the peer that follows.
func SplitPeerBlock(lines []string, client *api.Client) (rest, block []string, found bool) {
	start := -1
	for i, line := range lines {
		if MarkerMatches(line, client) {
			start = i
			break
		}
	}
	if start < 0 {
		return lines, nil, false
	}

	end := blockEnd(lines, start)
	block = trimTrailingBlank(lines[start:end])
	rest = append(append([]string{}, lines[:start]...), lines[end:]...)
	return trimTrailingBlank(rest), block, true
}

// startsPeerBlock reports whether line opens a peer section.
func startsPeerBlock(line string) bool {
	return strings.EqualFold(strings.TrimSpace(line), "[Peer]")
}

// blockEnd is the index just past the block starting at i.
//
// A block ends where the next one begins: at a client marker, at a [Peer] line
// that opens a section of its own, or at a comment that introduces that
// section. The first [Peer] after a marker belongs to that block - the marker
// introduces it - so only a second one counts. Without that, a peer somebody
// wrote by hand right after a marked block was treated as part of it:
// suspending that client took the hand-written peer out of the config with it.
func blockEnd(lines []string, i int) int {
	section := startsPeerBlock(lines[i])
	for j := i + 1; j < len(lines); j++ {
		if _, _, isMarker := ParsePeerMarker(lines[j]); isMarker {
			return j
		}
		if startsPeerBlock(lines[j]) {
			if section {
				return j
			}
			section = true
			continue
		}
		if section && isComment(lines[j]) && nextPeerSection(lines, j) {
			return j
		}
	}
	return len(lines)
}

// isComment reports whether line is a comment that is not a client marker.
func isComment(line string) bool {
	if _, _, isMarker := ParsePeerMarker(line); isMarker {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(line), "#")
}

// nextPeerSection reports whether the next line with content after i opens a
// [Peer] section. Blank lines and comments in between belong to that section.
func nextPeerSection(lines []string, i int) bool {
	for j := i + 1; j < len(lines); j++ {
		trimmed := strings.TrimSpace(lines[j])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		return startsPeerBlock(lines[j])
	}
	return false
}

func trimTrailingBlank(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// RetagPeerBlock rewrites a stored block's marker from the client as it is
// now, so a client renamed while suspended comes back under its current name.
func RetagPeerBlock(block []string, client *api.Client) []string {
	out := append([]string{}, block...)
	for i, line := range out {
		if _, _, ok := ParsePeerMarker(line); ok {
			out[i] = PeerMarker(client.Name, client.ID)
			break
		}
	}
	return out
}

// PeerBlock renders the block a server's .conf gets for one client, marker
// included, with a leading blank line so it never runs into the previous
// section.
//
// A client without a preshared key gets no PresharedKey line at all: the line
// with an empty value is not a key, and awg refuses the whole config over it.
// An empty key is what an imported peer has - the server config it came from
// carried only the public key.
func PeerBlock(client *api.Client, allowedIPs string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "\n%s\n[Peer]\nPublicKey = %s\n", PeerMarker(client.Name, client.ID), client.ClientPublicKey)
	if client.PresharedKey != "" {
		fmt.Fprintf(&sb, "PresharedKey = %s\n", client.PresharedKey)
	}
	fmt.Fprintf(&sb, "AllowedIPs = %s\n", allowedIPs)

	return sb.String()
}

// peerValue returns the value of a "Key = value" line in a peer block.
func peerValue(block []string, key string) (string, bool) {
	for _, line := range block {
		if k, v, ok := strings.Cut(line, "="); ok && strings.EqualFold(strings.TrimSpace(k), key) {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

// RewritePeerForClient checks a stored peer block against the client and
// returns it as that client's block should look now: the marker is retagged,
// the preshared key and the allowed addresses are taken from the model.
//
// The public key is the one line that is not rewritten but compared. A stored
// block is read back by client ID, and IDs are short - so a block belonging to
// somebody else must be refused rather than relabelled: relabelled, it would
// admit a stranger's key under a name and an address this panel believes it
// controls.
func RewritePeerForClient(block []string, client *api.Client) ([]string, error) {
	pub, ok := peerValue(block, "PublicKey")
	if !ok {
		return nil, fmt.Errorf("the stored block of %s has no PublicKey line", client.ID)
	}
	if pub != client.ClientPublicKey {
		return nil, fmt.Errorf("the stored block of %s holds %s, not that client's public key %s",
			client.ID, pub, client.ClientPublicKey)
	}

	out := RetagPeerBlock(block, client)
	// A client the model has no address for is one the panel never finished
	// creating; the stored line is better than "/32" alone.
	allowed := ""
	if client.ClientIP != "" {
		allowed = PeerAllowedIPs(client)
	}
	for i, line := range out {
		key, _, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "PresharedKey":
			out[i] = "PresharedKey = " + client.PresharedKey
		case "AllowedIPs":
			if allowed != "" {
				out[i] = "AllowedIPs = " + allowed
			}
		}
	}
	return out, nil
}
