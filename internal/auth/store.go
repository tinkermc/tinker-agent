package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	AdministratorRoleID = "administrator"
	stateVersion        = 1
)

var validUsername = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,32}$`)

var validColors = map[string]bool{
	"gray": true, "blue": true, "green": true, "amber": true, "red": true, "purple": true,
}

// Role is persisted directly to auth.json.
type Role struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Color       string    `json:"color"`
	Permissions []string  `json:"permissions"`
	Position    int32     `json:"position"`
	BuiltIn     bool      `json:"built_in,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type User struct {
	ID                 string     `json:"id"`
	Username           string     `json:"username"`
	PasswordHash       string     `json:"password_hash"`
	RoleIDs            []string   `json:"role_ids"`
	Disabled           bool       `json:"disabled,omitempty"`
	MustChangePassword bool       `json:"must_change_password,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	LastLoginAt        *time.Time `json:"last_login_at,omitempty"`
}

type Session struct {
	UserID     string    `json:"user_id"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
}

type Settings struct {
	SessionExpirySeconds int64 `json:"session_expiry_seconds"`
	LiveCursorsEnabled   bool  `json:"live_cursors_enabled"`
}

// storedSettings distinguishes an old auth.json (no live_cursors_enabled
// field) from an explicit false so existing installs get the default-on
// behaviour once.
type storedSettings struct {
	SessionExpirySeconds int64 `json:"session_expiry_seconds"`
	LiveCursorsEnabled   *bool `json:"live_cursors_enabled,omitempty"`
}

type fileState struct {
	Version  int                 `json:"version"`
	Roles    map[string]*Role    `json:"roles"`
	Users    map[string]*User    `json:"users"`
	Sessions map[string]*Session `json:"sessions"`
	Settings storedSettings      `json:"settings"`
}

type loginAttempt struct {
	failures    int
	lastFailure time.Time
	lockedUntil time.Time
}

// Store keeps users, roles, sessions, and auth settings in a JSON file.
type Store struct {
	path string

	mu       sync.RWMutex
	roles    map[string]*Role
	users    map[string]*User
	sessions map[string]*Session
	settings Settings

	now func() time.Time

	loginMu  sync.Mutex
	attempts map[string]*loginAttempt
}

