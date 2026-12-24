package manager

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/scrypt"

	"amneziawg-web-ui/internal/accounts"
	"amneziawg-web-ui/internal/adminpw"
	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/atomicfile"
	"amneziawg-web-ui/internal/events"
	"amneziawg-web-ui/internal/store"
	"amneziawg-web-ui/internal/version"
)

// Backup and restore of everything the panel owns.
//
// The whole service is one volume, so a backup is that volume: the config that
// holds every key and client, the per-server .conf files, the parked peers of
// suspended clients, and the admin password hash. A backup that cannot be
// restored is a false sense of safety, so the archive is a documented format
// rather than an opaque blob, and restoring it is a first-class operation.
//
// Format: the magic "AWGBACKUP1", a 16-byte salt, a 12-byte nonce, and the
// tar.gz of the volume sealed with ChaCha20-Poly1305 under a key derived from
// the operator's passphrase with scrypt (N=2^15, r=8, p=1). Documented in
// DOCS.md, including the twenty lines it takes to open one without this
// panel - a backup nobody else can read is a backup that locks its owner in.
const (
	backupMagic   = "AWGBACKUP1"
	backupVersion = 1
	// backupLimit caps what a restore will read: the state of a panel with
	// thousands of clients is still well under this, and an upload that is
	// not is not a panel backup.
	backupLimit = 32 << 20
	// entryLimit caps one file inside the archive.
	entryLimit = 1 << 20
	// minPassphrase keeps a backup from being encrypted with "1".
	minPassphrase = 8
	// Directory entries inside the archive. Restore maps them onto the paths
	// this installation actually uses, so a backup made on one machine
	// restores onto a volume laid out on another.
	configEntry    = "web_config.json"
	adminEntry     = "admin.hash"
	userEntry      = "admin.user"
	usersEntry     = "users.json"
	manifestEntry  = "MANIFEST.json"
	peerDirEntry   = "amneziawg"
	suspendedEntry = "amneziawg/suspended"
)

// backupManifest is the file a restore reads first: it says what this is and
// what it was made from, without having to parse the rest.
type backupManifest struct {
	Format        int    `json:"format"`
	CreatedAt     string `json:"created_at"`
	SchemaVersion int    `json:"schema_version"`
	Version       string `json:"version"`
	Commit        string `json:"commit"`
	Servers       int    `json:"servers"`
	Clients       int    `json:"clients"`
}

// WriteBackup writes the encrypted archive of the panel's state to w.
func (m *Manager) WriteBackup(w io.Writer, passphrase string) error {
	if len(passphrase) < minPassphrase {
		return fmt.Errorf("%w: the passphrase must be at least %d characters", ErrInvalid, minPassphrase)
	}
	plain, err := m.backupArchive()
	if err != nil {
		return err
	}
	sealed, err := sealBackup(passphrase, plain)
	if err != nil {
		return err
	}
	_, err = w.Write(sealed)
	return err
}

// backupArchive builds the tar.gz of the state, unencrypted.
func (m *Manager) backupArchive() ([]byte, error) {
	// Write the config out first: every mutation saves it, but a backup is
	// the one place where "the file says the same thing as memory" has to be
	// true by construction rather than by habit.
	if err := m.SaveConfig(); err != nil {
		return nil, fmt.Errorf("saving the config before the backup: %w", err)
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	add := func(name string, mode int64, data []byte) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data)), ModTime: time.Now()}); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}

	// The manifest first: a reader knows what it has before reading the rest.
	build := version.Current()
	manifest := backupManifest{
		Format:    backupVersion,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Version:   build.Version,
		Commit:    build.Commit,
		Servers:   m.ServerCount(),
		Clients:   m.ClientCount(),
	}
	if saved, err := m.store.Load(); err == nil {
		manifest.SchemaVersion = saved.SchemaVersion
	}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := add(manifestEntry, 0o600, encoded); err != nil {
		return nil, err
	}

	// web_config.json is what makes this a panel backup rather than a pile of
	// files; without it there is nothing to restore.
	configData, err := os.ReadFile(m.store.Path())
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", m.store.Path(), err)
	}
	if err := add(configEntry, 0o600, configData); err != nil {
		return nil, err
	}

	// The admin hash, when the panel generated one: without it a restored
	// panel comes back with whatever WEB_UI_PASSWORD the new container was
	// started with.
	if m.settings.AdminHashFile != "" {
		if data, err := os.ReadFile(m.settings.AdminHashFile); err == nil {
			if err := add(adminEntry, 0o600, data); err != nil {
				return nil, err
			}
		}
	}

	// The login name chosen on the first-run page, when there is one. A
	// restore that dropped it would bring the panel back answering to a name
	// its operator never chose.
	if m.settings.AdminUserFile != "" {
		if data, err := os.ReadFile(m.settings.AdminUserFile); err == nil {
			if err := add(userEntry, 0o600, data); err != nil {
				return nil, err
			}
		}
	}

	// The managed accounts (roles, scopes and password hashes), when the
	// panel has any. Restoring a backup from before accounts existed leaves
	// the panel with only the built-in administrator, as that backup was.
	if m.settings.UsersFile != "" {
		if data, err := os.ReadFile(m.settings.UsersFile); err == nil {
			if err := add(usersEntry, 0o600, data); err != nil {
				return nil, err
			}
		}
	}

	for _, dir := range []struct{ entry, path string }{
		{peerDirEntry, m.settings.WireguardConfigDir},
		{suspendedEntry, filepath.Join(m.settings.WireguardConfigDir, "suspended")},
	} {
		entries, err := os.ReadDir(dir.path)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".conf") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir.path, entry.Name()))
			if err != nil {
				return nil, fmt.Errorf("reading %s: %w", entry.Name(), err)
			}
			if err := add(dir.entry+"/"+entry.Name(), 0o600, data); err != nil {
				return nil, err
			}
		}
	}

	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Restore replaces the panel's state with the archive in r.
