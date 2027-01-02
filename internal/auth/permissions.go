package auth

import (
	"github.com/tinkermc/tinker-agent/gen/tinker/v1/tinkerv1connect"
)

// Permission identifiers used in roles and by the frontend.
const (
	PermHostStatsView      = "host.stats.view"
	PermServersView        = "servers.view"
	PermServersCreate      = "servers.create"
	PermServersImport      = "servers.import"
	PermServersStart       = "servers.start"
	PermServersStop        = "servers.stop"
	PermServersCommand     = "servers.command"
	PermServersConsoleView = "servers.console.view"
	PermServersStatsView   = "servers.stats.view"
	PermServersRewalk      = "servers.storage.rewalk"
	PermServersManage      = "servers.manage"
	PermServersDelete      = "servers.delete"
	PermModsView           = "mods.view"
	PermModsInstall        = "mods.install"
	PermModsRemove         = "mods.remove"
	PermModsChangeVersion  = "mods.change_version"
	PermFilesView          = "files.view"
	PermFilesRead          = "files.read"
	PermFilesWrite         = "files.write"
	PermFilesCreate        = "files.create"
	PermFilesDelete        = "files.delete"
	PermFilesRename        = "files.rename"
	PermUsersView          = "users.view"
	PermUsersManage        = "users.manage"
	PermRolesView          = "roles.view"
	PermRolesManage        = "roles.manage"
	PermSessionsRevoke     = "sessions.revoke"
	PermAdministrator      = "administrator"
)

// Permission describes one permission shown in the role editor.
type Permission struct {
	ID          string
	Label       string
	Description string
	Group       string
}

// PermissionCatalog is the single source of truth for role permissions.
// Keep it in sync with the frontend through RoleService.ListPermissions.
var PermissionCatalog = []Permission{
	{PermHostStatsView, "View host stats", "See CPU, memory, storage, and uptime for the server PC.", "Host"},
	{PermServersView, "View servers", "See the list of Minecraft servers and whether they are running.", "Servers"},
	{PermServersCreate, "Create servers", "Create new Minecraft servers.", "Servers"},
	{PermServersImport, "Import servers", "Find and import existing Minecraft servers from folders.", "Servers"},
	{PermServersStart, "Start servers", "Start a Minecraft server.", "Servers"},
	{PermServersStop, "Stop servers", "Stop or restart a Minecraft server.", "Servers"},
	{PermServersCommand, "Send commands", "Type commands into a server console.", "Servers"},
	{PermServersConsoleView, "View console", "Read server console output.", "Servers"},
	{PermServersStatsView, "View server stats", "See CPU, memory, disk, and performance stats for servers.", "Servers"},
	{PermServersRewalk, "Rescan storage", "Force the Agent to recalculate how much disk space a server uses.", "Servers"},
	{PermServersManage, "Manage server settings", "Edit server settings, software, icon, and reset server.properties.", "Servers"},
	{PermServersDelete, "Delete servers", "Permanently delete servers and all of their files.", "Servers"},
	{PermModsView, "View mods", "See installed mods and available updates.", "Mods"},
	{PermModsInstall, "Install mods", "Install mods from Modrinth.", "Mods"},
	{PermModsRemove, "Remove mods", "Delete installed mods.", "Mods"},
	{PermModsChangeVersion, "Change mod versions", "Switch a mod to a different version.", "Mods"},
	{PermFilesView, "Browse files", "See files and folders in the servers folder.", "Files"},
	{PermFilesRead, "Read files", "Open and read files.", "Files"},
	{PermFilesWrite, "Edit files", "Save changes to files.", "Files"},
	{PermFilesCreate, "Create files", "Create new files and folders.", "Files"},
	{PermFilesDelete, "Delete files", "Delete files and folders.", "Files"},
	{PermFilesRename, "Rename files", "Rename or move files and folders.", "Files"},
	{PermUsersView, "View users", "See the Agent's user accounts.", "Access"},
	{PermUsersManage, "Manage users", "Create, edit, disable, delete, and reset passwords for users. Also change session settings.", "Access"},
	{PermRolesView, "View roles", "See roles and the permission catalog.", "Access"},
	{PermRolesManage, "Manage roles", "Create, edit, and delete roles.", "Access"},
	{PermSessionsRevoke, "Revoke sessions", "Sign users out of the Agent.", "Access"},
	{PermAdministrator, "Administrator", "Grants every permission and bypasses permission checks.", "Access"},
}

var (
	permissionByID = func() map[string]Permission {
		out := make(map[string]Permission, len(PermissionCatalog))
		for _, p := range PermissionCatalog {
			out[p.ID] = p
		}
		return out
	}()
	allPermissionIDs = func() []string {
		out := make([]string, 0, len(PermissionCatalog))
		for _, p := range PermissionCatalog {
			out = append(out, p.ID)
		}
		return out
	}()
)

// AllPermissionIDs returns the permission catalog IDs in display order.
func AllPermissionIDs() []string {
	return append([]string(nil), allPermissionIDs...)
}

// IsValidPermission reports whether id is in the catalog.
func IsValidPermission(id string) bool {
	_, ok := permissionByID[id]
	return ok
}

// PublicProcedures are the only RPCs callable without a bearer credential.
var PublicProcedures = map[string]bool{
	tinkerv1connect.AuthServiceLoginProcedure: true,
}

