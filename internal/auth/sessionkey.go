package auth

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"

	"amneziawg-web-ui/internal/atomicfile"
)

// sessionKeySize is the HMAC key length: 256 bits from the operating system's
// cryptographic source, kept apart from the password hash. Deriving the cookie
// key from admin.hash made every backup archive a cookie-forgery kit; this
// secret lives on the config volume (0600), is not included in backups, and is
// rotated whenever the password changes by restore.
const sessionKeySize = 32

// fallbackSessionKey is used only when a caller did not configure a key (unit
// tests and embedders that never call WithSessionKey). It is random per
// process, so two processes do not share sessions, while guards built inside
// one test process still agree on the block they started with. Production loads
// /etc/amnezia/session.key through LoadOrCreateSessionKey.
var fallbackSessionKey = mustRandomSessionKey()

func mustRandomSessionKey() [sessionKeySize]byte {
	key, err := randomSessionKey()
	if err != nil {
		panic("auth: no randomness for the session key: " + err.Error())
	}

	var fixed [sessionKeySize]byte
	copy(fixed[:], key)
	return fixed
}

func randomSessionKey() ([]byte, error) {
	key := make([]byte, sessionKeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate session key: %w", err)
	}
	return key, nil
}

// LoadOrCreateSessionKey reads the persisted session key, creating a new
// random one with mode 0600 on first start. A file that exists but does not
// hold a valid 32-byte key is an error rather than a new key: silently
// replacing a corrupt file would end every session and hide the cause.
func LoadOrCreateSessionKey(path string) ([]byte, error) {
	if path == "" {
		return randomSessionKey()
	}
	data, err := os.ReadFile(path)
	if err == nil {
		key, err := decodeSessionKey(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	key, err := randomSessionKey()
	if err != nil {
		return nil, err
	}
	if err := writeSessionKeyFile(path, key); err != nil {
		return nil, err
	}
	return key, nil
}

func decodeSessionKey(data []byte) ([]byte, error) {
	key, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("session key is not base64: %w", err)
	}
	if len(key) != sessionKeySize {
		return nil, fmt.Errorf("session key is %d bytes, want %d", len(key), sessionKeySize)
	}
	return key, nil
}

func writeSessionKeyFile(path string, key []byte) error {
	encoded := base64.RawURLEncoding.EncodeToString(key)
	if err := atomicfile.Write(path, []byte(encoded+"\n"), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// WithSessionKey sets the random secret the session HMAC is keyed with. main
// loads it with LoadOrCreateSessionKey so sessions survive restarts; callers
// that leave it unset get the process-random fallback above.
func WithSessionKey(key []byte) Option {
	return func(a *Auth) {
		if len(key) == sessionKeySize {
			a.sessionKey = append([]byte(nil), key...)
		}
	}
}

// WithSessionKeyPath tells the guard where to persist the key when
// RotateSessionKey is called (a backup restore ends every existing session).
func WithSessionKeyPath(path string) Option {
	return func(a *Auth) { a.sessionKeyPath = path }
}

// RotateSessionKey replaces the in-memory signing key with a fresh random one,
// ending every issued cookie, and writes it to the configured path. The write
// is attempted even if the caller ignores the error, so a failed rotation
// still invalidates sessions in memory.
func (a *Auth) RotateSessionKey() error {
	key, err := randomSessionKey()
	if err != nil {
		return err
	}
	a.sessionKeyMu.Lock()
	a.sessionKey = key
	path := a.sessionKeyPath
	a.sessionKeyMu.Unlock()
	if path == "" {
		return nil
	}
	return writeSessionKeyFile(path, key)
}

func (a *Auth) signingKeyMaterial() []byte {
	a.sessionKeyMu.Lock()
	defer a.sessionKeyMu.Unlock()
	if len(a.sessionKey) == sessionKeySize {
		return a.sessionKey
	}
	return fallbackSessionKey[:]
}
