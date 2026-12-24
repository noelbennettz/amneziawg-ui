package manager

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"amneziawg-web-ui/internal/api"
)

const testPassphrase = "correct horse battery"

// A backup is only worth making if it comes back: the client, its peer block
// and the admin hash all have to survive the round trip.
func TestBackupRestoresWhatItSaved(t *testing.T) {
	m, _ := newTestManager(t)
	client, _, err := m.AddClient("s1", api.AddClientRequest{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := m.WriteBackup(&buf, testPassphrase); err != nil {
		t.Fatal(err)
	}
	sealed := bytes.Clone(buf.Bytes())

	if err := m.DeleteClient("s1", client.ID); err != nil {
		t.Fatal(err)
	}
	if m.ClientCount() != 0 {
		t.Fatalf("clients after the delete = %d", m.ClientCount())
	}

	result, err := m.Restore(bytes.NewReader(sealed), testPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Restored || result.Clients != 1 || result.Servers != 1 {
		t.Errorf("result = %+v", result)
	}
	if got, ok := m.Client("s1", client.ID); !ok || got.Name != "alice" {
		t.Errorf("the client did not come back: %+v, %v", got, ok)
	}

	conf, err := os.ReadFile(m.cfg.Servers[0].ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(conf, []byte(client.ClientPublicKey)) {
		t.Error("the peer is missing from the restored server config")
	}
}

// The passphrase is the only thing between an archive and its keys, so a wrong
// one is a refusal and not a partial restore.
func TestRestoreRefusesTheWrongPassphrase(t *testing.T) {
	m, _ := newTestManager(t)
	var buf bytes.Buffer
	if err := m.WriteBackup(&buf, testPassphrase); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Restore(bytes.NewReader(buf.Bytes()), "not the passphrase"); !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v, want ErrInvalid", err)
	}
	if _, err := m.Restore(bytes.NewReader([]byte("junk, not an archive")), testPassphrase); !errors.Is(err, ErrInvalid) {
		t.Errorf("junk: err = %v, want ErrInvalid", err)
	}
}

// The archive is parsed as hostile input: an entry that could write outside
// the volume is refused, and nothing is left behind.
func TestRestoreRefusesAPathOutsideTheVolume(t *testing.T) {
	m, _ := newTestManager(t)
	sealed := sealedArchive(t, testPassphrase, map[string]string{
		"MANIFEST.json":   `{"format":1,"schema_version":7}`,
		"web_config.json": `{"schema_version":7,"servers":[]}`,
		"../evil.conf":    "[Peer]\n",
	})

	if _, err := m.Restore(bytes.NewReader(sealed), testPassphrase); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(m.settings.WireguardConfigDir), "evil.conf")); err == nil {
		t.Error("the restore wrote a file outside the volume")
	}
}

// A backup from a newer panel is not something this one can promise to read.
func TestRestoreRefusesANewerSchema(t *testing.T) {
	m, _ := newTestManager(t)
	sealed := sealedArchive(t, testPassphrase, map[string]string{
		"MANIFEST.json":   `{"format":1,"schema_version":999}`,
		"web_config.json": `{"schema_version":999,"servers":[]}`,
	})

	if _, err := m.Restore(bytes.NewReader(sealed), testPassphrase); !errors.Is(err, ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
}

// Replacing the config of a tunnel that is up would leave the kernel with
// peers the panel no longer knows about, so a restore says no and stops.
func TestRestoreRefusesWhileATunnelIsUp(t *testing.T) {
	m, run := newTestManager(t)
	run.Stub("ip link show wg-test-absent", "9: wg-test-absent: <POINTOPOINT,NOARP,UP> state UNKNOWN")

	var buf bytes.Buffer
	if err := m.WriteBackup(&buf, testPassphrase); err != nil {
		t.Fatal(err)
	}
	_, err := m.Restore(bytes.NewReader(buf.Bytes()), testPassphrase)
	if !errors.Is(err, ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte("stop server")) {
		t.Errorf("error = %v, want it to say which server to stop", err)
	}
}

// Little passwords are how a backup becomes readable, so they are refused.
func TestBackupNeedsALongEnoughPassphrase(t *testing.T) {
	m, _ := newTestManager(t)
	var buf bytes.Buffer
	if err := m.WriteBackup(&buf, "short"); !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v, want ErrInvalid", err)
	}
}

// sealedArchive builds an encrypted archive with exactly the entries given, so
// a test can hand the restore something that is well-formed and still wrong.
func sealedArchive(t *testing.T, passphrase string, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	sealed, err := sealBackup(passphrase, buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

// The admin credential travels with the backup: a restore that dropped the
// login name or the password hash would bring the panel back with credentials
// its operator no longer has.
func TestBackupCarriesTheAdminCredential(t *testing.T) {
	m, _ := newTestManager(t)
	dir := t.TempDir()
	m.settings.AdminHashFile = filepath.Join(dir, "admin.hash")
	m.settings.AdminUserFile = filepath.Join(dir, "admin.user")
	hash := "$argon2id$v=19$m=8,t=1,p=1$c2FsdHNhbHQ$a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5\n"
	if err := os.WriteFile(m.settings.AdminHashFile, []byte(hash), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.settings.AdminUserFile, []byte("noel\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := m.WriteBackup(&buf, testPassphrase); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(m.settings.AdminHashFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(m.settings.AdminUserFile); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Restore(bytes.NewReader(buf.Bytes()), testPassphrase); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	restoredHash, err := os.ReadFile(m.settings.AdminHashFile)
	if err != nil {
		t.Fatalf("the password hash did not come back: %v", err)
	}
	if string(restoredHash) != hash {
		t.Errorf("the restored hash is %q", restoredHash)
	}
	restoredUser, err := os.ReadFile(m.settings.AdminUserFile)
	if err != nil {
		t.Fatalf("the login name did not come back: %v", err)
	}
	if strings.TrimSpace(string(restoredUser)) != "noel" {
		t.Errorf("the restored login name is %q", restoredUser)
	}
}

// The additional account table travels with the backup too, and a backup made
// before it existed restores to a panel with only the built-in administrator
// rather than leaving accounts the older backup never knew about.
func TestBackupCarriesTheAccountTable(t *testing.T) {
	m, _ := newTestManager(t)
	dir := t.TempDir()
	m.settings.UsersFile = filepath.Join(dir, "users.json")
	users := `{"version":1,"users":[{"id":"11111111-1111-4111-8111-111111111111","username":"alice","password_hash":"$argon2id$v=19$m=8,t=1,p=1$c2FsdHNhbHQ$a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5","role":"viewer"}]}` + "\n"
	if err := os.WriteFile(m.settings.UsersFile, []byte(users), 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := m.WriteBackup(&buf, testPassphrase); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(m.settings.UsersFile); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Restore(bytes.NewReader(buf.Bytes()), testPassphrase); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	restored, err := os.ReadFile(m.settings.UsersFile)
	if err != nil {
		t.Fatalf("users.json did not come back: %v", err)
	}
	if string(restored) != users {
		t.Errorf("restored users.json = %q, want %q", restored, users)
	}

	// A backup without users.json drops the current account table.
	old := sealedArchive(t, testPassphrase, map[string]string{
		"MANIFEST.json":   `{"format":1,"schema_version":8}`,
		"web_config.json": `{"schema_version":8,"servers":[]}`,
	})
	if _, err := m.Restore(bytes.NewReader(old), testPassphrase); err != nil {
		t.Fatalf("restoring an older backup: %v", err)
	}
	if _, err := os.Stat(m.settings.UsersFile); !os.IsNotExist(err) {
		t.Errorf("users.json survived a restore of a backup without one: %v", err)
	}
}

func TestRestoreRefusesUnsafeConfigFields(t *testing.T) {
	m, _ := newTestManager(t)
	cases := map[string]string{
		"shell interface":     `{"schema_version":8,"servers":[{"id":"s1","interface":"wg-1;touch /tmp/pwn","config_path":"` + filepath.Join(m.settings.WireguardConfigDir, "wg-s1.conf") + `"}]}`,
		"path outside volume": `{"schema_version":8,"servers":[{"id":"s1","interface":"wg-1","config_path":"` + filepath.Join(m.settings.WireguardConfigDir, "..", "escape.conf") + `"}]}`,
		"unsafe server id":    `{"schema_version":8,"servers":[{"id":"s1;id","interface":"wg-1","config_path":"` + filepath.Join(m.settings.WireguardConfigDir, "wg-s1.conf") + `"}]}`,
		"invalid subnet":      `{"schema_version":8,"servers":[{"id":"s1","interface":"wg-1","subnet":"10.0.0.0/0","config_path":"` + filepath.Join(m.settings.WireguardConfigDir, "wg-s1.conf") + `"}]}`,
	}
	for name, config := range cases {
		sealed := sealedArchive(t, testPassphrase, map[string]string{
			"MANIFEST.json":   `{"format":1,"schema_version":8}`,
			"web_config.json": config,
		})
		if _, err := m.Restore(bytes.NewReader(sealed), testPassphrase); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	sealed := sealedArchive(t, testPassphrase, map[string]string{
		"MANIFEST.json":   `{"format":1,"schema_version":8}`,
		"web_config.json": `{"schema_version":8,"servers":[]}`,
		"admin.hash":      "not-a-hash\n",
	})
	if _, err := m.Restore(bytes.NewReader(sealed), testPassphrase); !errors.Is(err, ErrInvalid) {
		t.Errorf("broken admin.hash: err = %v, want ErrInvalid", err)
	}
}

// A backup whose users.json cannot be parsed is refused whole, before the
// existing account file or anything else is replaced.
func TestRestoreRefusesABrokenAccountTable(t *testing.T) {
	m, _ := newTestManager(t)
	dir := t.TempDir()
	m.settings.UsersFile = filepath.Join(dir, "users.json")
	current := `{"version":1,"users":[]}` + "\n"
	if err := os.WriteFile(m.settings.UsersFile, []byte(current), 0o600); err != nil {
		t.Fatal(err)
	}
	sealed := sealedArchive(t, testPassphrase, map[string]string{
		"MANIFEST.json":   `{"format":1,"schema_version":8}`,
		"web_config.json": `{"schema_version":8,"servers":[]}`,
		"users.json":      `{"version":1,"users":[{"username":"broken"}]}`,
	})
	if _, err := m.Restore(bytes.NewReader(sealed), testPassphrase); !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v, want ErrInvalid", err)
	}
	got, err := os.ReadFile(m.settings.UsersFile)
	if err != nil {
		t.Fatalf("the existing account file disappeared: %v", err)
	}
	if string(got) != current {
		t.Errorf("existing account file changed to %q", got)
	}
}
