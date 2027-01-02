package api

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"

	tinkerv1 "github.com/tinkermc/tinker-agent/gen/tinker/v1"
	"github.com/tinkermc/tinker-agent/gen/tinker/v1/tinkerv1connect"
	"github.com/tinkermc/tinker-agent/internal/mc"
)

type Servers struct {
	tinkerv1connect.UnimplementedServerServiceHandler
	Manager *mc.Manager
}

// ---------- v0.5.0 (server settings tab) ----------

func (s *Servers) GetServerConfig(ctx context.Context, req *tinkerv1.GetServerConfigRequest) (*tinkerv1.GetServerConfigResponse, error) {
	cfg, icon, err := s.Manager.ServerConfig(req.ServerId)
	if err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.GetServerConfigResponse{Config: toProtoServerConfig(cfg), Icon: icon}, nil
}

func (s *Servers) UpdateServerConfig(ctx context.Context, req *tinkerv1.UpdateServerConfigRequest) (*tinkerv1.UpdateServerConfigResponse, error) {
	cfg, err := s.Manager.UpdateConfig(req.ServerId, mc.ConfigUpdate{
		Name:         req.Name,
		Motd:         req.Motd,
		Difficulty:   req.Difficulty,
		Gamemode:     req.Gamemode,
		MaxPlayers:   req.MaxPlayers,
		ViewDistance: req.ViewDistance,
		PvP:          req.Pvp,
		Whitelist:    req.Whitelist,
		OnlineMode:   req.OnlineMode,
		AllowFlight:  req.AllowFlight,
		MemoryMB:     req.MemoryMb,
		Port:         req.Port,
	})
	if err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.UpdateServerConfigResponse{Config: toProtoServerConfig(cfg)}, nil
}

func (s *Servers) ResetServerConfig(ctx context.Context, req *tinkerv1.ResetServerConfigRequest) (*tinkerv1.ResetServerConfigResponse, error) {
	cfg, err := s.Manager.ResetConfig(req.ServerId)
	if err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.ResetServerConfigResponse{Config: toProtoServerConfig(cfg)}, nil
}

func (s *Servers) ChangeServerSoftware(ctx context.Context, req *tinkerv1.ChangeServerSoftwareRequest) (*tinkerv1.ChangeServerSoftwareResponse, error) {
	kind := ""
	if req.Type != tinkerv1.ServerType_SERVER_TYPE_UNSPECIFIED {
		kind = typeToString(req.Type)
	}
	info, err := s.Manager.ChangeSoftware(ctx, req.ServerId, kind, req.Version)
	if err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.ChangeServerSoftwareResponse{Server: toProto(info)}, nil
}

func (s *Servers) SetServerIcon(ctx context.Context, req *tinkerv1.SetServerIconRequest) (*tinkerv1.SetServerIconResponse, error) {
	if err := s.Manager.SetIcon(req.ServerId, req.Data); err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.SetServerIconResponse{}, nil
}

func (s *Servers) DeleteServerIcon(ctx context.Context, req *tinkerv1.DeleteServerIconRequest) (*tinkerv1.DeleteServerIconResponse, error) {
	if err := s.Manager.DeleteIcon(req.ServerId); err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.DeleteServerIconResponse{}, nil
}

func (s *Servers) DeleteServer(ctx context.Context, req *tinkerv1.DeleteServerRequest) (*tinkerv1.DeleteServerResponse, error) {
	if err := s.Manager.DeleteServer(req.ServerId); err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.DeleteServerResponse{}, nil
}

// ---------- v0.4.0 (statistics, mod depedencies install update) ----------
func (s *Servers) GetServerStats(ctx context.Context, req *tinkerv1.GetServerStatsRequest) (*tinkerv1.GetServerStatsResponse, error) {
	stats, err := s.Manager.Stats(ctx, req.ServerId, 500*time.Millisecond)
	if err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.GetServerStatsResponse{Stats: toProtoServerStats(stats)}, nil
}

