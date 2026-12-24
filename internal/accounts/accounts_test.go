package accounts

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPermissionPresetsAndPrerequisites(t *testing.T) {
	all := AllPermissions()
	if !slices.Contains(all, PermUsersManage) || !slices.Contains(all, PermBackupRestore) {
		t.Fatalf("catalogue is missing permissions: %v", all)
	}
	if feature := PermissionsFor(RoleFeature, AllPermissions()); slices.Contains(feature, PermUsersManage) || slices.Contains(feature, PermBackupCreate) || slices.Contains(feature, PermBackupRestore) {
		t.Fatalf("a custom account can be offered a reserved permission: %v", feature)
	}

	// A named role has its fixed set and ignores a custom list.
	if got := PermissionsFor(RoleViewer, []string{PermServersCreate}); slices.Contains(got, PermServersCreate) {
		t.Fatalf("viewer gained a write permission from the custom list: %v", got)
	}
	if got := PermissionsFor(RoleSuperAdmin, nil); len(got) != len(all) {
		t.Fatalf("super admin has %d permissions, want %d", len(got), len(all))
	}
	if got := PermissionsFor(RoleServerConfig, nil); slices.Contains(got, PermServersDelete) || slices.Contains(got, PermServersCreate) {
		t.Fatalf("server_config can create or delete servers: %v", got)
	}
	if got := PermissionsFor(RoleServerAdmin, nil); slices.Contains(got, PermSettingsUpdate) || slices.Contains(got, PermUsersManage) || slices.Contains(got, PermBackupRestore) {
		t.Fatalf("server_admin gained a panel-wide permission: %v", got)
	}

	// Prerequisites are added, unknown names and users.manage are dropped.
	got := PermissionsFor(RoleFeature, []string{PermClientsCreate, PermAuditView, PermSettingsUpdate, PermUsersManage, "nonsense"})
	for _, want := range []string{PermServersView, PermClientsView, PermClientsCreate, PermDiagnosticsView, PermAuditView, PermSettingsView, PermSettingsUpdate} {
		if !slices.Contains(got, want) {
			t.Errorf("normalised feature permissions %v lack %q", got, want)
		}
	}
	if slices.Contains(got, PermUsersManage) || slices.Contains(got, PermBackupCreate) || slices.Contains(got, PermBackupRestore) || slices.Contains(got, "nonsense") {
		t.Errorf("normalised feature permissions kept a forbidden name: %v", got)
	}
	// Catalogue order is stable.
	if !slices.IsSortedFunc(got, func(a, b string) int {
		return slices.Index(all, a) - slices.Index(all, b)
	}) {
		t.Errorf("permissions are not in catalogue order: %v", got)
	}
}

func TestBuiltinPrincipalHasEverything(t *testing.T) {
	p := BuiltinPrincipal("admin")
	if !p.Builtin || !p.AllServers() || !p.Has(PermUsersManage) || !p.CanAccessServer("anything") {
		t.Fatalf("builtin principal is not unrestricted: %+v", p)
	}
}

func TestStoreCreateVerifyUpdateAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open missing file: %v", err)
	}
	if got := store.List(); len(got) != 0 {
		t.Fatalf("new store has %d accounts", len(got))
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("Open wrote a file for an empty installation: %v", err)
	}

	feature, err := store.Create(CreateInput{
		Username:    "alice",
		Password:    "correct horse battery",
		Role:        RoleFeature,
		Permissions: []string{PermClientsCreate},
		ServerIDs:   []string{"s2", "s2"},
	})
	if err != nil {
		t.Fatalf("Create feature: %v", err)
	}
	if feature.Role != RoleFeature || feature.SessionVersion != 1 {
		t.Errorf("created account = %+v", feature)
	}
	if !slices.Contains(feature.EffectivePermissions(), PermServersView) || !slices.Contains(feature.EffectivePermissions(), PermClientsView) {
		t.Errorf("effective permissions %v lack the prerequisites", feature.EffectivePermissions())
	}
	if !feature.Verify("correct horse battery") || feature.Verify("wrong") {
		t.Error("password verification does not match the created hash")
	}
	if got := feature.ServerIDs; len(got) != 1 || got[0] != "s2" {
		t.Errorf("server scope = %v, want [s2]", got)
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm() != 0o600 {
		t.Errorf("account file mode = %o, want 600", info.Mode().Perm())
	}

	// Duplicate usernames are refused regardless of case.
	if _, err := store.Create(CreateInput{Username: "ALICE", Password: "another password", Role: RoleViewer}); err == nil {
		t.Error("duplicate username was accepted")
	} else if !strings.Contains(err.Error(), "already taken") {
		t.Errorf("duplicate error = %v", err)
	}

	// A scoped configuration account needs a server, and a super admin
	// keeps no stored scope or custom list.
	if _, err := store.Create(CreateInput{Username: "bob", Password: "another password", Role: RoleServerConfig}); err == nil {
		t.Error("server_config without servers was accepted")
	}
	super, err := store.Create(CreateInput{
		Username: "root2", Password: "another password", Role: RoleSuperAdmin,
		Permissions: []string{PermServersView}, ServerIDs: []string{"s1"},
	})
	if err != nil {
		t.Fatalf("Create super: %v", err)
	}
	if super.Permissions != nil || super.ServerIDs != nil {
		t.Errorf("super admin stored custom fields: %+v", super)
	}

	// Feature accounts must ask for at least one grantable permission.
	for _, perms := range [][]string{nil, {PermUsersManage}, {"made.up"}, {PermUsersManage, PermServersView}, {PermBackupCreate}, {PermBackupRestore}} {
		if _, err := store.Create(CreateInput{Username: "bad-" + strings.Join(perms, "-"), Password: "another password", Role: RoleFeature, Permissions: perms}); err == nil {
			t.Errorf("feature account with permissions %v was accepted", perms)
		}
	}
	if _, err := store.Create(CreateInput{Username: "short", Password: "short", Role: RoleViewer}); err == nil {
		t.Error("short password was accepted")
	}

	// Password and role changes both advance the session version.
	newPassword := "a different long password"
	viewer := RoleViewer
	updated, err := store.Update(feature.ID, UpdateInput{Password: &newPassword, Role: &viewer})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.SessionVersion <= feature.SessionVersion {
		t.Errorf("session version after update = %d, want above %d", updated.SessionVersion, feature.SessionVersion)
	}
	if updated.PasswordHash == feature.PasswordHash || updated.Verify("correct horse battery") || !updated.Verify(newPassword) {
		t.Error("password update did not replace the hash")
	}
	if updated.Role != RoleViewer || updated.Permissions != nil {
		t.Errorf("role update left old data: %+v", updated)
	}

	// A fresh store reads the same file back.
	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, ok := reopened.Find("alice")
	if !ok || got.Role != RoleViewer || !got.Verify(newPassword) {
		t.Errorf("reopened account = %+v, ok=%v", got, ok)
	}
	if _, ok := reopened.Find("ALICE"); ok {
		t.Error("Find is case-insensitive; logins should be exact")
	}

	// External rewrite is picked up by Reload, including deletion.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Reload(); err != nil {
		t.Fatalf("Reload after removal: %v", err)
	}
	if len(reopened.List()) != 0 {
		t.Error("Reload after removal kept accounts")
	}

	// Deleting through the store persists too.
	if err := store.Delete(feature.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := store.ByID(feature.ID); ok {
		t.Error("deleted account is still in memory")
	}
	// Recreating the same username must not reuse the session version its
	// deleted namesake's cookies carry.
	recreated, err := store.Create(CreateInput{Username: "alice", Password: "a fresh long password", Role: RoleViewer})
	if err != nil {
		t.Fatalf("recreate alice: %v", err)
	}
	if recreated.SessionVersion <= updated.SessionVersion || recreated.SessionVersion == feature.SessionVersion {
		t.Errorf("recreated session version = %d, want above every earlier version (deleted %d, updated %d)", recreated.SessionVersion, feature.SessionVersion, updated.SessionVersion)
	}
	if err := store.Delete(feature.ID); err != ErrNotFound {
		t.Errorf("deleting a missing account = %v, want ErrNotFound", err)
	}
	if err := store.Delete(PrimaryUserID); err == nil {
		t.Error("deleting the built-in administrator id was accepted")
	}
}

func TestStoreRejectsBrokenFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)

	// A valid account to mutate into broken files.
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	user, err := store.Create(CreateInput{Username: "alice", Password: "a good password", Role: RoleViewer})
	if err != nil {
		t.Fatal(err)
	}
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]string{
		"not json":      "{",
		"newer version": `{"version": 99, "users": []}`,
		"unknown role":  strings.Replace(string(good), `"role": "viewer"`, `"role": "root"`, 1),
		"bad hash":      strings.Replace(string(good), user.PasswordHash, "not-a-hash", 1),
		"reserved id":   strings.Replace(string(good), user.ID, PrimaryUserID, 1),
		"users.manage":  strings.Replace(string(good), `"role": "viewer"`, `"role": "feature", "permissions": ["users.manage"]`, 1),
	}
	for name, content := range cases {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path); err == nil {
			t.Errorf("%s: Open accepted a broken account file", name)
		}
	}

	// A malformed external rewrite keeps the accounts already in force.
	if err := os.WriteFile(path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Reload(); err != nil {
		t.Fatalf("restoring the good file: %v", err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Reload(); err == nil {
		t.Error("Reload accepted a broken file")
	}
	if _, ok := store.Find("alice"); !ok {
		t.Error("a failed Reload dropped the accounts in force")
	}
}
