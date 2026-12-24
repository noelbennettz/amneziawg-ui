// Package accounts holds the panel's additional user accounts: what each one
// may do (permissions), which servers it may touch (scope), and the argon2id
// hash of its password. The first administrator stays owned by internal/adminpw
// and is always a super administrator; this package adds users beside it.
//
// The account file (users.json on the config volume) is read once and again
// whenever it changes, so a restore brings its accounts back without a restart
// and every edit takes effect on the next request.
package accounts

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"amneziawg-web-ui/internal/adminpw"
	"amneziawg-web-ui/internal/atomicfile"
)

// FileName is the account table on the config volume.
const FileName = "users.json"

// FileVersion is the revision of that file this build writes.
const FileVersion = 1

// Errors the HTTP layer maps to 400, 404 and 409.
var (
	ErrInvalid  = errors.New("invalid account")
	ErrConflict = errors.New("account conflict")
	ErrNotFound = errors.New("account not found")
)

// PrimaryUserID is the ID the API answers for the built-in first
// administrator. No managed account may carry it.
const PrimaryUserID = "primary"

// Bounds on managed accounts and their passwords.
const (
	MaxUsers          = 256
	MinPasswordLength = 8
	MaxPasswordLength = 1024
	checkInterval     = time.Second
)

// The roles an account can hold.
const (
	// RoleSuperAdmin does everything the built-in first administrator can,
	// including managing accounts and restoring backups.
	RoleSuperAdmin = "super_admin"
	// RoleFeature is a chosen set of permissions; Permissions carries them.
	RoleFeature = "feature"
	// RoleServerAdmin manages servers and their clients on every server (or
	// the selected ones), but not the panel's settings, backups or accounts.
	RoleServerAdmin = "server_admin"
	// RoleServerConfig edits the configuration of the selected servers: no
	// creating servers, no deleting them, no panel-wide settings.
	RoleServerConfig = "server_config"
	// RoleViewer reads everything and changes nothing.
	RoleViewer = "viewer"
)

// The permissions a route can require. They are the vocabulary the REST API
// and the panel's access checks share.
const (
	PermServersView      = "servers.view"
	PermServersCreate    = "servers.create"
	PermServersUpdate    = "servers.update"
	PermServersDelete    = "servers.delete"
	PermServersStartStop = "servers.start_stop"
	PermServerConfigView = "server_config.view"

	PermClientsView      = "clients.view"
	PermClientsCreate    = "clients.create"
	PermClientsUpdate    = "clients.update"
	PermClientsDelete    = "clients.delete"
	PermClientsState     = "clients.state"
	PermClientConfigView = "client_config.view"

	PermTrafficView     = "traffic.view"
	PermDiagnosticsView = "diagnostics.view"
	PermRefreshIP       = "system.refresh_ip"
	PermSettingsView    = "settings.view"
	PermSettingsUpdate  = "settings.update"
	PermAuditView       = "audit.view"
	PermBackupCreate    = "backup.create"
	PermBackupRestore   = "backup.restore"
	PermUsersManage     = "users.manage"
)

// allPermissions is the catalogue in the order the API and the page list it.
var allPermissions = []string{
	PermServersView,
	PermServersCreate,
	PermServersUpdate,
	PermServersDelete,
	PermServersStartStop,
	PermServerConfigView,
	PermClientsView,
	PermClientsCreate,
	PermClientsUpdate,
	PermClientsDelete,
	PermClientsState,
	PermClientConfigView,
	PermTrafficView,
	PermDiagnosticsView,
	PermRefreshIP,
	PermSettingsView,
	PermSettingsUpdate,
	PermAuditView,
	PermBackupCreate,
	PermBackupRestore,
	PermUsersManage,
}

// rolePresets are the fixed permissions of the named roles. RoleFeature and
// RoleSuperAdmin are computed separately.
var rolePresets = map[string][]string{
	RoleServerAdmin: {
		PermServersView, PermServersCreate, PermServersUpdate, PermServersDelete, PermServersStartStop,
		PermServerConfigView,
		PermClientsView, PermClientsCreate, PermClientsUpdate, PermClientsDelete, PermClientsState,
		PermClientConfigView,
		PermTrafficView, PermDiagnosticsView, PermRefreshIP,
	},
	RoleServerConfig: {
		PermServersView, PermServersUpdate, PermServersStartStop, PermServerConfigView,
		PermClientsView, PermClientsCreate, PermClientsUpdate, PermClientsDelete, PermClientsState,
		PermClientConfigView,
		PermTrafficView, PermDiagnosticsView,
	},
	RoleViewer: {
		PermServersView, PermServerConfigView,
		PermClientsView, PermClientConfigView,
		PermTrafficView, PermDiagnosticsView,
		PermSettingsView, PermAuditView,
	},
}