func (s *Servers) WatchServerStats(ctx context.Context, req *tinkerv1.WatchServerStatsRequest, stream tinkerv1connect.ServerServiceWatchServerStatsServerStream) error {
	interval := time.Duration(req.IntervalMs) * time.Millisecond
	switch {
	case interval <= 0:
		interval = 2 * time.Second
	case interval < 500*time.Millisecond:
		interval = 500 * time.Millisecond
	case interval > 30*time.Second:
		interval = 30 * time.Second
	}

	for {
		stats, err := s.Manager.Stats(ctx, req.ServerId, interval)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return toConnect(err)
		}
		if ctx.Err() != nil {
			return nil
		}
		if err := stream.Send(&tinkerv1.WatchServerStatsResponse{Stats: toProtoServerStats(stats)}); err != nil {
			return err
		}
		if !stats.Running {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(interval):
			}
		}
	}
}

func (s *Servers) RewalkServerStorage(ctx context.Context, req *tinkerv1.RewalkServerStorageRequest) (*tinkerv1.RewalkServerStorageResponse, error) {
	size, err := s.Manager.RewalkStorage(ctx, req.ServerId)
	if err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.RewalkServerStorageResponse{StorageUsedBytes: size}, nil
}

// ---------- v0.2.0 beta2 (mods update) ----------
func (s *Servers) InstallMod(ctx context.Context, req *tinkerv1.InstallModRequest) (*tinkerv1.InstallModResponse, error) {
	info, err := s.Manager.InstallMod(ctx, req.ServerId, req.ProjectId, req.VersionId)
	if err != nil {
		return nil, toConnect(err)
	}

	return &tinkerv1.InstallModResponse{Mod: toProtoMod(info)}, nil
}

func (s *Servers) RemoveMod(ctx context.Context, req *tinkerv1.RemoveModRequest) (*tinkerv1.RemoveModResponse, error) {
	err := s.Manager.RemoveMod(ctx, req.Path)
	if err != nil {
		return nil, toConnect(err)
	}

	return &tinkerv1.RemoveModResponse{}, nil
}

func (s *Servers) ChangeVersion(ctx context.Context, req *tinkerv1.ChangeVersionRequest) (*tinkerv1.ChangeVersionResponse, error) {
	info, err := s.Manager.ChangeVersion(ctx, req.Path, req.Version)
	if err != nil {
		return nil, toConnect(err)
	}

	return &tinkerv1.ChangeVersionResponse{Mod: toProtoMod(info)}, nil
}

func (s *Servers) ListMods(ctx context.Context, req *tinkerv1.ListModsRequest) (*tinkerv1.ListModsResponse, error) {
	list, err := s.Manager.ListMods(ctx, req.ServerId)
	if err != nil {
		return nil, toConnect(err)
	}
	resp := &tinkerv1.ListModsResponse{}
	for _, info := range list {
		resp.Mods = append(resp.Mods, toProtoMod(info))
	}
	return resp, nil
}

func (s *Servers) ExportModpack(ctx context.Context, req *tinkerv1.ExportModpackRequest) (*tinkerv1.ExportModpackResponse, error) {
	filename, data, err := s.Manager.ExportModpack(ctx, req.ServerId)
	if err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.ExportModpackResponse{Filename: filename, Data: data}, nil
}

func (s *Servers) ImportModpack(ctx context.Context, req *tinkerv1.ImportModpackRequest) (*tinkerv1.ImportModpackResponse, error) {
	name, versionID, files, err := s.Manager.ImportModpack(ctx, req.ServerId, req.Data)
	if err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.ImportModpackResponse{Name: name, VersionId: versionID, FilesInstalled: files}, nil
}

// ---------- v0.1.0 beta----------

func (s *Servers) ListServers(ctx context.Context, req *tinkerv1.ListServersRequest) (*tinkerv1.ListServersResponse, error) {
	list, err := s.Manager.List()
	if err != nil {
		return nil, toConnect(err)
	}
	resp := &tinkerv1.ListServersResponse{}
	for _, info := range list {
		resp.Servers = append(resp.Servers, toProto(info))
	}
	return resp, nil
}