// NewStore loads auth.json (creating it with the built-in Administrator role
// if missing). A corrupt file is backed up and replaced so the master token
// always remains a recovery path.
func NewStore(path string) (*Store, error) {
	s := &Store{
		path:     path,
		roles:    map[string]*Role{},
		users:    map[string]*User{},
		sessions: map[string]*Session{},
		settings: Settings{LiveCursorsEnabled: true},
		now:      time.Now,
		attempts: map[string]*loginAttempt{},
	}
	if path != "" {
		data, err := os.ReadFile(path)
		switch {
		case err == nil:
			var state fileState
			if err := json.Unmarshal(data, &state); err != nil {
				backup := path + ".corrupt-" + strconv.FormatInt(time.Now().Unix(), 10)
				_ = os.Rename(path, backup)
				log.Printf("auth store was corrupt; moved it to %s and starting fresh", backup)
			} else {
				if state.Roles != nil {
					s.roles = state.Roles
				}
				if state.Users != nil {
					s.users = state.Users
				}
				if state.Sessions != nil {
					s.sessions = state.Sessions
				}
				s.settings = Settings{
					SessionExpirySeconds: state.Settings.SessionExpirySeconds,
					LiveCursorsEnabled:   true,
				}
				if state.Settings.LiveCursorsEnabled != nil {
					s.settings.LiveCursorsEnabled = *state.Settings.LiveCursorsEnabled
				}
			}
		case errors.Is(err, os.ErrNotExist):
			// Start fresh below.
		default:
			return nil, err
		}
	}
	s.ensureDefaultsLocked()
	s.cleanupExpiredSessionsLocked(s.clock(), false)
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Store) ensureDefaultsLocked() {
	now := s.clock()
	all := AllPermissionIDs()
	admin, ok := s.roles[AdministratorRoleID]
	if !ok || admin == nil {
		admin = &Role{
			ID:          AdministratorRoleID,
			Name:        "Administrator",
			Color:       "amber",
			Permissions: all,
			Position:    1000,
			BuiltIn:     true,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		s.roles[AdministratorRoleID] = admin
		return
	}
	changed := false
	if !admin.BuiltIn {
		admin.BuiltIn = true
		changed = true
	}
	if admin.Name == "" {
		admin.Name = "Administrator"
		changed = true
	}
	if admin.Color == "" {
		admin.Color = "amber"
		changed = true
	}
	if admin.Position != 1000 {
		admin.Position = 1000
		changed = true
	}
	if !sameStrings(admin.Permissions, all) {
		admin.Permissions = all
		changed = true
	}
	if changed {
		admin.UpdatedAt = now
	}
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func cloneStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return append([]string(nil), in...)
}

func cloneRole(role *Role) Role {
	return Role{
		ID:          role.ID,
		Name:        role.Name,
		Color:       role.Color,
		Permissions: cloneStrings(role.Permissions),
		Position:    role.Position,
		BuiltIn:     role.BuiltIn,
		CreatedAt:   role.CreatedAt,
		UpdatedAt:   role.UpdatedAt,
	}
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	liveCursors := s.settings.LiveCursorsEnabled
	state := fileState{
		Version:  stateVersion,
		Roles:    s.roles,
		Users:    s.users,
		Sessions: s.sessions,
		Settings: storedSettings{
			SessionExpirySeconds: s.settings.SessionExpirySeconds,
			LiveCursorsEnabled:   &liveCursors,
		},
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".auth-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		// On Windows renaming over an existing file can fail.
		if removeErr := os.Remove(s.path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return err
		}
		if err2 := os.Rename(tmpName, s.path); err2 != nil {
			return err
		}
	}
	return nil
}

func newID(prefix string) (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(b), nil
}

func newSessionToken() (raw, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(b)
	return raw, hashToken(raw), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func validateUsername(username string) (string, error) {
	username = strings.TrimSpace(username)
	if !validUsername.MatchString(username) {
		return "", ErrInvalidUsername
	}
	return username, nil
}

func validateRoleName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 40 {
		return "", ErrInvalidRoleName
	}
	return name, nil
}

func validateColor(color string) (string, error) {
	color = strings.ToLower(strings.TrimSpace(color))
	if color == "" {
		color = "gray"
	}
	if !validColors[color] {
		return "", ErrInvalidColor
	}
	return color, nil
}

func validatePermissions(perms []string) ([]string, error) {
	set := make(map[string]bool, len(perms))
	for _, p := range perms {
		if !IsValidPermission(p) {
			return nil, ErrInvalidPermission
		}
		set[p] = true
	}
	out := make([]string, 0, len(set))
	for _, p := range PermissionCatalog {
		if set[p.ID] {
			out = append(out, p.ID)
		}
	}
	return out, nil
}

func (s *Store) normalizeRoleIDsLocked(roleIDs []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(roleIDs))
	for _, id := range roleIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		if _, ok := s.roles[id]; !ok {
			return nil, ErrRoleNotFound
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

func (s *Store) highestPositionLocked(roleIDs []string) int32 {
	highest := int32(0)
	for _, id := range roleIDs {
		if r := s.roles[id]; r != nil && r.Position > highest {
			highest = r.Position
		}
	}
	return highest
}

func roleHasAdmin(permissions []string) bool {
	for _, p := range permissions {
		if p == PermAdministrator || p == "*" {
			return true
		}
	}
	return false
}

func (s *Store) roleIDsHaveAdminLocked(roleIDs []string) bool {
	for _, id := range roleIDs {
		if r := s.roles[id]; r != nil && roleHasAdmin(r.Permissions) {
			return true
		}
	}
	return false
}

func (s *Store) effectivePermissionsLocked(roleIDs []string) []string {
	union := map[string]bool{}
	admin := false
	for _, id := range roleIDs {
		r := s.roles[id]
		if r == nil {
			continue
		}
		for _, p := range r.Permissions {
			if p == "*" || p == PermAdministrator {
				admin = true
			}
			union[p] = true
		}
	}
	if admin {
		return AllPermissionIDs()
	}
	out := make([]string, 0, len(union))
	for _, p := range PermissionCatalog {
		if union[p.ID] {
			out = append(out, p.ID)
		}
	}
	return out
}

func (s *Store) sortedRolesLocked() []Role {
	roles := make([]Role, 0, len(s.roles))
	for _, r := range s.roles {
		roles = append(roles, cloneRole(r))
	}
	sort.SliceStable(roles, func(i, j int) bool {
		if roles[i].Position != roles[j].Position {
			return roles[i].Position > roles[j].Position
		}
		li, lj := strings.ToLower(roles[i].Name), strings.ToLower(roles[j].Name)
		if li != lj {
			return li < lj
		}
		return roles[i].ID < roles[j].ID
	})
	return roles
}

func (s *Store) rolesForUserLocked(roleIDs []string) []Role {
	roles := make([]Role, 0, len(roleIDs))
	for _, id := range roleIDs {
		if r := s.roles[id]; r != nil {
			roles = append(roles, cloneRole(r))
		}
	}
	sort.SliceStable(roles, func(i, j int) bool {
		if roles[i].Position != roles[j].Position {
			return roles[i].Position > roles[j].Position
		}
		return strings.ToLower(roles[i].Name) < strings.ToLower(roles[j].Name)
	})
	return roles
}

func (s *Store) sessionExpiredLocked(sess *Session, now time.Time) bool {
	if sess == nil {
		return true
	}
	expiry := s.settings.SessionExpirySeconds
	if expiry <= 0 {
		return false
	}
	return now.Sub(sess.CreatedAt) >= time.Duration(expiry)*time.Second
}

func (s *Store) cleanupExpiredSessionsLocked(now time.Time, persist bool) int {
	removed := 0
	for hash, sess := range s.sessions {
		if s.sessionExpiredLocked(sess, now) {
			delete(s.sessions, hash)
			removed++
		}
	}
	if removed > 0 && persist {
		_ = s.saveLocked()
	}
	return removed
}

func (s *Store) activeSessionsForUserLocked(userID string, now time.Time) int {
	count := 0
	for _, sess := range s.sessions {
		if sess.UserID == userID && !s.sessionExpiredLocked(sess, now) {
			count++
		}
	}
	return count
}

func (s *Store) userViewLocked(u *User) UserView {
	var lastLogin *time.Time
	if u.LastLoginAt != nil {
		t := *u.LastLoginAt
		lastLogin = &t
	}
	active := 0
	if !u.Disabled {
		active = s.activeSessionsForUserLocked(u.ID, s.clock())
	}
	return UserView{
		ID:                 u.ID,
		Username:           u.Username,
		RoleIDs:            cloneStrings(u.RoleIDs),
		Disabled:           u.Disabled,
		MustChangePassword: u.MustChangePassword,
		CreatedAt:          u.CreatedAt,
		UpdatedAt:          u.UpdatedAt,
		LastLoginAt:        lastLogin,
		ActiveSessions:     active,
	}
}

func (s *Store) principalLocked(u *User, sessionHash string) *Principal {
	roles := s.rolesForUserLocked(u.RoleIDs)
	permissions := s.effectivePermissionsLocked(u.RoleIDs)
	view := s.userViewLocked(u)
	return &Principal{
		User:          &view,
		Roles:         roles,
		Permissions:   permissions,
		SessionHash:   sessionHash,
		permissionSet: makePermissionSet(permissions),
	}
}

// ---------- Login / sessions -------------------------------------------------

func (s *Store) loginBlocked(username string) bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	entry := s.attempts[strings.ToLower(username)]
	if entry == nil {
		return false
	}
	return s.clock().Before(entry.lockedUntil)
}

func (s *Store) recordLoginFailure(username string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	now := s.clock()
	key := strings.ToLower(username)
	entry := s.attempts[key]
	if entry == nil || now.Sub(entry.lastFailure) > 15*time.Minute {
		entry = &loginAttempt{}
		s.attempts[key] = entry
	}
	entry.failures++
	entry.lastFailure = now
	if entry.failures >= 5 {
		entry.lockedUntil = now.Add(5 * time.Minute)
		entry.failures = 0
	}
}

func (s *Store) clearLoginFailures(username string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	delete(s.attempts, strings.ToLower(username))
}

// Login verifies a username/password and creates a persisted session token.
func (s *Store) Login(username, password string) (string, *Principal, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return "", nil, ErrInvalidCredentials
	}
	if s.loginBlocked(username) {
		return "", nil, ErrTooManyAttempts
	}

	s.mu.RLock()
	var found *User
	for _, u := range s.users {
		if strings.EqualFold(u.Username, username) {
			found = u
			break
		}
	}
	var userID, passwordHash string
	var disabled bool
	if found != nil {
		userID, passwordHash, disabled = found.ID, found.PasswordHash, found.Disabled
	}
	s.mu.RUnlock()

	if found == nil {
		verifyDummy(password)
		s.recordLoginFailure(username)
		return "", nil, ErrInvalidCredentials
	}
	if err := VerifyPassword(passwordHash, password); err != nil {
		s.recordLoginFailure(username)
		return "", nil, ErrInvalidCredentials
	}
	if disabled {
		s.recordLoginFailure(username)
		return "", nil, ErrInvalidCredentials
	}

	raw, hash, err := newSessionToken()
	if err != nil {
		return "", nil, err
	}

	s.mu.Lock()
	u := s.users[userID]
	if u == nil || u.Disabled {
		s.mu.Unlock()
		s.recordLoginFailure(username)
		return "", nil, ErrInvalidCredentials
	}
	now := s.clock()
	s.sessions[hash] = &Session{UserID: u.ID, CreatedAt: now, LastUsedAt: now}
	u.LastLoginAt = &now
	principal := s.principalLocked(u, hash)
	err = s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		return "", nil, err
	}
	s.clearLoginFailures(username)
	return raw, principal, nil
}