// Roles lists every role in the order the page offers it.
var Roles = []string{RoleSuperAdmin, RoleFeature, RoleServerAdmin, RoleServerConfig, RoleViewer}

// AllPermissions returns the complete catalogue, in order.
func AllPermissions() []string {
	return slices.Clone(allPermissions)
}

// ValidRole reports whether role is one this build knows.
func ValidRole(role string) bool {
	return slices.Contains(Roles, role)
}

// ValidPermission reports whether p is in the catalogue.
func ValidPermission(p string) bool {
	return slices.Contains(allPermissions, p)
}

// PermissionsFor is the effective permission set of a role. For RoleFeature
// custom is normalised (unknown names dropped, prerequisites added); for every
// other role custom is ignored.
func PermissionsFor(role string, custom []string) []string {
	switch role {
	case RoleSuperAdmin:
		return slices.Clone(allPermissions)
	case RoleFeature:
		return normalize(custom)
	default:
		return slices.Clone(rolePresets[role])
	}
}

// reservedPermission reports whether p must not be granted to a custom
// account. Managing accounts and handling backups are installation-wide
// powers: a restore can replace admin.hash/users.json and every server config,
// and a backup archive carries every private key and password hash, so a
// feature account with either would be able to take over the installation.
func reservedPermission(p string) bool {
	return p == PermUsersManage || p == PermBackupCreate || p == PermBackupRestore
}

// normalize removes unknown permissions, adds the prerequisites a UI flow
// needs (a client editor cannot be used without seeing the server list), and
// returns the list in catalogue order.
func normalize(in []string) []string {
	set := make(map[string]bool, len(in))
	for _, p := range in {
		if reservedPermission(p) || !ValidPermission(p) {
			continue
		}
		set[p] = true
	}

	// Client work needs the client list, and every client or server view
	// needs the server list: the page draws its clients from it.
	if set[PermClientsCreate] || set[PermClientsUpdate] || set[PermClientsDelete] || set[PermClientsState] || set[PermClientConfigView] {
		set[PermClientsView] = true
	}
	if set[PermClientsView] || set[PermServerConfigView] || set[PermServersCreate] || set[PermServersUpdate] ||
		set[PermServersDelete] || set[PermServersStartStop] || set[PermTrafficView] || set[PermDiagnosticsView] ||
		set[PermRefreshIP] {
		set[PermServersView] = true
	}
	if set[PermSettingsUpdate] {
		set[PermSettingsView] = true
	}
	// The audit log's only page is Diagnostics, which is what offers the
	// download; reading it therefore comes with that page.
	if set[PermAuditView] {
		set[PermDiagnosticsView] = true
		set[PermServersView] = true
	}

	out := make([]string, 0, len(set))
	for _, p := range allPermissions {
		if set[p] && !reservedPermission(p) {
			out = append(out, p)
		}
	}
	return out
}

// Principal is one authenticated identity as authorization sees it. It is
// rebuilt from the current account on every request, so a changed role or
// permission applies immediately.
type Principal struct {
	Username string `json:"username"`
	UserID   string `json:"user_id,omitempty"`

	Role        string   `json:"role"`
	Permissions []string `json:"permissions"`

	// ServerIDs limits the principal to those servers. Empty means every
	// server, including ones created later.
	ServerIDs []string `json:"server_ids,omitempty"`
	Builtin   bool     `json:"builtin,omitempty"`
	// Controller is set on requests authenticated with the controller token
	// or the push-mode link. Their scope is enforced by the controller route
	// table, not by account permissions.
	Controller bool `json:"-"`
	// SessionVersion is the managed account's session generation; it rides
	// in the cookie so a password or role change ends that account's sessions.
	SessionVersion uint64 `json:"-"`
}

// AllServers reports whether the principal may reach every server.
func (p Principal) AllServers() bool { return len(p.ServerIDs) == 0 }

// Has reports whether the principal carries permission p.
func (p Principal) Has(permission string) bool {
	return slices.Contains(p.Permissions, permission)
}

