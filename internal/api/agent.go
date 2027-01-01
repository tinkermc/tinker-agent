package api

import (
	"context"
	"os"
	"runtime"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"

	tinkerv1 "github.com/tinkermc/tinker-agent/gen/tinker/v1"
	"github.com/tinkermc/tinker-agent/gen/tinker/v1/tinkerv1connect"
)

const Version = "0.4.0"

type Agent struct {
	tinkerv1connect.UnimplementedAgentServiceHandler
	DataDir   string    // folder for disk usage
	StartedAt time.Time // when this agent process started
}

func (a *Agent) diskPath() string {
	if a.DataDir != "" { // valid path
		return a.DataDir
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return "."
}

func (a *Agent) diskUsage(ctx context.Context) (*disk.UsageStat, error) {
	return disk.UsageWithContext(ctx, a.diskPath())
}

func NewAgent(dataDir string) *Agent {
	return &Agent{
		DataDir:   dataDir,
		StartedAt: time.Now(),
	}
}

func (a *Agent) uptimeSeconds() uint64 {
	if a.StartedAt.IsZero() {
		return 0
	}
	elapsed := time.Since(a.StartedAt)
	if elapsed < 0 { // clock adjustment saftey
		return 0
	}
	return uint64(elapsed / time.Second)
}

func (a *Agent) GetInfo(ctx context.Context, req *tinkerv1.GetInfoRequest) (*tinkerv1.GetInfoResponse, error) {
	hostname, _ := os.Hostname()
	hostUp, _ := host.UptimeWithContext(ctx)
	return &tinkerv1.GetInfoResponse{
		AgentVersion:       Version,
		Hostname:           hostname,
		Os:                 runtime.GOOS,
		HostUptimeSeconds:  hostUp,
		AgentUptimeSeconds: a.uptimeSeconds(),
	}, nil
}

func (a *Agent) WatchHostStats(ctx context.Context, req *tinkerv1.WatchHostStatsRequest, stream tinkerv1connect.AgentServiceWatchHostStatsServerStream) error {
	for {
		pct, err := cpu.PercentWithContext(ctx, time.Second, false) // waits 1s, then measures
		if err != nil {
			if ctx.Err() != nil {
				return nil // Dash disconnected — normal
			}
			return err
		}
		vm, err := mem.VirtualMemoryWithContext(ctx)
		if err != nil {
			return err
		}
		hostUp, _ := host.UptimeWithContext(ctx)
		cpuPct := 0.0
		if len(pct) > 0 {
			cpuPct = pct[0]
		}

		diskPath := a.diskPath()
		var diskTotal, diskUsed, diskFree uint64
		var diskUsedPct float64

		if du, err := disk.UsageWithContext(ctx, diskPath); err == nil {
			diskTotal = du.Total
			diskUsed = du.Used
			diskFree = du.Free
			diskUsedPct = du.UsedPercent
		}

		if err := stream.Send(&tinkerv1.WatchHostStatsResponse{
			CpuPercent:         cpuPct,
			MemUsedBytes:       vm.Used,
			MemTotalBytes:      vm.Total,
			HostUptimeSeconds:  hostUp,
			AgentUptimeSeconds: a.uptimeSeconds(),

			DiskTotalBytes:  diskTotal,
			DiskUsedBytes:   diskUsed,
			DiskFreeBytes:   diskFree,
			DiskUsedPercent: diskUsedPct,
			DiskPath:        diskPath,
		}); err != nil {
			return err
		}
	}
}