// AuthenticateSession resolves a raw bearer token to a principal.
func (s *Store) AuthenticateSession(raw string) (*Principal, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, ErrInvalidSession
	}
	hash := hashToken(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessions[hash]
	if sess == nil {
		return nil, ErrInvalidSession
	}
	now := s.clock()
	if s.sessionExpiredLocked(sess, now) {
		delete(s.sessions, hash)
		_ = s.saveLocked()
		return nil, ErrInvalidSession
	}
	u := s.users[sess.UserID]
	if u == nil || u.Disabled {
		delete(s.sessions, hash)
		_ = s.saveLocked()
		return nil, ErrInvalidSession
	}
	if now.Sub(sess.LastUsedAt) >= time.Minute {
		sess.LastUsedAt = now
		_ = s.saveLocked()
	}
	return s.principalLocked(u, hash), nil
}

// Logout deletes one session.
func (s *Store) Logout(sessionHash string) error {
	if sessionHash == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessions[sessionHash]; !ok {
		return nil
	}
	delete(s.sessions, sessionHash)
	return s.saveLocked()
}

// RevokeAllSessions signs every user out. The master token is unaffected.
func (s *Store) RevokeAllSessions() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := len(s.sessions)
	if count == 0 {
		return 0, nil
	}
	s.sessions = map[string]*Session{}
	if err := s.saveLocked(); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *Store) revokeUserSessionsLocked(userID string) int {
	count := 0
	for hash, sess := range s.sessions {
		if sess.UserID == userID {
			delete(s.sessions, hash)
			count++
		}
	}
	return count
}

