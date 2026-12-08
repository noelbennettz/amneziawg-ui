package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"amneziawg-web-ui/internal/adminpw"
)

// A hash produced by "hash-password" is what the panel accepts, and the
// password itself never appears in the output.
func TestHashPassword(t *testing.T) {
	var out bytes.Buffer
	if err := hashPassword(strings.NewReader("a password\n"), &out); err != nil {
		t.Fatalf("hashPassword: %v", err)
	}

	encoded := strings.TrimSpace(out.String())
	if strings.Contains(encoded, "a password") {
		t.Fatalf("the output carries the password: %q", encoded)
	}
	hash, err := adminpw.Parse(encoded)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !hash.Verify("a password") {
		t.Error("the printed hash does not verify the password")
	}
}

func TestHashPasswordNeedsStdin(t *testing.T) {
	var out bytes.Buffer
	if err := hashPassword(strings.NewReader(""), &out); err == nil {
		t.Error("hashPassword accepted an empty password")
	}
	if out.Len() != 0 {
		t.Errorf("hashPassword printed %q for a failed run", out.String())
	}
}

// "reset-password" writes the new hash to the file the panel reads and prints
// the password once. With WEB_UI_PASSWORD set it also says that the variable
// still wins, which is the one way the command can look like it did nothing.
func TestResetPassword(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, adminpw.FileName)
	setupPath := filepath.Join(dir, "setup-pending")
	// A first run nobody finished: reset-password is one of the ways out of
	// it, so it has to drop the pending link along with writing the hash.
	if err := os.WriteFile(setupPath, []byte(`{"expires":1,"token_sha256":"00"}`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	var out bytes.Buffer
	if err := resetPassword(path, setupPath, filepath.Join(dir, adminpw.UserFileName), false, &out); err != nil {
		t.Fatalf("resetPassword: %v", err)
	}
	if strings.Contains(out.String(), "WEB_UI_PASSWORD") {
		t.Errorf("the note about WEB_UI_PASSWORD was printed although it is unset:\n%s", out.String())
	}

	// The password the command printed is the one the panel will check.
	printed := ""
	for line := range strings.SplitSeq(out.String(), "\n") {
		if rest, ok := strings.CutPrefix(line, "New admin password: "); ok {
			printed = rest
		}
	}
	if len(printed) != adminpw.PasswordLength {
		t.Fatalf("the printed password is %q", printed)
	}
	store, firstRun, err := adminpw.Open(path, "")
	if err != nil {
		t.Fatalf("adminpw.Open: %v", err)
	}
	if firstRun {
		t.Error("the file was missing its hash")
	}
	hash, _ := store.Hash()
	if !hash.Verify(printed) {
		t.Error("the password printed by reset-password does not verify against the file it wrote")
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("%s has mode %o, want 600", path, perm)
	}

	out.Reset()
	if err := resetPassword(path, setupPath, filepath.Join(dir, adminpw.UserFileName), true, &out); err != nil {
		t.Fatalf("resetPassword: %v", err)
	}
	if !strings.Contains(out.String(), "WEB_UI_PASSWORD") {
		t.Errorf("resetPassword did not mention that WEB_UI_PASSWORD wins:\n%s", out.String())
	}

	// The pending first run is over: the file is gone, so the panel serves
	// the login page instead of /setup.
	if _, err := os.Stat(setupPath); !os.IsNotExist(err) {
		t.Errorf("%s still exists after reset-password", setupPath)
	}
}

// The banner has to say where the setup link is and what it is worth, and it
// must never carry a password: only the token, which expires.
func TestAnnounceSetupToken(t *testing.T) {
	var out bytes.Buffer
	expires := time.Date(2026, 12, 6, 15, 4, 0, 0, time.UTC)
	users, err := adminpw.OpenUser(filepath.Join(t.TempDir(), adminpw.UserFileName), "admin")
	if err != nil {
		t.Fatalf("OpenUser: %v", err)
	}
	announceSetupToken(&out, users, "the-token", expires)

	for _, want := range []string{
		"admin", "/setup?token=the-token", "works once",
		"expires at " + expires.Local().Format("2006-01-02 15:04"),
		"admin.hash", "WEB_UI_PASSWORD",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the banner does not mention %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "Password:  ") {
		t.Errorf("the banner still reads like a password line:\n%s", out.String())
	}
}

// The refusal says how to get a password, in both ways there are.
func TestExplainDefaultPassword(t *testing.T) {
	var out bytes.Buffer
	explainDefaultPassword(&out, "/etc/amnezia/admin.hash")

	for _, want := range []string{"changeme", "hash-password", "reset-password", "$$"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the refusal does not mention %q:\n%s", want, out.String())
		}
	}
}

func TestUsage(t *testing.T) {
	var out bytes.Buffer
	usage(&out)

	for _, want := range []string{"hash-password", "reset-password", "stdin"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the usage line does not mention %q:\n%s", want, out.String())
		}
	}
}

// The documented way to find the setup link is `grep -A5 'first start'` (README,
// DOCS and the website all print that command), so the token line has to stay
// within those five lines: five lines after the banner's heading are the rule,
// the User line, a blank line, the instruction and the link itself - and the
// unnamed case must not spend that room on a second line of instructions.
func TestAnnounceSetupTokenStaysInsideGrepA5(t *testing.T) {
	for _, name := range []string{"admin", ""} {
		users, err := adminpw.OpenUser(filepath.Join(t.TempDir(), adminpw.UserFileName), name)
		if err != nil {
			t.Fatalf("OpenUser(%q): %v", name, err)
		}

		var out bytes.Buffer
		announceSetupToken(&out, users, "the-token", time.Now().Add(time.Hour))

		lines := strings.Split(out.String(), "\n")
		heading, link := -1, -1
		for i, line := range lines {
			if strings.Contains(line, "first start") {
				heading = i
			}
			if strings.Contains(line, "/setup?token=the-token") {
				link = i
			}
		}
		if heading < 0 || link < 0 {
			t.Fatalf("WEB_UI_USER=%q: banner heading at %d, link at %d\n%s", name, heading, link, out.String())
		}
		if link-heading > 5 {
			t.Errorf("WEB_UI_USER=%q: the link is %d lines below 'first start', so grep -A5 misses it\n%s",
				name, link-heading, out.String())
		}
	}
}