// CanAccessServer reports whether the principal's server scope includes id.
func (p Principal) CanAccessServer(id string) bool {
	return p.AllServers() || slices.Contains(p.ServerIDs, id)
}

// BuiltinPrincipal is the first administrator: every permission, every server.
func BuiltinPrincipal(username string) Principal {
	return Principal{
		Username:    username,
		UserID:      PrimaryUserID,
		Role:        RoleSuperAdmin,
		Permissions: AllPermissions(),
		Builtin:     true,
	}
}

// ControllerPrincipal is the identity of a controller-token or link request.
func ControllerPrincipal(username string) Principal {
	return Principal{Username: username, Role: RoleSuperAdmin, Permissions: nil, Controller: true}
}

// User is one managed account as stored.
type User struct {
	ID             string   `json:"id"`
	Username       string   `json:"username"`
	PasswordHash   string   `json:"password_hash"`
	Role           string   `json:"role"`
	Permissions    []string `json:"permissions,omitempty"`
	ServerIDs      []string `json:"server_ids,omitempty"`
	Disabled       bool     `json:"disabled,omitempty"`
	SessionVersion uint64   `json:"session_version,omitempty"`
	CreatedAt      float64  `json:"created_at"`
	UpdatedAt      float64  `json:"updated_at"`

	// hash is PasswordHash parsed once when the file is loaded.
	hash adminpw.Hash
}

// EffectivePermissions is the account's current permission set.
func (u *User) EffectivePermissions() []string {
	return PermissionsFor(u.Role, u.Permissions)
}

// Principal projects an enabled account into an authorization identity. The
// caller is responsible for refusing a disabled account before using it.
func (u *User) Principal() Principal {
	return Principal{
		Username:       u.Username,
		UserID:         u.ID,
		Role:           u.Role,
		Permissions:    u.EffectivePermissions(),
		ServerIDs:      slices.Clone(u.ServerIDs),
		SessionVersion: u.SessionVersion,
	}
}

func (u *User) clone() User {
	out := *u
	out.Permissions = slices.Clone(u.Permissions)
	out.ServerIDs = slices.Clone(u.ServerIDs)
	return out
}

// Verify checks a password against the account's parsed hash. A zero hash
// (an account that was never loaded from validated storage) never verifies.
func (u *User) Verify(password string) bool {
	return u.hash.String() != "" && u.hash.Verify(password)
}

// accountFile is the on-disk shape of users.json. Generation is the source of
// every SessionVersion handed out: it only ever moves forward and is saved
// with the file, so deleting and recreating a username cannot mint the version
// an old cookie for that name still carries.
type accountFile struct {
	Version    int    `json:"version"`
	Generation uint64 `json:"generation,omitempty"`
	Users      []User `json:"users"`
}

// Store reads and writes one account file.
type Store struct {
	path string
	now  func() time.Time

	mu         sync.RWMutex
	users      []User
	generation uint64
	loaded     bool
	checked    time.Time
	lastSize   int64
	lastMod    time.Time
	lastExist  bool
}

// Open reads the account file at path. A missing file is an installation with
// no additional accounts and comes back empty; a file that exists but cannot
// be read, parsed or validated is an error, because answering "no accounts"
// would silently lock every managed user out.
func Open(path string) (*Store, error) {
	s := &Store{path: path, now: time.Now}
	if err := s.reloadLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

// Reload reads the file again, immediately rather than after the refresh
// interval. A restore calls this so accounts from the archive are live.
func (s *Store) Reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloadLocked()
}

func (s *Store) reloadLocked() error {
	info, err := os.Stat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.users = nil
		s.loaded = true
		s.lastExist = false
		s.lastSize = 0
		s.lastMod = time.Time{}
		s.checked = s.now()
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading %s: %w", s.path, err)
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", s.path, err)
	}
	users, generation, err := parseUsers(data, s.path)
	if err != nil {
		return err
	}
	s.users = users
	s.generation = generation
	s.loaded = true
	s.lastExist = true
	s.lastSize = info.Size()
	s.lastMod = info.ModTime()
	s.checked = s.now()
	return nil
}