// RevokeUserSessions signs out every session belonging to one user.
func (s *Store) RevokeUserSessions(actor *Principal, userID string) (int, error) {
	if actor == nil || !(actor.Master || actor.Can(PermSessionsRevoke)) {
		return 0, ErrForbidden
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.users[userID]
	if u == nil {
		return 0, ErrUserNotFound
	}
	if actor.User != nil && actor.User.ID != u.ID && !actor.IsAdmin() {
		if s.highestPositionLocked(u.RoleIDs) >= actor.HighestRolePosition() {
			return 0, ErrForbidden
		}
	}
	count := s.revokeUserSessionsLocked(userID)
	if count > 0 {
		if err := s.saveLocked(); err != nil {
			return 0, err
		}
	}
	return count, nil
}

// ChangePassword verifies the current password, changes it, and revokes all
// other sessions for the user, keeping the current one signed in.
func (s *Store) ChangePassword(userID, currentPassword, newPassword, currentSessionHash string) error {
	s.mu.RLock()
	u := s.users[userID]
	var currentHash string
	if u != nil {
		currentHash = u.PasswordHash
	}
	s.mu.RUnlock()
	if u == nil {
		return ErrUserNotFound
	}
	if err := VerifyPassword(currentHash, currentPassword); err != nil {
		return ErrInvalidPassword
	}
	newHash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u = s.users[userID]
	if u == nil || u.Disabled {
		return ErrInvalidSession
	}
	u.PasswordHash = newHash
	u.MustChangePassword = false
	u.UpdatedAt = s.clock()
	for hash, sess := range s.sessions {
		if sess.UserID == userID && hash != currentSessionHash {
			delete(s.sessions, hash)
		}
	}
	return s.saveLocked()
}

// GetSettings returns a copy of the auth settings.
func (s *Store) GetSettings() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings
}

