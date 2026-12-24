package auth

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The session key is an installation secret of its own, not something
// recovered from admin.hash: two guards sharing the same password but different
// keys must not accept each other's cookies.
func TestSessionKeyIsIndependentOfThePasswordHash(t *testing.T) {
	now := time.Unix(testNow, 0)
	first := New(fixedUser(testUser), testStore(testHash), WithSessionKey(bytes.Repeat([]byte{0x11}, sessionKeySize)))
	second := New(fixedUser(testUser), testStore(testHash), WithSessionKey(bytes.Repeat([]byte{0x22}, sessionKeySize)))
	token := testIssue(first, now)
	if !testSessionValid(first, token, now) {
		t.Fatal("the issuer rejected its own session")
	}
	if testSessionValid(second, token, now) {
		t.Fatal("a guard with a different installation key accepted the cookie")
	}
}

func TestSessionKeyFileIsCreatedPersistedAndRotated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.key")
	first, err := LoadOrCreateSessionKey(path)
	if err != nil {
		t.Fatalf("LoadOrCreateSessionKey: %v", err)
	}
	if len(first) != sessionKeySize {
		t.Fatalf("key length = %d, want %d", len(first), sessionKeySize)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("session key mode = %o, want 600", info.Mode().Perm())
	}
	again, err := LoadOrCreateSessionKey(path)
	if err != nil || !bytes.Equal(first, again) {
		t.Fatalf("key changed across load: %v, equal=%v", err, bytes.Equal(first, again))
	}

	a := New(fixedUser(testUser), testStore(testHash), WithSessionKey(first), WithSessionKeyPath(path))
	now := time.Unix(testNow, 0)
	token := testIssue(a, now)
	if err := a.RotateSessionKey(); err != nil {
		t.Fatalf("RotateSessionKey: %v", err)
	}
	if testSessionValid(a, token, now) {
		t.Error("a session survived a session-key rotation")
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := decodeSessionKey(onDisk)
	if err != nil || bytes.Equal(rotated, first) {
		t.Fatalf("rotated key on disk = %v, err=%v", base64.RawURLEncoding.EncodeToString(rotated), err)
	}
}