// refreshLocked picks up an external rewrite of the file (a restore, a hand
// edit) at most once per checkInterval. A broken or half-written file keeps
// the accounts already in force rather than locking everybody out.
func (s *Store) refreshLocked() {
	now := s.now()
	if s.checked.Add(checkInterval).After(now) {
		return
	}
	s.checked = now
	info, err := os.Stat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		if s.lastExist {
			s.users = nil
			s.lastExist = false
			s.lastSize = 0
			s.lastMod = time.Time{}
		}
		return
	}
	if err != nil {
		return
	}
	if s.lastExist && info.Size() == s.lastSize && info.ModTime().Equal(s.lastMod) {
		return
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	users, generation, err := parseUsers(data, s.path)
	if err != nil {
		return
	}
	s.users = users
	s.generation = generation
	s.lastExist = true
	s.lastSize = info.Size()
	s.lastMod = info.ModTime()
}

// Validate reports whether data is a valid account table this build can load,
// without touching the store. A backup restore calls it before replacing the
// volume's state, so an archive with a broken users.json is refused whole.
func Validate(data []byte) error {
	_, _, err := parseUsers(data, FileName)
	return err
}

func parseUsers(data []byte, path string) ([]User, uint64, error) {
	var file accountFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, 0, fmt.Errorf("parsing %s: %w", path, err)
	}
	if file.Version > FileVersion {
		return nil, 0, fmt.Errorf("parsing %s: file version %d is newer than this build (%d)", path, file.Version, FileVersion)
	}
	if len(file.Users) > MaxUsers {
		return nil, 0, fmt.Errorf("parsing %s: %d accounts, want at most %d", path, len(file.Users), MaxUsers)
	}
	seen := make(map[string]bool, len(file.Users))
	users := make([]User, 0, len(file.Users))
	generation := file.Generation
	for i := range file.Users {
		u := file.Users[i]
		if err := validateStored(&u); err != nil {
			return nil, 0, fmt.Errorf("parsing %s: account %q: %w", path, u.Username, err)
		}
		if u.SessionVersion > generation {
			generation = u.SessionVersion
		}
		key := strings.ToLower(u.Username)
		if seen[key] {
			return nil, 0, fmt.Errorf("parsing %s: duplicate username %q", path, u.Username)
		}
		seen[key] = true
		users = append(users, u)
	}
	return users, generation, nil
}

func validateStored(u *User) error {
	if u.ID == "" || u.ID == PrimaryUserID {
		return errors.New("missing or reserved id")
	}
	if _, err := uuid.Parse(u.ID); err != nil {
		return errors.New("id is not a UUID")
	}
	if err := adminpw.ValidateUserName(u.Username); err != nil {
		return err
	}
	if !ValidRole(u.Role) {
		return fmt.Errorf("unknown role %q", u.Role)
	}
	hash, err := adminpw.Parse(u.PasswordHash)
	if err != nil {
		return fmt.Errorf("password hash: %w", err)
	}
	u.hash = hash
	if u.SessionVersion == 0 {
		u.SessionVersion = 1
	}
	if u.Role == RoleSuperAdmin {
		u.Permissions = nil
		u.ServerIDs = nil
	} else if u.Role == RoleFeature {
		// users.manage was never valid on a stored custom account; refuse the
		// file as before. Backup permissions were grantable in earlier
		// releases, so drop them silently instead of bricking an existing
		// installation at startup: the account keeps its remaining grants.
		for _, p := range u.Permissions {
			if p == PermUsersManage {
				return fmt.Errorf("%w: managing accounts is reserved for super administrators", ErrInvalid)
			}
		}
		u.Permissions = normalize(u.Permissions)
	} else {
		u.Permissions = nil
	}
	return validateScope(u.Role, u.ServerIDs)
}

func validateScope(role string, serverIDs []string) error {
	if role == RoleSuperAdmin {
		return nil
	}
	if role == RoleServerConfig && len(serverIDs) == 0 {
		return errors.New("a server configuration account needs at least one server")
	}
	seen := make(map[string]bool, len(serverIDs))
	for _, id := range serverIDs {
		if strings.TrimSpace(id) == "" || strings.ContainsAny(id, " \t\r\n") {
			return errors.New("server ids cannot be empty or contain whitespace")
		}
		if seen[id] {
			return fmt.Errorf("server %q is listed twice", id)
		}
		seen[id] = true
	}
	return nil
}

// List returns every managed account, copied.
func (s *Store) List() []User {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	out := make([]User, len(s.users))
	for i := range s.users {
		out[i] = s.users[i].clone()
	}
	return out
}

