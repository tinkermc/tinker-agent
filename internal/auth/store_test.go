package auth

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := NewStore(filepath.Join(t.TempDir(), "auth.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return store
}

func TestDefaultAdministratorRoleAndCatalog(t *testing.T) {
	store := newTestStore(t)
	roles := store.ListRoles()
	if len(roles) != 1 || roles[0].ID != AdministratorRoleID || !roles[0].BuiltIn {
		t.Fatalf("unexpected default roles: %+v", roles)
	}
	if len(store.ListPermissions()) != 28 {
		t.Fatalf("expected 28 permissions, got %d", len(store.ListPermissions()))
	}
	if got := len(roles[0].Permissions); got != 28 {
		t.Fatalf("administrator has %d permissions, want 28", got)
	}
}

func TestLoginSessionAndLogout(t *testing.T) {
	store := newTestStore(t)
	master := MasterPrincipal()

	user, err := store.CreateUser(master, "alice", "correct horse battery staple", nil, false)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if user.Username != "alice" {
		t.Fatalf("username = %q", user.Username)
	}

	token, principal, err := store.Login("ALICE", "correct horse battery staple")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if token == "" || principal.User == nil || principal.User.ID != user.ID {
		t.Fatalf("bad login result: token=%q principal=%+v", token, principal)
	}

	authenticated, err := store.AuthenticateSession(token)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}
	if authenticated.User.Username != "alice" {
		t.Fatalf("session user = %q", authenticated.User.Username)
	}
	if authenticated.Can(PermUsersView) {
		t.Fatal("roleless user should not have users.view")
	}

	if err := store.Logout(authenticated.SessionHash); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := store.AuthenticateSession(token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("session after logout: %v", err)
	}
}

func TestMultiRolePermissionsAreAdditiveUnion(t *testing.T) {
	store := newTestStore(t)
	master := MasterPrincipal()

	viewer, err := store.CreateRole(master, "Viewer", "blue", []string{PermServersView, PermFilesView})
	if err != nil {
		t.Fatal(err)
	}
	operator, err := store.CreateRole(master, "Operator", "green", []string{PermServersStart, PermFilesView})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CreateUser(master, "bob", "password123", []string{viewer.ID, operator.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	_, p, err := store.Login("bob", "password123")
	if err != nil {
		t.Fatal(err)
	}
	for _, permission := range []string{PermServersView, PermFilesView, PermServersStart} {
		if !p.Can(permission) {
			t.Fatalf("expected union permission %s", permission)
		}
	}
	if p.Can(PermServersStop) {
		t.Fatal("unexpected servers.stop")
	}
}

func TestAdministratorPermissionGrantsEverything(t *testing.T) {
	store := newTestStore(t)
	master := MasterPrincipal()
	customAdmin, err := store.CreateRole(master, "Co-Admin", "red", []string{PermAdministrator})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateUser(master, "carol", "password123", []string{customAdmin.ID}, false); err != nil {
		t.Fatal(err)
	}
	_, p, err := store.Login("carol", "password123")
	if err != nil {
		t.Fatal(err)
	}
	for _, permission := range AllPermissionIDs() {
		if !p.Can(permission) {
			t.Fatalf("administrator missing %s", permission)
		}
	}
}

func TestSessionExpiryIsConfigurable(t *testing.T) {
	store := newTestStore(t)
	master := MasterPrincipal()
	if _, err := store.CreateUser(master, "dave", "password123", nil, false); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return base }

	token, _, err := store.Login("dave", "password123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateSettings(3600, nil); err != nil {
		t.Fatal(err)
	}
	store.now = func() time.Time { return base.Add(30 * time.Minute) }
	if _, err := store.AuthenticateSession(token); err != nil {
		t.Fatalf("session should still be valid: %v", err)
	}
	store.now = func() time.Time { return base.Add(61 * time.Minute) }
	if _, err := store.AuthenticateSession(token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("expired session error = %v", err)
	}
	if _, err := store.UpdateSettings(-1, nil); !errors.Is(err, ErrInvalidExpiry) {
		t.Fatalf("negative expiry error = %v", err)
	}
}

func TestLiveCursorSettingDefaultsOnAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !store.GetSettings().LiveCursorsEnabled {
		t.Fatal("live cursors should default to enabled")
	}
	enabled := false
	if _, err := store.UpdateSettings(0, &enabled); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.GetSettings().LiveCursorsEnabled {
		t.Fatal("disabled live cursor setting did not persist")
	}
}

func TestPasswordAndSessionChangesRevokeSessions(t *testing.T) {
	store := newTestStore(t)
	master := MasterPrincipal()
	user, err := store.CreateUser(master, "erin", "password123", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	token1, _, err := store.Login("erin", "password123")
	if err != nil {
		t.Fatal(err)
	}
	token2, _, err := store.Login("erin", "password123")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ChangePassword(user.ID, "password123", "newpassword", hashToken(token1)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AuthenticateSession(token1); err != nil {
		t.Fatalf("current session should stay valid: %v", err)
	}
	if _, err := store.AuthenticateSession(token2); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("other session should be revoked: %v", err)
	}
	if _, _, err := store.Login("erin", "password123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password login error = %v", err)
	}
	token3, p, err := store.Login("erin", "newpassword")
	if err != nil {
		t.Fatal(err)
	}
	if p.MustChangePassword() {
		t.Fatal("must-change flag should clear after password change")
	}
	if err := store.ResetPassword(master, user.ID, "resetpassword", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AuthenticateSession(token3); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("reset password should revoke sessions: %v", err)
	}
}

func TestLastAdministratorIsProtected(t *testing.T) {
	store := newTestStore(t)
	master := MasterPrincipal()
	admin, err := store.CreateUser(master, "rootuser", "password123", []string{AdministratorRoleID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteUser(master, admin.ID); !errors.Is(err, ErrLastAdministrator) {
		t.Fatalf("delete last admin error = %v", err)
	}
	if _, err := store.UpdateUser(master, admin.ID, admin.Username, nil, false, false); !errors.Is(err, ErrLastAdministrator) {
		t.Fatalf("remove last admin role error = %v", err)
	}
}

func TestCorruptStoreRecoversWithDefaultAdminRole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	roles := store.ListRoles()
	if len(roles) != 1 || roles[0].ID != AdministratorRoleID {
		t.Fatalf("expected recovered default admin role, got %+v", roles)
	}
	matches, _ := filepath.Glob(path + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatalf("expected corrupt backup, got %v", matches)
	}
}

func TestInterceptorDeniesUnauthenticatedAndMissingPermission(t *testing.T) {
	interceptor := Interceptor()
	spec := connect.Spec{Procedure: "/tinker.v1.ServerService/StartServer", StreamType: connect.StreamTypeUnary}
	called := false
	handler := interceptor(func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		called = true
		return nil
	})

	err := handler(context.Background(), spec, nil)
	if err == nil || !strings.Contains(err.Error(), "wrong or missing token") {
		t.Fatalf("unauthenticated error = %v", err)
	}
	if called {
		t.Fatal("handler should not run unauthenticated")
	}

	user := &Principal{Permissions: []string{PermServersView}, permissionSet: makePermissionSet([]string{PermServersView})}
	ctx := WithPrincipal(context.Background(), user)
	err = handler(ctx, spec, nil)
	if err == nil || !strings.Contains(err.Error(), "missing permission") {
		t.Fatalf("permission error = %v", err)
	}
	if called {
		t.Fatal("handler should not run without permission")
	}
}