// procedurePermissions maps every protected RPC to a required permission.
// An empty string means "any authenticated principal, no specific permission".
var procedurePermissions = map[string]string{
	tinkerv1connect.AgentServiceGetInfoProcedure:        "",
	tinkerv1connect.AgentServiceWatchHostStatsProcedure: PermHostStatsView,

	tinkerv1connect.AuthServiceLogoutProcedure:             "",
	tinkerv1connect.AuthServiceGetCurrentUserProcedure:     "",
	tinkerv1connect.AuthServiceChangePasswordProcedure:     "",
	tinkerv1connect.AuthServiceRevokeAllSessionsProcedure:  PermSessionsRevoke,
	tinkerv1connect.AuthServiceGetAuthSettingsProcedure:    "",
	tinkerv1connect.AuthServiceUpdateAuthSettingsProcedure: PermUsersManage,

	tinkerv1connect.UserServiceListUsersProcedure:          PermUsersView,
	tinkerv1connect.UserServiceCreateUserProcedure:         PermUsersManage,
	tinkerv1connect.UserServiceUpdateUserProcedure:         PermUsersManage,
	tinkerv1connect.UserServiceDeleteUserProcedure:         PermUsersManage,
	tinkerv1connect.UserServiceResetPasswordProcedure:      PermUsersManage,
	tinkerv1connect.UserServiceRevokeUserSessionsProcedure: PermSessionsRevoke,

	tinkerv1connect.RoleServiceListRolesProcedure:       PermRolesView,
	tinkerv1connect.RoleServiceListPermissionsProcedure: PermRolesView,
	tinkerv1connect.RoleServiceCreateRoleProcedure:      PermRolesManage,
	tinkerv1connect.RoleServiceUpdateRoleProcedure:      PermRolesManage,
	tinkerv1connect.RoleServiceDeleteRoleProcedure:      PermRolesManage,

	tinkerv1connect.ServerServiceListServersProcedure:           PermServersView,
	tinkerv1connect.ServerServiceCreateServerProcedure:          PermServersCreate,
	tinkerv1connect.ServerServiceFindImportableServersProcedure: PermServersImport,
	tinkerv1connect.ServerServiceImportServerProcedure:          PermServersImport,
	tinkerv1connect.ServerServiceGetServerStatusProcedure:       PermServersView,
	tinkerv1connect.ServerServiceStartServerProcedure:           PermServersStart,
	tinkerv1connect.ServerServiceStopServerProcedure:            PermServersStop,
	tinkerv1connect.ServerServiceSendCommandProcedure:           PermServersCommand,
	tinkerv1connect.ServerServiceWatchConsoleProcedure:          PermServersConsoleView,
	tinkerv1connect.ServerServiceGetServerStatsProcedure:        PermServersStatsView,
	tinkerv1connect.ServerServiceWatchServerStatsProcedure:      PermServersStatsView,
	tinkerv1connect.ServerServiceRewalkServerStorageProcedure:   PermServersRewalk,
	tinkerv1connect.ServerServiceGetServerConfigProcedure:       PermServersView,
	tinkerv1connect.ServerServiceUpdateServerConfigProcedure:    PermServersManage,
	tinkerv1connect.ServerServiceResetServerConfigProcedure:     PermServersManage,
	tinkerv1connect.ServerServiceChangeServerSoftwareProcedure:  PermServersManage,
	tinkerv1connect.ServerServiceSetServerIconProcedure:         PermServersManage,
	tinkerv1connect.ServerServiceDeleteServerIconProcedure:      PermServersManage,
	tinkerv1connect.ServerServiceDeleteServerProcedure:          PermServersDelete,
	tinkerv1connect.ServerServiceInstallModProcedure:            PermModsInstall,
	tinkerv1connect.ServerServiceRemoveModProcedure:             PermModsRemove,
	tinkerv1connect.ServerServiceChangeVersionProcedure:         PermModsChangeVersion,
	tinkerv1connect.ServerServiceListModsProcedure:              PermModsView,
	tinkerv1connect.ServerServiceExportModpackProcedure:         PermModsView,
	tinkerv1connect.ServerServiceImportModpackProcedure:         PermModsInstall,

	tinkerv1connect.FileServiceListFilesProcedure:  PermFilesView,
	tinkerv1connect.FileServiceReadFileProcedure:   PermFilesRead,
	tinkerv1connect.FileServiceWriteFileProcedure:  PermFilesWrite,
	tinkerv1connect.FileServiceCreateFileProcedure: PermFilesCreate,
	tinkerv1connect.FileServiceDeleteFileProcedure: PermFilesDelete,
	tinkerv1connect.FileServiceRenameFileProcedure: PermFilesRename,

	tinkerv1connect.PresenceServiceWatchCursorsProcedure: PermServersView,
	tinkerv1connect.PresenceServiceUpdateCursorProcedure: PermServersView,
}

// RequiredPermission returns the permission needed for a procedure. known is
// false for unknown procedures, which are denied by default.
func RequiredPermission(procedure string) (permission string, known bool) {
	permission, known = procedurePermissions[procedure]
	return permission, known
}

// Procedures allowed while a user is required to change their password.
var passwordChangeAllowed = map[string]bool{
	tinkerv1connect.AgentServiceGetInfoProcedure:        true,
	tinkerv1connect.AuthServiceGetCurrentUserProcedure:  true,
	tinkerv1connect.AuthServiceChangePasswordProcedure:  true,
	tinkerv1connect.AuthServiceLogoutProcedure:          true,
	tinkerv1connect.AuthServiceGetAuthSettingsProcedure: true,
}

func passwordChangeAllowedProcedure(procedure string) bool {
	return passwordChangeAllowed[procedure]
}
