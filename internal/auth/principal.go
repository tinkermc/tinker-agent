package auth

import (
	"context"
	"time"
)

// UserView is the safe, public representation of a user (no password hash).
type UserView struct {
	ID                 string
	Username           string
	RoleIDs            []string
	Disabled           bool
	MustChangePassword bool
	CreatedAt          time.Time
	UpdatedAt          time.Time
	LastLoginAt        *time.Time
	ActiveSessions     int
}

// Principal is the authenticated caller for one request: either the master
// token or a signed-in user.
type Principal struct {
	Master      bool
	User        *UserView
	Roles       []Role
	Permissions []string
	SessionHash string

	permissionSet map[string]struct{}
}

// Can reports whether the principal has a permission.
func (p *Principal) Can(permission string) bool {
	if p == nil {
		return false
	}
	if p.Master {
		return true
	}
	if p.permissionSet != nil {
		_, ok := p.permissionSet[permission]
		return ok
	}
	for _, got := range p.Permissions {
		if got == "*" || got == permission {
			return true
		}
	}
	return false
}

// IsAdmin reports whether the principal has administrator access.
func (p *Principal) IsAdmin() bool {
	return p != nil && (p.Master || p.Can(PermAdministrator))
}

// MustChangePassword reports whether this is a user required to change theirs.
func (p *Principal) MustChangePassword() bool {
	return p != nil && !p.Master && p.User != nil && p.User.MustChangePassword
}

// HighestRolePosition returns the highest role position the principal holds.
func (p *Principal) HighestRolePosition() int32 {
	if p == nil {
		return 0
	}
	highest := int32(0)
	for _, role := range p.Roles {
		if role.Position > highest {
			highest = role.Position
		}
	}
	return highest
}

func makePermissionSet(permissions []string) map[string]struct{} {
	set := make(map[string]struct{}, len(permissions))
	for _, permission := range permissions {
		set[permission] = struct{}{}
	}
	return set
}

// MasterPrincipal returns the all-powerful principal for TINKER_TOKEN.
func MasterPrincipal() *Principal {
	permissions := AllPermissionIDs()
	return &Principal{
		Master:        true,
		Permissions:   permissions,
		permissionSet: makePermissionSet(permissions),
	}
}

type contextKey struct{}

// WithPrincipal stores the authenticated principal on a context.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, contextKey{}, p)
}

// PrincipalFromContext returns the authenticated principal, if any.
func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(contextKey{}).(*Principal)
	return p, ok && p != nil
}