// UpdateSettings changes the global session lifetime and, when provided,
// whether live cursors are enabled.
func (s *Store) UpdateSettings(sessionExpirySeconds int64, liveCursorsEnabled *bool) (Settings, error) {
	seconds, err := validateExpiry(sessionExpirySeconds)
	if err != nil {
		return Settings{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings.SessionExpirySeconds = seconds
	if liveCursorsEnabled != nil {
		s.settings.LiveCursorsEnabled = *liveCursorsEnabled
	}
	if err := s.saveLocked(); err != nil {
		return Settings{}, err
	}
	return s.settings, nil
}

// ---------- Users ------------------------------------------------------------

// ListUsers returns all users sorted by username.
func (s *Store) ListUsers() []UserView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	users := make([]UserView, 0, len(s.users))
	for _, u := range s.users {
		users = append(users, s.userViewLocked(u))
	}
	sort.SliceStable(users, func(i, j int) bool {
		return strings.ToLower(users[i].Username) < strings.ToLower(users[j].Username)
	})
	return users
}

func (s *Store) hasOtherEnabledAdminLocked(excludeUserID string) bool {
	for _, other := range s.users {
		if other.ID == excludeUserID || other.Disabled {
			continue
		}
		if s.roleIDsHaveAdminLocked(other.RoleIDs) {
			return true
		}
	}
	return false
}

func (s *Store) checkCanManageUserLocked(actor *Principal, target *User) error {
	if actor.IsAdmin() {
		return nil
	}
	if s.highestPositionLocked(target.RoleIDs) >= actor.HighestRolePosition() {
		return ErrForbidden
	}
	return nil
}

func (s *Store) checkCanAssignRolesLocked(actor *Principal, roleIDs []string) error {
	if actor.IsAdmin() {
		return nil
	}
	for _, id := range roleIDs {
		role := s.roles[id]
		if role == nil {
			return ErrRoleNotFound
		}
		if role.Position >= actor.HighestRolePosition() {
			return ErrForbidden
		}
		for _, permission := range role.Permissions {
			if permission == "*" || !actor.Can(permission) {
				return ErrCannotGrant
			}
		}
	}
	return nil
}

// CreateUser creates a user account.
func (s *Store) CreateUser(actor *Principal, username, password string, roleIDs []string, mustChangePassword bool) (UserView, error) {
	if actor == nil || !(actor.Master || actor.Can(PermUsersManage)) {
		return UserView{}, ErrForbidden
	}
	username, err := validateUsername(username)
	if err != nil {
		return UserView{}, err
	}
	passwordHash, err := HashPassword(password)
	if err != nil {
		return UserView{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if strings.EqualFold(u.Username, username) {
			return UserView{}, ErrUserExists
		}
	}
	roles, err := s.normalizeRoleIDsLocked(roleIDs)
	if err != nil {
		return UserView{}, err
	}
	if err := s.checkCanAssignRolesLocked(actor, roles); err != nil {
		return UserView{}, err
	}
	id, err := newID("usr")
	if err != nil {
		return UserView{}, err
	}
	now := s.clock()
	u := &User{
		ID:                 id,
		Username:           username,
		PasswordHash:       passwordHash,
		RoleIDs:            roles,
		MustChangePassword: mustChangePassword,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	s.users[id] = u
	if err := s.saveLocked(); err != nil {
		delete(s.users, id)
		return UserView{}, err
	}
	return s.userViewLocked(u), nil
}

// UpdateUser updates username, roles, disabled state, and password-change flag.
func (s *Store) UpdateUser(actor *Principal, id, username string, roleIDs []string, disabled, mustChangePassword bool) (UserView, error) {
	if actor == nil || !(actor.Master || actor.Can(PermUsersManage)) {
		return UserView{}, ErrForbidden
	}
	username, err := validateUsername(username)
	if err != nil {
		return UserView{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.users[id]
	if u == nil {
		return UserView{}, ErrUserNotFound
	}
	if disabled && actor.User != nil && actor.User.ID == id {
		return UserView{}, ErrSelfModification
	}
	if err := s.checkCanManageUserLocked(actor, u); err != nil {
		return UserView{}, err
	}
	for _, other := range s.users {
		if other.ID != id && strings.EqualFold(other.Username, username) {
			return UserView{}, ErrUserExists
		}
	}
	roles, err := s.normalizeRoleIDsLocked(roleIDs)
	if err != nil {
		return UserView{}, err
	}
	if err := s.checkCanAssignRolesLocked(actor, roles); err != nil {
		return UserView{}, err
	}
	wasAdmin := !u.Disabled && s.roleIDsHaveAdminLocked(u.RoleIDs)
	willAdmin := !disabled && s.roleIDsHaveAdminLocked(roles)
	if wasAdmin && !willAdmin && !s.hasOtherEnabledAdminLocked(id) {
		return UserView{}, ErrLastAdministrator
	}

	u.Username = username
	u.RoleIDs = roles
	u.Disabled = disabled
	u.MustChangePassword = mustChangePassword
	u.UpdatedAt = s.clock()
	if disabled {
		s.revokeUserSessionsLocked(id)
	}
	if err := s.saveLocked(); err != nil {
		return UserView{}, err
	}
	return s.userViewLocked(u), nil
}

// DeleteUser deletes a user and all their sessions.
func (s *Store) DeleteUser(actor *Principal, id string) error {
	if actor == nil || !(actor.Master || actor.Can(PermUsersManage)) {
		return ErrForbidden
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.users[id]
	if u == nil {
		return ErrUserNotFound
	}
	if actor.User != nil && actor.User.ID == id {
		return ErrSelfModification
	}
	if err := s.checkCanManageUserLocked(actor, u); err != nil {
		return err
	}
	if !u.Disabled && s.roleIDsHaveAdminLocked(u.RoleIDs) && !s.hasOtherEnabledAdminLocked(id) {
		return ErrLastAdministrator
	}
	s.revokeUserSessionsLocked(id)
	delete(s.users, id)
	return s.saveLocked()
}

// ResetPassword sets a new password and revokes all of the user's sessions.
func (s *Store) ResetPassword(actor *Principal, id, newPassword string, mustChangePassword bool) error {
	if actor == nil || !(actor.Master || actor.Can(PermUsersManage)) {
		return ErrForbidden
	}
	newHash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.users[id]
	if u == nil {
		return ErrUserNotFound
	}
	if err := s.checkCanManageUserLocked(actor, u); err != nil {
		return err
	}
	u.PasswordHash = newHash
	u.MustChangePassword = mustChangePassword
	u.UpdatedAt = s.clock()
	s.revokeUserSessionsLocked(id)
	return s.saveLocked()
}

// ---------- Roles ------------------------------------------------------------

// ListRoles returns roles in hierarchy order (highest position first).
func (s *Store) ListRoles() []Role {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sortedRolesLocked()
}

// ListPermissions returns the permission catalog.
func (s *Store) ListPermissions() []Permission {
	return append([]Permission(nil), PermissionCatalog...)
}

func (s *Store) enabledAdminCountLocked(overrideRoleID string, overridePerms []string, deleteOverride bool) int {
	count := 0
	for _, u := range s.users {
		if u.Disabled {
			continue
		}
		admin := false
		for _, rid := range u.RoleIDs {
			var perms []string
			if rid == overrideRoleID {
				if deleteOverride {
					continue
				}
				perms = overridePerms
			} else if r := s.roles[rid]; r != nil {
				perms = r.Permissions
			}
			if roleHasAdmin(perms) {
				admin = true
				break
			}
		}
		if admin {
			count++
		}
	}
	return count
}

func (s *Store) checkCanManageRoleLocked(actor *Principal, role *Role) error {
	if actor.IsAdmin() {
		return nil
	}
	if role.Position >= actor.HighestRolePosition() {
		return ErrForbidden
	}
	return nil
}

func (s *Store) checkCanGrantPermissionsLocked(actor *Principal, permissions []string) error {
	if actor.IsAdmin() {
		return nil
	}
	for _, p := range permissions {
		if !actor.Can(p) {
			return ErrCannotGrant
		}
	}
	return nil
}

// CreateRole creates a custom role.
func (s *Store) CreateRole(actor *Principal, name, color string, permissions []string) (Role, error) {
	if actor == nil || !(actor.Master || actor.Can(PermRolesManage)) {
		return Role{}, ErrForbidden
	}
	name, err := validateRoleName(name)
	if err != nil {
		return Role{}, err
	}
	color, err = validateColor(color)
	if err != nil {
		return Role{}, err
	}
	perms, err := validatePermissions(permissions)
	if err != nil {
		return Role{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.roles {
		if strings.EqualFold(r.Name, name) {
			return Role{}, ErrRoleExists
		}
	}
	if err := s.checkCanGrantPermissionsLocked(actor, perms); err != nil {
		return Role{}, err
	}
	var position int32
	if actor.IsAdmin() {
		maxPos := int32(0)
		for _, r := range s.roles {
			if !r.BuiltIn && r.Position > maxPos {
				maxPos = r.Position
			}
		}
		position = maxPos + 1
		if position >= 1000 {
			position = 999
		}
	} else {
		highest := actor.HighestRolePosition()
		if highest <= 0 {
			return Role{}, ErrNoRoomBelow
		}
		position = highest - 1
	}
	id, err := newID("role")
	if err != nil {
		return Role{}, err
	}
	now := s.clock()
	role := &Role{
		ID:          id,
		Name:        name,
		Color:       color,
		Permissions: perms,
		Position:    position,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	s.roles[id] = role
	if err := s.saveLocked(); err != nil {
		delete(s.roles, id)
		return Role{}, err
	}
	return cloneRole(role), nil
}

// UpdateRole edits a custom role.
func (s *Store) UpdateRole(actor *Principal, id, name, color string, permissions []string) (Role, error) {
	if actor == nil || !(actor.Master || actor.Can(PermRolesManage)) {
		return Role{}, ErrForbidden
	}
	name, err := validateRoleName(name)
	if err != nil {
		return Role{}, err
	}
	color, err = validateColor(color)
	if err != nil {
		return Role{}, err
	}
	perms, err := validatePermissions(permissions)
	if err != nil {
		return Role{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	role := s.roles[id]
	if role == nil {
		return Role{}, ErrRoleNotFound
	}
	if role.BuiltIn {
		return Role{}, ErrRoleLocked
	}
	if err := s.checkCanManageRoleLocked(actor, role); err != nil {
		return Role{}, err
	}
	if err := s.checkCanGrantPermissionsLocked(actor, perms); err != nil {
		return Role{}, err
	}
	for _, r := range s.roles {
		if r.ID != id && strings.EqualFold(r.Name, name) {
			return Role{}, ErrRoleExists
		}
	}
	before := s.enabledAdminCountLocked("", nil, false)
	after := s.enabledAdminCountLocked(role.ID, perms, false)
	if before > 0 && after == 0 {
		return Role{}, ErrLastAdministrator
	}
	role.Name = name
	role.Color = color
	role.Permissions = perms
	role.UpdatedAt = s.clock()
	if err := s.saveLocked(); err != nil {
		return Role{}, err
	}
	return cloneRole(role), nil
}

// DeleteRole deletes a custom role and removes it from every user.
func (s *Store) DeleteRole(actor *Principal, id string) error {
	if actor == nil || !(actor.Master || actor.Can(PermRolesManage)) {
		return ErrForbidden
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	role := s.roles[id]
	if role == nil {
		return ErrRoleNotFound
	}
	if role.BuiltIn {
		return ErrRoleLocked
	}
	if err := s.checkCanManageRoleLocked(actor, role); err != nil {
		return err
	}
	before := s.enabledAdminCountLocked("", nil, false)
	after := s.enabledAdminCountLocked(role.ID, nil, true)
	if before > 0 && after == 0 {
		return ErrLastAdministrator
	}
	delete(s.roles, id)
	for _, u := range s.users {
		kept := u.RoleIDs[:0]
		for _, rid := range u.RoleIDs {
			if rid != id {
				kept = append(kept, rid)
			}
		}
		u.RoleIDs = kept
	}
	return s.saveLocked()
}
