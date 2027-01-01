package api

import (
	"context"

	"connectrpc.com/connect/v2"

	tinkerv1 "github.com/tinkermc/tinker-agent/gen/tinker/v1"
	"github.com/tinkermc/tinker-agent/gen/tinker/v1/tinkerv1connect"
	"github.com/tinkermc/tinker-agent/internal/auth"
)

// Users implements the user management service.
type Users struct {
	tinkerv1connect.UnimplementedUserServiceHandler
	Store *auth.Store
}

func (u *Users) ListUsers(ctx context.Context, req *tinkerv1.ListUsersRequest) (*tinkerv1.ListUsersResponse, error) {
	users := u.Store.ListUsers()
	resp := &tinkerv1.ListUsersResponse{Users: make([]*tinkerv1.User, 0, len(users))}
	for _, item := range users {
		resp.Users = append(resp.Users, toProtoUser(item))
	}
	return resp, nil
}

func (u *Users) CreateUser(ctx context.Context, req *tinkerv1.CreateUserRequest) (*tinkerv1.CreateUserResponse, error) {
	actor, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
	}
	created, err := u.Store.CreateUser(actor, req.Username, req.Password, req.RoleIds, req.MustChangePassword)
	if err != nil {
		return nil, toAuthConnect(err)
	}
	return &tinkerv1.CreateUserResponse{User: toProtoUser(created)}, nil
}

func (u *Users) UpdateUser(ctx context.Context, req *tinkerv1.UpdateUserRequest) (*tinkerv1.UpdateUserResponse, error) {
	actor, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
	}
	updated, err := u.Store.UpdateUser(actor, req.Id, req.Username, req.RoleIds, req.Disabled, req.MustChangePassword)
	if err != nil {
		return nil, toAuthConnect(err)
	}
	return &tinkerv1.UpdateUserResponse{User: toProtoUser(updated)}, nil
}

func (u *Users) DeleteUser(ctx context.Context, req *tinkerv1.DeleteUserRequest) (*tinkerv1.DeleteUserResponse, error) {
	actor, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
	}
	if err := u.Store.DeleteUser(actor, req.Id); err != nil {
		return nil, toAuthConnect(err)
	}
	return &tinkerv1.DeleteUserResponse{}, nil
}

func (u *Users) ResetPassword(ctx context.Context, req *tinkerv1.ResetPasswordRequest) (*tinkerv1.ResetPasswordResponse, error) {
	actor, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
	}
	if err := u.Store.ResetPassword(actor, req.Id, req.NewPassword, req.MustChangePassword); err != nil {
		return nil, toAuthConnect(err)
	}
	return &tinkerv1.ResetPasswordResponse{}, nil
}

func (u *Users) RevokeUserSessions(ctx context.Context, req *tinkerv1.RevokeUserSessionsRequest) (*tinkerv1.RevokeUserSessionsResponse, error) {
	actor, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
	}
	count, err := u.Store.RevokeUserSessions(actor, req.Id)
	if err != nil {
		return nil, toAuthConnect(err)
	}
	return &tinkerv1.RevokeUserSessionsResponse{Revoked: uint32(count)}, nil
}
