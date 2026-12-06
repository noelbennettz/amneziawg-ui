package adminpw

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"amneziawg-web-ui/internal/atomicfile"
)

// SetupTokenTTL is how long the token printed at startup stays usable. It is
// measured from the moment it is printed, and every start of the panel prints
// a new one: an expired token costs a restart rather than a lockout, and a
// restart is what an operator who lost the link was going to do anyway.
const SetupTokenTTL = 60 * time.Minute

// setupState is what the pending-setup file holds: the expiry and the digest of
// the token, never the token itself - the file sits on the volume next to the
// hash, and a copy of it must not be a way in.
type setupState struct {
	Expires int64  `json:"expires"`
	Token   string `json:"token_sha256"`
}

// Setup is the first-run page's credential: a token minted at startup, shown
// once in the log, and exchanged for a password the operator chooses.
//
// Two files are involved. The pending file (path) exists for exactly as long as
// the panel has no password of its own, and its presence is what makes the
// panel serve the setup page and nothing else. The hash file (hashPath) is
// where the chosen password's hash ends up, the same file WEB_UI_PASSWORD and
// reset-password work with.
type Setup struct {
	path     string
	hashPath string

	// now and ttl are the clock and the window; tests set both.
	now func() time.Time
	ttl time.Duration
}

// NewSetup returns the setup state kept in path, writing the hash to hashPath.
func NewSetup(path, hashPath string) *Setup {
	return &Setup{path: path, hashPath: hashPath, now: time.Now, ttl: SetupTokenTTL}
}

// Pending reports whether the first run is still unfinished.
func (s *Setup) Pending() bool {
	_, err := os.Stat(s.path)
	return err == nil
}

// Issue mints a token, stores only its digest and returns the plaintext. A
// second call replaces the first token: two links that both work would be two
// ways in.
func (s *Setup) Issue() (token string, expires time.Time, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", time.Time{}, fmt.Errorf("generate setup token: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(buf)
	expires = s.now().Add(s.ttl)

	data, err := json.Marshal(setupState{Expires: expires.Unix(), Token: tokenDigest(token)})
	if err != nil {
		return "", time.Time{}, err
	}
	if err := atomicfile.Write(s.path, append(data, '\n'), 0o600); err != nil {
		return "", time.Time{}, fmt.Errorf("write %s: %w", s.path, err)
	}

	return token, expires, nil
}

// Verify reports whether token is the one in force and still inside its window.
// A missing, unparsable or expired file verifies nothing.
func (s *Setup) Verify(token string) bool {
	if token == "" {
		return false
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return false
	}
	var state setupState
	if err := json.Unmarshal(data, &state); err != nil {
		return false
	}
	if s.now().Unix() > state.Expires {
		return false
	}
	want, err := hex.DecodeString(state.Token)
	if err != nil || len(want) != sha256.Size {
		return false
	}
	got := sha256.Sum256([]byte(token))

	return subtle.ConstantTimeCompare(got[:], want) == 1
}

// Complete stores the chosen password's hash and closes the window: the pending
// file goes, so the setup page stops being served and the token stops working.
//
// The hash is written first. A crash between the two leaves a token that still
// verifies and a hash that already works; the next start reissues a token, and
// the panel is reachable either way.
func (s *Setup) Complete(encoded string) error {
	if err := WriteHash(s.hashPath, encoded); err != nil {
		return err
	}
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", s.path, err)
	}

	return nil
}

// Clear drops the pending file without setting a password, which is what a
// deployment whose WEB_UI_PASSWORD was configured later needs: an environment
// variable an operator spelled out beats a leftover first run.
func (s *Setup) Clear() error {
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", s.path, err)
	}

	return nil
}

// tokenDigest is what the pending file holds: a fast hash is enough because the
// token itself is 256 bits of randomness no one can guess.
func tokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))

	return hex.EncodeToString(sum[:])
}