//
// It refuses while any interface is up: replacing the config under a running
// tunnel would leave the kernel with peers the panel no longer knows about,
// and a half-applied restore is worse than none. The tree it replaces is kept
// beside the volume, so a restore that turns out to be the wrong backup can be
// undone from a shell.
func (m *Manager) Restore(r io.Reader, passphrase string) (api.BackupResult, error) {
	data, err := io.ReadAll(io.LimitReader(r, backupLimit+1))
	if err != nil {
		return api.BackupResult{}, fmt.Errorf("reading the upload: %w", err)
	}
	if len(data) > backupLimit {
		return api.BackupResult{}, fmt.Errorf("%w: the upload is larger than %d MB", ErrInvalid, backupLimit>>20)
	}

	plain, err := openBackup(passphrase, data)
	if err != nil {
		return api.BackupResult{}, err
	}
	files, manifest, err := readBackupArchive(plain)
	if err != nil {
		return api.BackupResult{}, err
	}
	if manifest.SchemaVersion > store.SchemaVersion {
		return api.BackupResult{}, fmt.Errorf("%w: this backup comes from a newer panel (schema %d, this one %d)", ErrConflict, manifest.SchemaVersion, store.SchemaVersion)
	}
	// Validate every file that can carry security-sensitive state before the
	// old volume is touched: an account table this build cannot load, a
	// malformed admin hash/name, or a web_config.json whose interface/path
	// fields would reach a shell or leave the volume must not leave a panel
	// that cannot start or that executes an injected command.
	if err := m.validateRestoreFiles(files); err != nil {
		return api.BackupResult{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}

	// Refuse under a running tunnel. The status cache is not enough here: the
	// kernel is the authority on whether an interface exists.
	for _, srv := range m.copyServers() {
		if m.tools.InterfaceUp(srv.Interface) {
			return api.BackupResult{}, fmt.Errorf("%w: stop server %q first - a restore cannot replace the config of a running tunnel", ErrConflict, srv.Name)
		}
	}

	st, err := m.stashState()
	if err != nil {
		// stashState may have moved some entries before failing; put those
		// back instead of leaving the live volume without them.
		if backErr := m.unstashState(st); backErr != nil {
			return api.BackupResult{}, fmt.Errorf("%w (and putting the previous state back failed: %v; it is kept in %s)", err, backErr, st.root)
		}
		return api.BackupResult{}, err
	}
	if err := m.applyBackup(files); err != nil {
		// Put the old tree back: a failed restore must not leave the panel
		// with half of each.
		if backErr := m.unstashState(st); backErr != nil {
			return api.BackupResult{}, fmt.Errorf("%w (and putting the previous state back failed: %v; it is kept in %s)", err, backErr, st.root)
		}
		return api.BackupResult{}, err
	}
	if err := m.reloadAfterRestore(); err != nil {
		// Keep the old tree until the new one has loaded: a failure here must
		// also roll back, not leave the volume in the new broken state.
		if backErr := m.unstashState(st); backErr != nil {
			return api.BackupResult{}, fmt.Errorf("%w (and putting the previous state back failed: %v; it is kept in %s)", err, backErr, st.root)
		}
		if cfg, loadErr := m.store.Load(); loadErr == nil {
			m.mu.Lock()
			m.cfg = cfg
			m.mu.Unlock()
		}
		return api.BackupResult{}, err
	}
	os.RemoveAll(st.root)

	result := api.BackupResult{
		Restored: true,
		Servers:  m.ServerCount(),
		Clients:  m.ClientCount(),
		Message:  "the state was restored and the servers were reconciled",
	}
	m.publish(events.BackupRestored, events.SeverityInfo,
		"A backup was restored",
		fmt.Sprintf("The panel restored a backup made %s: %d servers, %d clients.", manifest.CreatedAt, result.Servers, result.Clients),
		map[string]string{"servers": fmt.Sprintf("%d", result.Servers), "clients": fmt.Sprintf("%d", result.Clients)})
	return result, nil
}

// reloadAfterRestore reloads the config from the restored file and brings the
// servers back the way a start would, without restarting the container.
func (m *Manager) reloadAfterRestore() error {
	cfg, err := m.store.Load()
	if err != nil {
		return fmt.Errorf("loading the restored config: %w", err)
	}

	m.mu.Lock()
	m.cfg = cfg
	m.mu.Unlock()

	if store.Migrate(m.cfg) {
		m.saveOrLog("restored config migration")
	}
	m.reconcileIPv6Conf()
	m.reconcilePeers()
	if m.settings.AutoStart {
		m.autoStartServers()
	}
	return nil
}

// validateRestoreFiles checks the security-sensitive entries of an archive
// before anything on disk changes.
func (m *Manager) validateRestoreFiles(files map[string][]byte) error {
	if data, ok := files[usersEntry]; ok {
		if err := accounts.Validate(data); err != nil {
			return err
		}
	}
	if data, ok := files[adminEntry]; ok {
		hash, err := adminpw.Parse(string(data))
		if err != nil {
			return fmt.Errorf("admin.hash: %w", err)
		}
		if hash.Verify("changeme") {
			return fmt.Errorf("admin.hash: refusing the old default password")
		}
	}
	if data, ok := files[userEntry]; ok {
		if err := adminpw.ValidateUserName(strings.TrimSpace(string(data))); err != nil {
			return fmt.Errorf("admin.user: %w", err)
		}
	}
	if data, ok := files[configEntry]; ok {
		if err := m.validateRestoredConfig(data); err != nil {
			return fmt.Errorf("%s: %w", configEntry, err)
		}
	}
	return nil
}

// validateRestoredConfig rejects a restored web_config.json that could make a
// later operation write outside the volume or pass a shell metacharacter to
// awg-quick/ip/iptables.
func (m *Manager) validateRestoredConfig(data []byte) error {
	var cfg store.AppConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return err
	}
	w := cfg.Settings.Webhook
	if _, err := validateWebhookURL(w.URL); err != nil {
		return err
	}
	if w.Enabled && w.URL == "" {
		return fmt.Errorf("an enabled webhook has no address")
	}
	if len(w.Secret) > maxSecret {
		return fmt.Errorf("the webhook signing secret is too long")
	}
	if len(w.Events) > 0 {
		if _, err := validateKinds(w.Events); err != nil {
			return err
		}
	}
	configDir := filepath.Clean(m.settings.WireguardConfigDir)
	for i := range cfg.Servers {
		srv := &cfg.Servers[i]
		if !safeRestoreToken(srv.ID, 64) {
			return fmt.Errorf("server id %q is not a safe identifier", srv.ID)
		}
		if !safeInterfaceName(srv.Interface) {
			return fmt.Errorf("server %q has an unsafe interface name %q", srv.ID, srv.Interface)
		}
		if srv.ConfigPath != "" {
			clean := filepath.Clean(srv.ConfigPath)
			if !filepath.IsAbs(clean) {
				return fmt.Errorf("server %q has a relative config path %q", srv.ID, srv.ConfigPath)
			}
			rel, err := filepath.Rel(configDir, clean)
			if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.ContainsRune(rel, filepath.Separator) {
				return fmt.Errorf("server %q config path %q is outside %s", srv.ID, srv.ConfigPath, configDir)
			}
		}
		if srv.Subnet != "" {
			if _, err := api.ParseSubnet(srv.Subnet); err != nil {
				return fmt.Errorf("server %q: %w", srv.ID, err)
			}
		}
		if srv.SubnetV6 != "" {
			if _, err := api.ParseSubnetV6(srv.SubnetV6); err != nil {
				return fmt.Errorf("server %q: %w", srv.ID, err)
			}
		}
		if srv.Port != 0 && (srv.Port < api.MinPort || srv.Port > api.MaxPort) {
			return fmt.Errorf("server %q has port %d outside %d-%d", srv.ID, srv.Port, api.MinPort, api.MaxPort)
		}
		if srv.MTU != 0 && (srv.MTU < api.MinMTU || srv.MTU > api.MaxMTU) {
			return fmt.Errorf("server %q has MTU %d outside %d-%d", srv.ID, srv.MTU, api.MinMTU, api.MaxMTU)
		}
		for j := range srv.Clients {
			if !safeRestoreToken(srv.Clients[j].ID, 64) {
				return fmt.Errorf("server %q has a client with an unsafe id %q", srv.ID, srv.Clients[j].ID)
			}
		}
	}
	return nil
}