// Find returns the account with this exact username, enabled or not. The
// caller checks Disabled so a failed login can still spend the same time on a
// disabled account as on any other.
func (s *Store) Find(username string) (User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	for i := range s.users {
		if s.users[i].Username == username {
			return s.users[i].clone(), true
		}
	}
	return User{}, false
}

// ByID returns the account with this ID.
func (s *Store) ByID(id string) (User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	for i := range s.users {
		if s.users[i].ID == id {
			return s.users[i].clone(), true
		}
	}
	return User{}, false
}

// CreateInput is what creating an account needs.
type CreateInput struct {
	Username    string
	Password    string
	Role        string
	Permissions []string
	ServerIDs   []string
	Disabled    bool
}

// Create adds an account and writes the file.
func (s *Store) Create(in CreateInput) (User, error) {
	if err := adminpw.ValidateUserName(in.Username); err != nil {
		return User{}, fmt.Errorf("%w: %s", ErrInvalid, err)
	}
	if err := validateNewPassword(in.Password); err != nil {
		return User{}, err
	}
	role := in.Role
	if role == "" {
		return User{}, fmt.Errorf("%w: choose a role", ErrInvalid)
	}
	if !ValidRole(role) {
		return User{}, fmt.Errorf("%w: unknown role %q", ErrInvalid, role)
	}
	perms, err := validateCustomPermissions(role, in.Permissions)
	if err != nil {
		return User{}, err
	}
	serverIDs := cleanIDs(in.ServerIDs)
	if role == RoleSuperAdmin {
		serverIDs = nil
	}
	if err := validateScope(role, serverIDs); err != nil {
		return User{}, fmt.Errorf("%w: %s", ErrInvalid, err)
	}
	hash, err := adminpw.HashPassword(in.Password)
	if err != nil {
		return User{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	if len(s.users) >= MaxUsers {
		return User{}, fmt.Errorf("%w: the panel holds at most %d additional accounts", ErrInvalid, MaxUsers)
	}
	for i := range s.users {
		if strings.EqualFold(s.users[i].Username, in.Username) {
			return User{}, fmt.Errorf("%w: the username %q is already taken", ErrConflict, in.Username)
		}
	}
	now := float64(s.now().Unix())
	nextVersion := s.generation + 1
	u := User{
		ID:             uuid.NewString(),
		Username:       in.Username,
		PasswordHash:   hash,
		Role:           role,
		Permissions:    perms,
		ServerIDs:      serverIDs,
		Disabled:       in.Disabled,
		SessionVersion: nextVersion,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := parseHashInto(&u); err != nil {
		return User{}, err
	}
	next := append(append([]User(nil), s.users...), u)
	s.generation = nextVersion
	if err := s.saveLocked(next); err != nil {
		s.generation = nextVersion - 1
		return User{}, err
	}
	s.users = next
	return u.clone(), nil
}

// UpdateInput changes an account. Nil fields stay as they are; a non-nil
// Password is hashed and replaces the stored hash.
type UpdateInput struct {
	Username    *string
	Password    *string
	Role        *string
	Permissions *[]string
	ServerIDs   *[]string
	Disabled    *bool
}

// Update edits one account and writes the file. Every update advances the
// account's session version: the next request with any of its old cookies is
// refused, so a changed password, role or scope never waits for a cookie to
// expire.
func (s *Store) Update(id string, in UpdateInput) (User, error) {
	if id == PrimaryUserID {
		return User{}, fmt.Errorf("%w: the built-in administrator is changed with WEB_UI_PASSWORD or admin reset-password", ErrInvalid)
	}
	if in.Password != nil {
		if err := validateNewPassword(*in.Password); err != nil {
			return User{}, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	idx := -1
	for i := range s.users {
		if s.users[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return User{}, ErrNotFound
	}
	u := s.users[idx].clone()
	if in.Username != nil {
		if err := adminpw.ValidateUserName(*in.Username); err != nil {
			return User{}, fmt.Errorf("%w: %s", ErrInvalid, err)
		}
		for i := range s.users {
			if i != idx && strings.EqualFold(s.users[i].Username, *in.Username) {
				return User{}, fmt.Errorf("%w: the username %q is already taken", ErrConflict, *in.Username)
			}
		}
		u.Username = *in.Username
	}
	if in.Role != nil {
		if !ValidRole(*in.Role) {
			return User{}, fmt.Errorf("%w: unknown role %q", ErrInvalid, *in.Role)
		}
		u.Role = *in.Role
		// A role change replaces what the previous role stored: custom
		// permissions belong to RoleFeature, and a server scope is refused
		// for RoleServerConfig unless the request supplies one below.
		if u.Role != RoleFeature {
			u.Permissions = nil
		} else if in.Permissions == nil && len(s.users[idx].Permissions) == 0 {
			u.Permissions = nil
		}
	}
	if in.Permissions != nil || in.Role != nil {
		var raw []string
		if in.Permissions != nil {
			raw = *in.Permissions
		} else if u.Role == RoleFeature {
			raw = s.users[idx].Permissions
		}
		perms, err := validateCustomPermissions(u.Role, raw)
		if err != nil {
			return User{}, err
		}
		u.Permissions = perms
	}
	if in.ServerIDs != nil {
		u.ServerIDs = cleanIDs(*in.ServerIDs)
	}
	if u.Role == RoleSuperAdmin {
		u.ServerIDs = nil
	}
	if err := validateScope(u.Role, u.ServerIDs); err != nil {
		return User{}, fmt.Errorf("%w: %s", ErrInvalid, err)
	}
	if in.Disabled != nil {
		u.Disabled = *in.Disabled
	}
	if in.Password != nil {
		hash, err := adminpw.HashPassword(*in.Password)
		if err != nil {
			return User{}, err
		}
		u.PasswordHash = hash
	}
	if err := parseHashInto(&u); err != nil {
		return User{}, err
	}
	nextVersion := s.generation + 1
	u.SessionVersion = nextVersion
	u.UpdatedAt = float64(s.now().Unix())

	next := append([]User(nil), s.users...)
	next[idx] = u
	s.generation = nextVersion
	if err := s.saveLocked(next); err != nil {
		s.generation = nextVersion - 1
		return User{}, err
	}
	s.users = next
	return u.clone(), nil
}

// Delete removes one account and writes the file.
func (s *Store) Delete(id string) error {
	if id == PrimaryUserID {
		return fmt.Errorf("%w: the built-in administrator cannot be deleted", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	idx := slices.IndexFunc(s.users, func(u User) bool { return u.ID == id })
	if idx < 0 {
		return ErrNotFound
	}
	next := append(append([]User(nil), s.users[:idx]...), s.users[idx+1:]...)
	if err := s.saveLocked(next); err != nil {
		return err
	}
	s.users = next
	return nil
}

// saveLocked writes the account list and updates the file fingerprint so the
// next refresh does not read back its own write.
func (s *Store) saveLocked(users []User) error {
	file := accountFile{Version: FileVersion, Generation: s.generation, Users: users}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding accounts: %w", err)
	}
	data = append(data, '\n')
	if err := atomicfile.Write(s.path, data, 0o600); err != nil {
		return fmt.Errorf("saving %s: %w", s.path, err)
	}
	if info, err := os.Stat(s.path); err == nil {
		s.lastExist = true
		s.lastSize = info.Size()
		s.lastMod = info.ModTime()
	}
	s.checked = s.now()
	return nil
}

func validateNewPassword(password string) error {
	switch {
	case len(password) < MinPasswordLength:
		return fmt.Errorf("%w: the password must be at least %d characters", ErrInvalid, MinPasswordLength)
	case len(password) > MaxPasswordLength:
		return fmt.Errorf("%w: the password is longer than %d bytes", ErrInvalid, MaxPasswordLength)
	}
	return nil
}

// validateCustomPermissions checks what RoleFeature stores. Other roles keep
// no custom list, so anything sent with them is ignored rather than refused.
func validateCustomPermissions(role string, in []string) ([]string, error) {
	if role != RoleFeature {
		return nil, nil
	}
	clean := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, p := range in {
		if reservedPermission(p) {
			return nil, fmt.Errorf("%w: account management and backups are reserved for super administrators", ErrInvalid)
		}
		if !ValidPermission(p) {
			return nil, fmt.Errorf("%w: unknown permission %q", ErrInvalid, p)
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		clean = append(clean, p)
	}
	if len(clean) == 0 {
		return nil, fmt.Errorf("%w: choose at least one permission for a custom account", ErrInvalid)
	}
	return normalize(clean), nil
}

func cleanIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseHashInto(u *User) error {
	hash, err := adminpw.Parse(u.PasswordHash)
	if err != nil {
		return fmt.Errorf("password hash: %w", err)
	}
	u.hash = hash
	return nil
}
