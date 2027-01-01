package api

import (
	"context"

	"connectrpc.com/connect/v2"

	tinkerv1 "github.com/tinkermc/tinker-agent/gen/tinker/v1"
	"github.com/tinkermc/tinker-agent/gen/tinker/v1/tinkerv1connect"
	"github.com/tinkermc/tinker-agent/internal/auth"
)

// Roles implements the role management service.
type Roles struct {
	tinkerv1connect.UnimplementedRoleServiceHandler
	Store *auth.Store
}

func (r *Roles) ListRoles(ctx context.Context, req *tinkerv1.ListRolesRequest) (*tinkerv1.ListRolesResponse, error) {
	roles := r.Store.ListRoles()
	return &tinkerv1.ListRolesResponse{Roles: toProtoRoles(roles)}, nil
}

func (r *Roles) ListPermissions(ctx context.Context, req *tinkerv1.ListPermissionsRequest) (*tinkerv1.ListPermissionsResponse, error) {
	permissions := r.Store.ListPermissions()
	resp := &tinkerv1.ListPermissionsResponse{Permissions: make([]*tinkerv1.Permission, 0, len(permissions))}
	for _, p := range permissions {
		resp.Permissions = append(resp.Permissions, toProtoPermission(p))
	}
	return resp, nil
}

func (r *Roles) CreateRole(ctx context.Context, req *tinkerv1.CreateRoleRequest) (*tinkerv1.CreateRoleResponse, error) {
	actor, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
	}
	role, err := r.Store.CreateRole(actor, req.Name, req.Color, req.Permissions)
	if err != nil {
		return nil, toAuthConnect(err)
	}
	return &tinkerv1.CreateRoleResponse{Role: toProtoRole(role)}, nil
}

func (r *Roles) UpdateRole(ctx context.Context, req *tinkerv1.UpdateRoleRequest) (*tinkerv1.UpdateRoleResponse, error) {
	actor, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
	}
	role, err := r.Store.UpdateRole(actor, req.Id, req.Name, req.Color, req.Permissions)
	if err != nil {
		return nil, toAuthConnect(err)
	}
	return &tinkerv1.UpdateRoleResponse{Role: toProtoRole(role)}, nil
}

func (r *Roles) DeleteRole(ctx context.Context, req *tinkerv1.DeleteRoleRequest) (*tinkerv1.DeleteRoleResponse, error) {
	actor, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
	}
	if err := r.Store.DeleteRole(actor, req.Id); err != nil {
		return nil, toAuthConnect(err)
	}
	return &tinkerv1.DeleteRoleResponse{}, nil
}