func (s *Servers) CreateServer(ctx context.Context, req *tinkerv1.CreateServerRequest) (*tinkerv1.CreateServerResponse, error) {
	info, err := s.Manager.Create(ctx, mc.CreateOptions{
		Name:       req.Name,
		Type:       typeToString(req.Type),
		Version:    req.Version,
		MemoryMB:   int(req.MemoryMb),
		Port:       int(req.Port),
		AcceptEULA: req.AcceptEula,
	})
	if err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.CreateServerResponse{Server: toProto(info)}, nil
}

func (s *Servers) FindImportableServers(ctx context.Context, req *tinkerv1.FindImportableServersRequest) (*tinkerv1.FindImportableServersResponse, error) {
	found, err := s.Manager.FindImportable(req.Folder)
	if err != nil {
		return nil, toConnect(err)
	}
	resp := &tinkerv1.FindImportableServersResponse{}
	for _, f := range found {
		resp.Servers = append(resp.Servers, &tinkerv1.ImportableServer{
			Path:          f.Path,
			SuggestedName: f.SuggestedName,
			Jar:           f.Jar,
			Port:          int32(f.Port),
			Source:        f.Source,
		})
	}
	return resp, nil
}

func (s *Servers) ImportServer(ctx context.Context, req *tinkerv1.ImportServerRequest) (*tinkerv1.ImportServerResponse, error) {
	info, err := s.Manager.Import(req.Path, req.Name, req.Jar, int(req.MemoryMb))
	if err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.ImportServerResponse{Server: toProto(info)}, nil
}

// ---------- v0.0.1 alpha ----------

func (s *Servers) GetServerStatus(ctx context.Context, req *tinkerv1.GetServerStatusRequest) (*tinkerv1.GetServerStatusResponse, error) {
	running, err := s.Manager.Running(req.ServerId)
	if err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.GetServerStatusResponse{Running: running}, nil
}

func (s *Servers) StartServer(ctx context.Context, req *tinkerv1.StartServerRequest) (*tinkerv1.StartServerResponse, error) {
	if err := s.Manager.Start(req.ServerId); err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.StartServerResponse{}, nil
}

func (s *Servers) StopServer(ctx context.Context, req *tinkerv1.StopServerRequest) (*tinkerv1.StopServerResponse, error) {
	if err := s.Manager.Stop(req.ServerId); err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.StopServerResponse{}, nil
}

func (s *Servers) SendCommand(ctx context.Context, req *tinkerv1.SendCommandRequest) (*tinkerv1.SendCommandResponse, error) {
	if err := s.Manager.Send(req.ServerId, req.Command); err != nil {
		return nil, toConnect(err)
	}
	return &tinkerv1.SendCommandResponse{}, nil
}

func (s *Servers) WatchConsole(ctx context.Context, req *tinkerv1.WatchConsoleRequest, stream tinkerv1connect.ServerServiceWatchConsoleServerStream) error {
	history, lines, stop, err := s.Manager.Watch(req.ServerId)
	if err != nil {
		return toConnect(err)
	}
	defer stop()

	for _, line := range history { // first, catch Dash up on what it missed
		if err := stream.Send(&tinkerv1.WatchConsoleResponse{Line: line}); err != nil {
			return err
		}
	}
	for { // then send every new line as it happens
		select {
		case <-ctx.Done():
			return nil // Dash disconnected
		case line := <-lines:
			if err := stream.Send(&tinkerv1.WatchConsoleResponse{Line: line}); err != nil {
				return err
			}
		}
	}
}

// ---------- Helpers ----------

// toProto turns the mc package's ServerInfo into the message Dash receives.
func toProto(info mc.ServerInfo) *tinkerv1.Server {
	return &tinkerv1.Server{
		Id:       info.ID,
		Name:     info.Name,
		Type:     typeFromString(info.Type),
		Version:  info.Version,
		MemoryMb: int32(info.MemoryMB),
		Port:     int32(info.Port),
		Running:  info.Running,
	}
}