// safeInterfaceName allows the names Linux accepts safely in a command line
// and in a file name: generated interfaces are wg-<6 hex>, but old/test
// configs may carry letters, digits, underscore, dash or dot. No spaces, no
// path separators, no shell characters, and at most IFNAMSIZ-1 bytes.
func safeInterfaceName(name string) bool {
	if name == "" || len(name) > 15 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func safeRestoreToken(value string, maxLen int) bool {
	if value == "" || len(value) > maxLen {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// stash is the tree a restore moved aside, and where it went.
type stash struct {
	root    string
	entries []string // base names, relative to root
}

// stashState moves the panel's files into a directory beside the volume.
func (m *Manager) stashState() (stash, error) {
	root := filepath.Join(filepath.Dir(m.settings.WireguardConfigDir), fmt.Sprintf("restore-%d", time.Now().Unix()))
	if err := os.MkdirAll(root, 0o700); err != nil {
		return stash{}, fmt.Errorf("preparing %s: %w", root, err)
	}

	st := stash{root: root}
	for _, path := range []string{m.store.Path(), m.settings.AdminHashFile, m.settings.AdminUserFile, m.settings.UsersFile, m.settings.WireguardConfigDir} {
		if path == "" {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			continue
		}
		name := filepath.Base(path)
		if err := os.Rename(path, filepath.Join(root, name)); err != nil {
			return st, fmt.Errorf("moving %s aside: %w", path, err)
		}
		st.entries = append(st.entries, name)
	}
	return st, nil
}

// unstashState puts a moved-aside tree back where it was.
func (m *Manager) unstashState(st stash) error {
	for _, name := range st.entries {
		original, err := m.originalPath(name)
		if err != nil {
			return err
		}
		if err := os.RemoveAll(original); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(original), 0o755); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(st.root, name), original); err != nil {
			return fmt.Errorf("putting %s back: %w", original, err)
		}
	}
	return nil
}

// applyBackup writes the archive's files onto the volume.
func (m *Manager) applyBackup(files map[string][]byte) error {
	for name, data := range files {
		path, err := m.backupPath(name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("creating %s: %w", filepath.Dir(path), err)
		}
		if err := atomicfile.Write(path, data, 0o600); err != nil {
			return fmt.Errorf("writing %s: %w", path, err)
		}
	}
	return nil
}

// backupPath maps an entry of the archive onto this installation's layout, so
// a backup made on one machine restores onto another's paths.
func (m *Manager) backupPath(name string) (string, error) {
	switch {
	case name == configEntry:
		return m.store.Path(), nil
	case name == adminEntry:
		if m.settings.AdminHashFile == "" {
			return "", fmt.Errorf("%w: this installation has no admin hash file", ErrInvalid)
		}
		return m.settings.AdminHashFile, nil
	case name == userEntry:
		if m.settings.AdminUserFile == "" {
			return "", fmt.Errorf("%w: this installation has no login name file", ErrInvalid)
		}
		return m.settings.AdminUserFile, nil
	case name == usersEntry:
		if m.settings.UsersFile == "" {
			return "", fmt.Errorf("%w: this installation has no users file", ErrInvalid)
		}
		return m.settings.UsersFile, nil
	case strings.HasPrefix(name, peerDirEntry+"/"):
		rest := strings.TrimPrefix(name, peerDirEntry+"/")
		if strings.HasPrefix(rest, "suspended/") {
			return filepath.Join(m.settings.WireguardConfigDir, "suspended", filepath.Base(rest)), nil
		}
		return filepath.Join(m.settings.WireguardConfigDir, filepath.Base(rest)), nil
	}
	return "", fmt.Errorf("%w: %q is not part of a panel backup", ErrInvalid, name)
}

// originalPath is where a stashed base name came from.
func (m *Manager) originalPath(name string) (string, error) {
	switch {
	case name == filepath.Base(m.store.Path()):
		return m.store.Path(), nil
	case m.settings.AdminHashFile != "" && name == filepath.Base(m.settings.AdminHashFile):
		return m.settings.AdminHashFile, nil
	case m.settings.AdminUserFile != "" && name == filepath.Base(m.settings.AdminUserFile):
		return m.settings.AdminUserFile, nil
	case m.settings.UsersFile != "" && name == filepath.Base(m.settings.UsersFile):
		return m.settings.UsersFile, nil
	case name == filepath.Base(m.settings.WireguardConfigDir):
		return m.settings.WireguardConfigDir, nil
	}
	return "", fmt.Errorf("cannot tell where %q came from", name)
}

// sealBackup encrypts the tar.gz under a key derived from the passphrase.
func sealBackup(passphrase string, plain []byte) ([]byte, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key, err := scrypt.Key([]byte(passphrase), salt, 1<<15, 8, 1, chacha20poly1305.KeySize)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}

	out := make([]byte, 0, len(backupMagic)+len(salt)+len(nonce)+len(plain)+aead.Overhead())
	out = append(out, backupMagic...)
	out = append(out, salt...)
	out = append(out, nonce...)
	return aead.Seal(out, nonce, plain, []byte(backupMagic)), nil
}

