package api

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	tinkerv1 "github.com/tinkermc/tinker-agent/gen/tinker/v1"
	"github.com/tinkermc/tinker-agent/gen/tinker/v1/tinkerv1connect"
	"github.com/tinkermc/tinker-agent/internal/auth"
)

// Auth implements the Authentication service.
type Auth struct {
	tinkerv1connect.UnimplementedAuthServiceHandler
	Store *auth.Store
	// OnSettingsChanged is called after auth settings are saved so long-lived
	// streams (like live cursors) can push the new state right away.
	OnSettingsChanged func()
}

func NewAuth(store *auth.Store) *Auth {
	return &Auth{Store: store}
}

func (a *Auth) Login(ctx context.Context, req *tinkerv1.LoginRequest) (*tinkerv1.LoginResponse, error) {
	token, principal, err := a.Store.Login(req.Username, req.Password)
	if err != nil {
		return nil, toAuthConnect(err)
	}
	return &tinkerv1.LoginResponse{
		SessionToken:       token,
		User:               toProtoUser(*principal.User),
		Roles:              toProtoRoles(principal.Roles),
		Permissions:        principal.Permissions,
		MustChangePassword: principal.MustChangePassword(),
	}, nil
}

func (a *Auth) Logout(ctx context.Context, req *tinkerv1.LogoutRequest) (*tinkerv1.LogoutResponse, error) {
	p, ok := auth.PrincipalFromContext(ctx)
	if ok && !p.Master && p.SessionHash != "" {
		if err := a.Store.Logout(p.SessionHash); err != nil {
			return nil, toAuthConnect(err)
		}
	}
	return &tinkerv1.LogoutResponse{}, nil
}

func (a *Auth) GetCurrentUser(ctx context.Context, req *tinkerv1.GetCurrentUserRequest) (*tinkerv1.GetCurrentUserResponse, error) {
	p, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
	}
	if p.Master {
		return &tinkerv1.GetCurrentUserResponse{
			Master:      true,
			Permissions: auth.AllPermissionIDs(),
		}, nil
	}
	return &tinkerv1.GetCurrentUserResponse{
		Master:             false,
		User:               toProtoUser(*p.User),
		Roles:              toProtoRoles(p.Roles),
		Permissions:        p.Permissions,
		MustChangePassword: p.MustChangePassword(),
	}, nil
}

func (a *Auth) ChangePassword(ctx context.Context, req *tinkerv1.ChangePasswordRequest) (*tinkerv1.ChangePasswordResponse, error) {
	p, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
	}
	if p.Master {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "the master token has no password")
	}
	if err := a.Store.ChangePassword(p.User.ID, req.CurrentPassword, req.NewPassword, p.SessionHash); err != nil {
		if errors.Is(err, auth.ErrInvalidPassword) {
			return nil, connect.NewError(connect.CodeInvalidArgument, "current password is wrong")
		}
		return nil, toAuthConnect(err)
	}
	return &tinkerv1.ChangePasswordResponse{}, nil
}

func (a *Auth) RevokeAllSessions(ctx context.Context, req *tinkerv1.RevokeAllSessionsRequest) (*tinkerv1.RevokeAllSessionsResponse, error) {
	count, err := a.Store.RevokeAllSessions()
	if err != nil {
		return nil, toAuthConnect(err)
	}
	return &tinkerv1.RevokeAllSessionsResponse{Revoked: uint32(count)}, nil
}

func (a *Auth) GetAuthSettings(ctx context.Context, req *tinkerv1.GetAuthSettingsRequest) (*tinkerv1.GetAuthSettingsResponse, error) {
	settings := a.Store.GetSettings()
	return &tinkerv1.GetAuthSettingsResponse{Settings: toProtoAuthSettings(settings)}, nil
}