func toProtoServerConfig(cfg mc.ServerConfig) *tinkerv1.ServerConfig {
	return &tinkerv1.ServerConfig{
		Name:         cfg.Name,
		Motd:         cfg.Motd,
		Difficulty:   cfg.Difficulty,
		Gamemode:     cfg.Gamemode,
		MaxPlayers:   int32(cfg.MaxPlayers),
		ViewDistance: int32(cfg.ViewDistance),
		Pvp:          cfg.PvP,
		Whitelist:    cfg.Whitelist,
		OnlineMode:   cfg.OnlineMode,
		AllowFlight:  cfg.AllowFlight,
		MemoryMb:     int32(cfg.MemoryMB),
		Port:         int32(cfg.Port),
		HasIcon:      cfg.HasIcon,
		JavaVersion:  cfg.JavaVersion,
	}
}

func toProtoServerStats(stats mc.ServerStats) *tinkerv1.ServerStats {
	return &tinkerv1.ServerStats{
		ServerId:         stats.ID,
		Running:          stats.Running,
		CpuPercent:       stats.CPUPercent,
		MemRssBytes:      stats.MemRSSBytes,
		MemVmsBytes:      stats.MemVMSBytes,
		MemLimitBytes:    stats.MemLimitBytes,
		StorageUsedBytes: stats.StorageBytes,
		DiskTotalBytes:   stats.DiskTotalBytes,
		DiskFreeBytes:    stats.DiskFreeBytes,
		DiskUsedPercent:  stats.DiskUsedPercent,
	}
}

func toProtoMod(info mc.ModInfo) *tinkerv1.Mod {
	return &tinkerv1.Mod{
		Name:      info.Name,
		IconPath:  info.IconPath,
		Desc:      info.Desc,
		SourceUrl: info.SourceURL,
		Path:      info.Path,
		Version:   info.Version,
		IsLatest:  info.IsLatest,
		Author:    info.Author,
		Enabled:   info.Enabled,
		AuthorUrl: info.AuthorURL,
		ProjectId: info.ProjectID,
		VersionId: info.VersionID,
	}
}

func typeToString(t tinkerv1.ServerType) string {
	switch t {
	case tinkerv1.ServerType_SERVER_TYPE_PAPER:
		return "paper"
	case tinkerv1.ServerType_SERVER_TYPE_FABRIC:
		return "fabric"
	case tinkerv1.ServerType_SERVER_TYPE_NEOFORGE:
		return "neoforge"
	case tinkerv1.ServerType_SERVER_TYPE_OTHER:
		return "other"
	default:
		return "vanilla"
	}
}

func typeFromString(s string) tinkerv1.ServerType {
	switch s {
	case "vanilla":
		return tinkerv1.ServerType_SERVER_TYPE_VANILLA
	case "paper":
		return tinkerv1.ServerType_SERVER_TYPE_PAPER
	case "fabric":
		return tinkerv1.ServerType_SERVER_TYPE_FABRIC
	case "neoforge":
		return tinkerv1.ServerType_SERVER_TYPE_NEOFORGE
	default:
		return tinkerv1.ServerType_SERVER_TYPE_OTHER
	}
}

// toConnect turns our errors into error codes Dash can understand.
func toConnect(err error) error {
	switch {
	case errors.Is(err, mc.ErrModNotFound), errors.Is(err, mc.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err.Error())
	case errors.Is(err, mc.ErrModAlreadyAdded):
		return connect.NewError(connect.CodeAlreadyExists, err.Error())
	case errors.Is(err, mc.ErrModNotManaged):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	case errors.Is(err, mc.ErrBadID), errors.Is(err, mc.ErrEULA), errors.Is(err, mc.ErrBadName),
		errors.Is(err, mc.ErrBadType), errors.Is(err, mc.ErrBadVersion), errors.Is(err, mc.ErrBadMemory),
		errors.Is(err, mc.ErrBadPort), errors.Is(err, mc.ErrBadPath), errors.Is(err, mc.ErrBadConfig):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	case errors.Is(err, mc.ErrNoJar), errors.Is(err, mc.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err.Error())
	case errors.Is(err, mc.ErrNoAccess):
		return connect.NewError(connect.CodePermissionDenied, err.Error())
	case errors.Is(err, mc.ErrAlreadyRunning), errors.Is(err, mc.ErrNotRunning), errors.Is(err, mc.ErrSourceRunning), errors.Is(err, mc.ErrBusy):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	default:
		return connect.NewError(connect.CodeInternal, err.Error())
	}
}