// openBackup is the other half of sealBackup.
func openBackup(passphrase string, sealed []byte) ([]byte, error) {
	head := len(backupMagic) + 16 + chacha20poly1305.NonceSize
	if len(sealed) < head || string(sealed[:len(backupMagic)]) != backupMagic {
		return nil, fmt.Errorf("%w: this file is not an amneziawg-ui backup", ErrInvalid)
	}
	salt := sealed[len(backupMagic) : len(backupMagic)+16]
	nonce := sealed[len(backupMagic)+16 : head]

	key, err := scrypt.Key([]byte(passphrase), salt, 1<<15, 8, 1, chacha20poly1305.KeySize)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nonce, sealed[head:], []byte(backupMagic))
	if err != nil {
		return nil, fmt.Errorf("%w: the passphrase does not open this backup", ErrInvalid)
	}
	return plain, nil
}

// readBackupArchive unpacks the tar.gz into memory, refusing anything that
// could escape the volume or grow past the caps. A backup is a file somebody
// uploads; it is parsed as hostile input even when it says it is ours.
func readBackupArchive(plain []byte) (map[string][]byte, backupManifest, error) {
	gz, err := gzip.NewReader(bytes.NewReader(plain))
	if err != nil {
		return nil, backupManifest{}, fmt.Errorf("%w: the archive is not readable", ErrInvalid)
	}
	defer gz.Close()

	files := map[string][]byte{}
	var manifest backupManifest
	haveManifest := false
	total := 0

	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, backupManifest{}, fmt.Errorf("%w: the archive is damaged", ErrInvalid)
		}
		name := header.Name
		if header.Typeflag != tar.TypeReg {
			return nil, backupManifest{}, fmt.Errorf("%w: %q is not a regular file", ErrInvalid, name)
		}
		if strings.Contains(name, "..") || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
			return nil, backupManifest{}, fmt.Errorf("%w: %q has no business in a backup", ErrInvalid, name)
		}
		if header.Size < 0 || header.Size > entryLimit {
			return nil, backupManifest{}, fmt.Errorf("%w: %q is larger than the %d KB a single file may be", ErrInvalid, name, entryLimit>>10)
		}
		data, err := io.ReadAll(io.LimitReader(tr, entryLimit))
		if err != nil {
			return nil, backupManifest{}, fmt.Errorf("%w: %q cannot be read", ErrInvalid, name)
		}
		total += len(data)
		if total > backupLimit {
			return nil, backupManifest{}, fmt.Errorf("%w: the archive expands past %d MB", ErrInvalid, backupLimit>>20)
		}

		if name == manifestEntry {
			if err := json.Unmarshal(data, &manifest); err != nil {
				return nil, backupManifest{}, fmt.Errorf("%w: the manifest is not readable", ErrInvalid)
			}
			if manifest.Format != backupVersion {
				return nil, backupManifest{}, fmt.Errorf("%w: the manifest names format %d, this panel writes %d", ErrInvalid, manifest.Format, backupVersion)
			}
			haveManifest = true
			continue
		}
		files[name] = data
	}

	if !haveManifest {
		return nil, backupManifest{}, fmt.Errorf("%w: the archive has no manifest", ErrInvalid)
	}
	if _, ok := files[configEntry]; !ok {
		return nil, backupManifest{}, fmt.Errorf("%w: the archive has no web_config.json", ErrInvalid)
	}
	return files, manifest, nil
}