func (a *Auth) UpdateAuthSettings(ctx context.Context, req *tinkerv1.UpdateAuthSettingsRequest) (*tinkerv1.UpdateAuthSettingsResponse, error) {
	settings, err := a.Store.UpdateSettings(req.SessionExpirySeconds, req.LiveCursorsEnabled)
	if err != nil {
		return nil, toAuthConnect(err)
	}
	if a.OnSettingsChanged != nil {
		a.OnSettingsChanged()
	}
	return &tinkerv1.UpdateAuthSettingsResponse{Settings: toProtoAuthSettings(settings)}, nil
}

// ---------- Conversion helpers ----------------------------------------------

func toProtoTimestamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func toProtoTimestampPtr(t *time.Time) *timestamppb.Timestamp {
	if t == nil || t.IsZero() {
		return nil
	}
	return timestamppb.New(*t)
}

func toProtoUser(u auth.UserView) *tinkerv1.User {
	return &tinkerv1.User{
		Id:                 u.ID,
		Username:           u.Username,
		RoleIds:            u.RoleIDs,
		Disabled:           u.Disabled,
		MustChangePassword: u.MustChangePassword,
		CreatedAt:          toProtoTimestamp(u.CreatedAt),
		UpdatedAt:          toProtoTimestamp(u.UpdatedAt),
		LastLoginAt:        toProtoTimestampPtr(u.LastLoginAt),
		ActiveSessions:     uint32(u.ActiveSessions),
	}
}

func toProtoRole(r auth.Role) *tinkerv1.Role {
	return &tinkerv1.Role{
		Id:          r.ID,
		Name:        r.Name,
		Color:       r.Color,
		Permissions: r.Permissions,
		Position:    r.Position,
		BuiltIn:     r.BuiltIn,
		CreatedAt:   toProtoTimestamp(r.CreatedAt),
		UpdatedAt:   toProtoTimestamp(r.UpdatedAt),
	}
}

func toProtoRoles(roles []auth.Role) []*tinkerv1.Role {
	out := make([]*tinkerv1.Role, 0, len(roles))
	for _, r := range roles {
		out = append(out, toProtoRole(r))
	}
	return out
}

func toProtoPermission(p auth.Permission) *tinkerv1.Permission {
	return &tinkerv1.Permission{
		Id:          p.ID,
		Label:       p.Label,
		Description: p.Description,
		Group:       p.Group,
	}
}

func toProtoAuthSettings(s auth.Settings) *tinkerv1.AuthSettings {
	return &tinkerv1.AuthSettings{
		SessionExpirySeconds: s.SessionExpirySeconds,
		LiveCursorsEnabled:   s.LiveCursorsEnabled,
	}
}

func toAuthConnect(err error) error {
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrInvalidSession):
		return connect.NewError(connect.CodeUnauthenticated, err.Error())
	case errors.Is(err, auth.ErrTooManyAttempts):
		return connect.NewError(connect.CodeResourceExhausted, err.Error())
	case errors.Is(err, auth.ErrForbidden), errors.Is(err, auth.ErrCannotGrant), errors.Is(err, auth.ErrRoleLocked):
		return connect.NewError(connect.CodePermissionDenied, err.Error())
	case errors.Is(err, auth.ErrLastAdministrator), errors.Is(err, auth.ErrSelfModification):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	case errors.Is(err, auth.ErrUserNotFound), errors.Is(err, auth.ErrRoleNotFound):
		return connect.NewError(connect.CodeNotFound, err.Error())
	case errors.Is(err, auth.ErrUserExists), errors.Is(err, auth.ErrRoleExists):
		return connect.NewError(connect.CodeAlreadyExists, err.Error())
	case errors.Is(err, auth.ErrInvalidUsername), errors.Is(err, auth.ErrPasswordTooShort),
		errors.Is(err, auth.ErrPasswordTooLong), errors.Is(err, auth.ErrInvalidRoleName),
		errors.Is(err, auth.ErrInvalidColor), errors.Is(err, auth.ErrInvalidPermission),
		errors.Is(err, auth.ErrInvalidExpiry), errors.Is(err, auth.ErrInvalidRequest):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	default:
		return connect.NewError(connect.CodeInternal, err.Error())
	}
}
