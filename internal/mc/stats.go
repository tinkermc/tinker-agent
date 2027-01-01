package mc

import (
	"context"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/process"
)

type ServerStats struct {
	ID              string
	Running         bool
	CPUPercent      float64
	MemRSSBytes     uint64
	MemVMSBytes     uint64
	MemLimitBytes   uint64
	StorageBytes    uint64
	DiskTotalBytes  uint64
	DiskFreeBytes   uint64
	DiskUsedPercent float64
}

type storageCacheEntry struct {
	size uint64
	at   time.Time
}

const storageCacheTTL = 30 * time.Minute

// PID returns the OS process ID of a running server or ErrNotRunning.
func (m *Manager) PID(id string) (int32, error) {
	info, err := m.Info(id)
	if err != nil {
		return 0, err
	}
	if !info.Running {
		return 0, ErrNotRunning
	}

	s, err := m.get(id)
	if err != nil {
		return 0, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running || s.cmd == nil || s.cmd.Process == nil {
		return 0, ErrNotRunning
	}
	return int32(s.cmd.Process.Pid), nil
}

// Stats returns a snapshot for one server. cpuWindow is how long to sample
// CPU for; it blocks for roughly that duration while the server is running.
func (m *Manager) Stats(ctx context.Context, id string, cpuWindow time.Duration) (ServerStats, error) {
	info, err := m.Info(id)
	if err != nil {
		return ServerStats{}, err
	}

	dir := filepath.Join(m.Root, id) // id was validated by m.Info
	out := ServerStats{
		ID:            id,
		Running:       info.Running,
		MemLimitBytes: uint64(info.MemoryMB) * 1024 * 1024,
	}

	if du, err := disk.UsageWithContext(ctx, dir); err == nil {
		out.DiskTotalBytes = du.Total
		out.DiskFreeBytes = du.Free
		out.DiskUsedPercent = du.UsedPercent
	}
	if size, err := m.cachedDirSize(ctx, id); err == nil {
		out.StorageBytes = size
	}

	if !info.Running {
		return out, nil
	}

	pid, err := m.PID(id)
	if err != nil {
		return out, nil // stopped between Info and PID
	}
	proc, err := process.NewProcessWithContext(ctx, pid)
	if err != nil {
		return out, nil // process exited between PID and NewProcess
	}

	if cpuWindow <= 0 {
		cpuWindow = 500 * time.Millisecond
	}
	if pct, err := proc.PercentWithContext(ctx, cpuWindow); err == nil {
		out.CPUPercent = pct
	}
	if mi, err := proc.MemoryInfoWithContext(ctx); err == nil && mi != nil {
		out.MemRSSBytes = mi.RSS
		out.MemVMSBytes = mi.VMS
	}
	return out, nil
}

// cachedDirSize avoids re-walking a large server folder on every stats call.
// The size is refreshed at most once every storageCacheTTL.
func (m *Manager) cachedDirSize(ctx context.Context, id string) (uint64, error) {
	now := time.Now()

	m.storageMu.Lock()
	if m.storageCache != nil {
		if entry, ok := m.storageCache[id]; ok && now.Sub(entry.at) < storageCacheTTL {
			m.storageMu.Unlock()
			return entry.size, nil
		}
	}
	m.storageMu.Unlock()

	return m.RewalkStorage(ctx, id)
}

// RewalkStorage walks the server folder and replaces the cached size.
// Use this when the frontend asks for a fresh folder-size measurement.
func (m *Manager) RewalkStorage(ctx context.Context, id string) (uint64, error) {
	if _, err := m.Info(id); err != nil {
		return 0, err
	}
	dir := filepath.Join(m.Root, id)
	size, err := dirSize(ctx, dir)
	if err != nil {
		return 0, err
	}

	m.storageMu.Lock()
	if m.storageCache == nil {
		m.storageCache = map[string]storageCacheEntry{}
	}
	m.storageCache[id] = storageCacheEntry{size: size, at: time.Now()}
	m.storageMu.Unlock()
	return size, nil
}

func dirSize(ctx context.Context, root string) (uint64, error) {
	var total uint64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil // skip unreadable files/folders instead of failing stats
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return nil
			}
			if info.Size() > 0 {
				total += uint64(info.Size())
			}
		}
		return nil
	})
	return total, err
}
