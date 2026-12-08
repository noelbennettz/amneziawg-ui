package adminpw

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateUserName(t *testing.T) {
	valid := []string{"admin", "bob", "noel-bennett", "运维", strings.Repeat("a", MaxUserLength)}
	for _, name := range valid {
		if err := ValidateUserName(name); err != nil {
			t.Errorf("ValidateUserName(%q) = %v, want nil", name, err)
		}
	}

	invalid := map[string]string{
		"empty":       "",
		"space":       "two words",
		"colon":       "ad:min",
		"tab":         "ad\tmin",
		"newline":     "admin\n",
		"too long":    strings.Repeat("a", MaxUserLength+1),
		"control":     "ad\x01min",
		"carriage":    "ad\rmin",
		"trailing ws": "admin ",
	}
	for what, name := range invalid {
		if err := ValidateUserName(name); err == nil {
			t.Errorf("%s: ValidateUserName(%q) = nil, want an error", what, name)
		}
	}
}

// The name comes from WEB_UI_USER when it is set, from the file otherwise, and
// from the default when there is neither - which is what leaves a fresh
// deployment with nobody named yet.
func TestOpenUserResolvesTheName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, UserFileName)

	users, err := OpenUser(path, "")
	if err != nil {
		t.Fatalf("OpenUser: %v", err)
	}
	if users.User() != DefaultUser {
		t.Errorf("User() = %q, want the default %q", users.User(), DefaultUser)
	}
	if users.Chosen() {
		t.Error("an empty volume reports a chosen name")
	}

	if err := WriteUser(path, "chosen-here"); err != nil {
		t.Fatalf("WriteUser: %v", err)
	}
	users, err = OpenUser(path, "")
	if err != nil {
		t.Fatalf("OpenUser: %v", err)
	}
	if users.User() != "chosen-here" || !users.Chosen() {
		t.Errorf("User() = %q, Chosen() = %v, want the stored name", users.User(), users.Chosen())
	}

	// The environment wins over the file, and is never written to it.
	users, err = OpenUser(path, "from-env")
	if err != nil {
		t.Fatalf("OpenUser: %v", err)
	}
	if users.User() != "from-env" || !users.Chosen() {
		t.Errorf("User() = %q, Chosen() = %v, want the environment's name", users.User(), users.Chosen())
	}
	if err := users.Set("another"); err == nil {
		t.Error("Set replaced a name that came from WEB_UI_USER")
	}
}

func TestOpenUserRefusesAnUnusableEnvName(t *testing.T) {
	for _, env := range []string{"two words", "ad:min", strings.Repeat("a", MaxUserLength+1)} {
		if _, err := OpenUser(filepath.Join(t.TempDir(), UserFileName), env); err == nil {
			t.Errorf("OpenUser with WEB_UI_USER=%q = nil, want an error", env)
		}
	}
}

// The name chosen on the first-run page is written where a restart reads it,
// and the running panel adopts it without one.
func TestSetWritesAndAdoptsTheName(t *testing.T) {
	path := filepath.Join(t.TempDir(), UserFileName)
	users, err := OpenUser(path, "")
	if err != nil {
		t.Fatalf("OpenUser: %v", err)
	}

	if err := users.Set("  noel  "); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := users.User(); got != "noel" {
		t.Errorf("User() = %q after Set, want it trimmed", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if strings.TrimSpace(string(data)) != "noel" {
		t.Errorf("%s holds %q", path, data)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("%s has mode %o, want 600", path, perm)
	}

	// A restart reads the same name back.
	again, err := OpenUser(path, "")
	if err != nil {
		t.Fatalf("OpenUser: %v", err)
	}
	if again.User() != "noel" {
		t.Errorf("a new store reads %q, want noel", again.User())
	}
}

// A name rewritten from a shell reaches the running panel, like the password
// file does; a broken one keeps the name in force instead of locking anybody
// out.
func TestUserStorePicksUpARewrittenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), UserFileName)
	if err := WriteUser(path, "first"); err != nil {
		t.Fatalf("WriteUser: %v", err)
	}
	users, err := OpenUser(path, "")
	if err != nil {
		t.Fatalf("OpenUser: %v", err)
	}
	now := time.Now()
	users.now = func() time.Time { return now }

	if got := users.User(); got != "first" {
		t.Fatalf("User() = %q, want first", got)
	}

	if err := WriteUser(path, "second"); err != nil {
		t.Fatalf("WriteUser: %v", err)
	}
	now = now.Add(2 * userCheckInterval)
	if got := users.User(); got != "second" {
		t.Errorf("User() = %q after the file was rewritten, want second", got)
	}

	// A file that no longer parses leaves the last good name alone.
	if err := os.WriteFile(path, []byte("two words\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	now = now.Add(2 * userCheckInterval)
	if got := users.User(); got != "second" {
		t.Errorf("User() = %q after an unusable file, want the name already in force", got)
	}
}

// Closing the setup page without a name - which "reset-password" does - leaves
// the default written down rather than implicit.
func TestEnsureUserWritesTheDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), UserFileName)

	name, err := EnsureUser(path)
	if err != nil {
		t.Fatalf("EnsureUser: %v", err)
	}
	if name != DefaultUser {
		t.Errorf("EnsureUser = %q, want %q", name, DefaultUser)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if strings.TrimSpace(string(data)) != DefaultUser {
		t.Errorf("%s holds %q, want the default", path, data)
	}

	// An existing name is returned and left alone.
	if err := WriteUser(path, "kept"); err != nil {
		t.Fatalf("WriteUser: %v", err)
	}
	if name, err := EnsureUser(path); err != nil || name != "kept" {
		t.Errorf("EnsureUser = (%q, %v), want the stored name", name, err)
	}
}
