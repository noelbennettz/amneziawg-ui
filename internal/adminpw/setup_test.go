package adminpw

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// setupFiles is a pending-setup file and the hash file it will close, in a temp
// directory.
func setupFiles(t *testing.T) (*Setup, string, string) {
	t.Helper()

	dir := t.TempDir()
	pending := filepath.Join(dir, "setup-pending")
	hash := filepath.Join(dir, "admin.hash")

	return NewSetup(pending, hash), pending, hash
}

func TestIssueAndVerify(t *testing.T) {
	setup, _, _ := setupFiles(t)

	if setup.Pending() {
		t.Fatal("a fresh directory is already pending")
	}
	token, expires, err := setup.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if len(token) < 40 {
		t.Errorf("the token is %d characters, want a full 256 bits of randomness", len(token))
	}
	if !expires.After(setup.now()) {
		t.Errorf("the token expires at %v, which is not in the future", expires)
	}
	if !setup.Pending() {
		t.Error("the pending file was not written")
	}
	if !setup.Verify(token) {
		t.Error("the token it just issued does not verify")
	}
	for _, wrong := range []string{"", "nope", token + "x", token[:len(token)-1]} {
		if setup.Verify(wrong) {
			t.Errorf("Verify(%q) = true", wrong)
		}
	}

	// The file holds the digest and nothing else: a copy of it is not a way
	// in.
	data, err := os.ReadFile(setup.path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) == token || json.Valid([]byte(token)) {
		t.Error("the token itself is in the pending file")
	}
	var state setupState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatalf("the pending file is not the documented shape: %v", err)
	}
	if state.Token != tokenDigest(token) || state.Expires != expires.Unix() {
		t.Errorf("the pending file holds %+v", state)
	}
}

// Issuing again replaces the token: two links that both work would be two ways
// in, and the first one may have been read by somebody else.
func TestIssueReplacesTheToken(t *testing.T) {
	setup, _, _ := setupFiles(t)

	first, _, err := setup.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	second, _, err := setup.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if first == second {
		t.Fatal("the second Issue handed out the same token")
	}
	if setup.Verify(first) {
		t.Error("the replaced token still verifies")
	}
	if !setup.Verify(second) {
		t.Error("the current token does not verify")
	}
}

// A token stops working when its window closes, whatever the clock did to it.
func TestVerifyRefusesAnExpiredToken(t *testing.T) {
	setup, _, _ := setupFiles(t)
	issued := time.Unix(1_700_000_000, 0)
	setup.now = func() time.Time { return issued }

	token, expires, err := setup.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if !setup.Verify(token) {
		t.Fatal("the token does not verify inside its window")
	}

	setup.now = func() time.Time { return expires.Add(time.Second) }
	if setup.Verify(token) {
		t.Error("the token still verifies after its expiry")
	}
}

// A corrupt or truncated file verifies nothing rather than panicking: it is a
// file on a volume, and a half-written one is what a full disk looks like.
func TestVerifyRefusesABrokenFile(t *testing.T) {
	setup, pending, _ := setupFiles(t)
	if _, _, err := setup.Issue(); err != nil {
		t.Fatalf("Issue: %v", err)
	}
	for _, broken := range []string{"", "{", `{"expires":0,"token_sha256":"zz"}`} {
		if err := os.WriteFile(pending, []byte(broken), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		if setup.Verify("anything") {
			t.Errorf("a pending file holding %q verified a token", broken)
		}
	}
}

// Completing the first run stores the hash and closes the window: the token
// stops verifying, the panel stops serving the page, and the password the
// operator chose is the one the store checks.
func TestCompleteStoresTheHashAndClosesTheWindow(t *testing.T) {
	setup, _, hashPath := setupFiles(t)
	token, _, err := setup.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	encoded, err := HashPassword("a password of my own")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if err := setup.Complete(encoded); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if setup.Pending() {
		t.Error("the pending file survived Complete")
	}
	if setup.Verify(token) {
		t.Error("the token still verifies after Complete")
	}

	store, firstRun, err := Open(hashPath, "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if firstRun {
		t.Error("the volume is still a first run after Complete")
	}
	hash, _ := store.Hash()
	if !hash.Verify("a password of my own") {
		t.Error("the store does not verify the password that was set")
	}
}

// Clear is what a deployment whose WEB_UI_PASSWORD arrived later needs: the
// pending file goes and nothing else is touched.
func TestClear(t *testing.T) {
	setup, _, hashPath := setupFiles(t)
	if _, _, err := setup.Issue(); err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if err := setup.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if setup.Pending() {
		t.Error("the pending file survived Clear")
	}
	if err := setup.Clear(); err != nil {
		t.Errorf("Clear on a missing file = %v, want nil", err)
	}
	if _, err := os.Stat(hashPath); !os.IsNotExist(err) {
		t.Errorf("Clear wrote %s", hashPath)
	}
}
