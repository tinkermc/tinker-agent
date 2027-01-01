# Tinker Agent Backend Cookbook

A practical, mix-and-match guide to adding statistics and RPCs to the Agent.

This book assumes you know a little Luau/Python/TypeScript, but not Go or
Protobuf. Each recipe is self-contained, and the last section explains how to
combine the recipes into complete endpoints.

**You do not need to add any new dependency for the stats in this book.**
`github.com/shirou/gopsutil/v4` is already in `go.mod`.

---

## Table of contents

1. [How the Agent is put together](#1-how-the-agent-is-put-together)
2. [Go in 5 minutes for Python/TS/Luau developers](#2-go-in-5-minutes)
3. [Protobuf in 5 minutes](#3-protobuf-in-5-minutes)
4. [The universal recipe: adding any capability](#4-the-universal-recipe)
5. [Ingredient pages](#5-ingredient-pages)
   - [5.1 Add a unary RPC](#51-add-a-unary-rpc)
   - [5.2 Add a streaming RPC](#52-add-a-streaming-rpc)
   - [5.3 Add fields to an existing message](#53-add-fields-to-an-existing-message)
   - [5.4 Expose something from `mc.Manager` safely](#54-expose-something-from-mcmanager-safely)
   - [5.5 Call an OS/gopsutil function](#55-call-an-osgopsutil-function)
   - [5.6 Convert an internal struct to protobuf](#56-convert-an-internal-struct-to-protobuf)
   - [5.7 Return errors properly](#57-return-errors-properly)
   - [5.8 Add a whole new proto service](#58-add-a-whole-new-proto-service)
6. [Recipe pages for the requested stats](#6-recipe-pages)
   - [6.1 Host uptime](#61-host-uptime)
   - [6.2 Agent uptime](#62-agent-uptime)
   - [6.3 Host storage (filesystem capacity)](#63-host-storage-filesystem-capacity)
   - [6.4 Assemble all host/agent stats into `WatchHostStats`](#64-assemble-all-hostagent-stats-into-watchhoststats)
   - [6.5 Per-server CPU and memory](#65-per-server-cpu-and-memory)
   - [6.6 Per-server storage (server folder size)](#66-per-server-storage-server-folder-size)
   - [6.7 Assemble per-server stats: unary + streaming RPC](#67-assemble-per-server-stats-unary--streaming-rpc)
   - [6.8 Optional: all host disks/partitions](#68-optional-all-host-diskspartitions)
7. [Mix-and-match worksheet](#7-mix-and-match-worksheet)
8. [Testing and smoke tests](#8-testing-and-smoke-tests)
9. [Reference tables and common mistakes](#9-reference-tables-and-common-mistakes)

---

## 1. How the Agent is put together

A request from Dash travels through this path:

```
Dash web app
  -> HTTP server (withCORS -> withToken)
  -> ConnectRPC mux
  -> generated handler interface in gen/tinker/v1/tinkerv1connect
  -> your method in internal/api
  -> your business logic in internal/mc (or direct gopsutil calls for host data)
  -> protobuf response message
  -> generated serialization back to Dash
```

### Files you will touch

| File | What it is for |
| --- | --- |
| `proto/tinker/v1/agent.proto` | API contract for agent-wide things: version, hostname, host stats |
| `proto/tinker/v1/server.proto` | API contract for Minecraft servers: start/stop, console, mods, per-server stats |
| `proto/tinker/v1/file.proto` | API contract for the file browser service |
| `gen/tinker/v1/*.pb.go` | **Generated** protobuf Go structs. Never edit by hand |
| `gen/tinker/v1/tinkerv1connect/*.connect.go` | **Generated** ConnectRPC client/server interfaces. Never edit by hand |
| `internal/api/agent.go` | Implementation of `AgentService` |
| `internal/api/server.go` | Implementation of `ServerService` |
| `internal/api/server.go` helpers | `toProto...` functions and `toConnect` error mapping |
| `internal/mc/manager.go` | Starts/stops Minecraft Java processes and tracks their state |
| `internal/mc/settings.go` | `ServerInfo` and `tinker.json` settings |
| `internal/mc/stats.go` | **New file** for per-server stats in this cookbook |
| `internal/mc/file_service.go` | Example of a service implemented directly in `internal/mc` |
| `cmd/tinker-agent/main.go` | Wires services and managers together, starts HTTP server |

### Two services, two kinds of handler

- `AgentService` (`internal/api/agent.go`) is about the whole machine and the
  Agent process itself. It has no `mc.Manager` right now. If it needs to know
  about servers, pass `*mc.Manager` into its struct (or keep server stats on
  `ServerService`).
- `ServerService` (`internal/api/server.go`) already has
  `Manager *mc.Manager`, so per-server stats belong here.

### The golden loop

Whenever you change a `.proto` file, run from the repo root:

```bash
buf lint
buf generate
```

`buf lint` checks the API style rules. `buf generate` rewrites the files under
`gen/`. The generated code is what your Go code imports.

> If you do not have `buf`, install it with:
>
> ```bash
> go install github.com/bufbuild/buf/cmd/buf@latest
> ```
>
> Make sure `$(go env GOPATH)/bin` is on your `PATH`. The repo's
> `buf.gen.yaml` uses Buf's remote Go/Connect plugins, so generation needs
> network access.

---

## 2. Go in 5 minutes

For Python/TypeScript/Luau developers, here are the parts of Go used in this
codebase.

### Packages and imports

```go
package api

import (
    "context"
    "time"

    tinkerv1 "github.com/tinkermc/tinker-agent/gen/tinker/v1"
    "github.com/tinkermc/tinker-agent/internal/mc"
)
```

- A folder is a package. All files in `internal/api` are `package api`.
- Capitalized names are exported (`Manager`, `Stats`, `GetInfo`).
  Lowercase names are private to the package (`dirSize`, `toProto`, `uptimeSeconds`).
- Unused imports are a compile error. Your editor/gofmt can clean them.
- An import can be aliased: `tinkerv1 "github.com/.../gen/tinker/v1"`.

### Structs and methods

```go
type Agent struct {
    tinkerv1connect.UnimplementedAgentServiceHandler
    DataDir   string
    StartedAt time.Time
}

func (a *Agent) uptimeSeconds() uint64 {
    return uint64(time.Since(a.StartedAt) / time.Second)
}
```

- `type X struct { ... }` is like a class with only fields.
- `func (a *Agent) Method(...)` is a method. The receiver `a *Agent` is like
  `this`/`self`. It is a pointer, so it sees the real struct.
- Fields are initialized with named literals:
  `&Agent{DataDir: root, StartedAt: time.Now()}`.

### Errors are values, not exceptions

```go
value, err := doSomething(ctx)
if err != nil {
    return nil, err
}
```

- Go has no `try`/`catch`. Functions return an `error` as their last result.
- Check `if err != nil` immediately.
- `errors.Is(err, mc.ErrNotRunning)` checks for a known error.
- In RPC handlers, convert errors to Connect errors with `toConnect(err)`.

### Context

Most functions that do I/O take `ctx context.Context` as their first argument.

- `ctx` is cancelled when Dash disconnects or the Agent shuts down.
- Pass it to gopsutil `...WithContext(ctx)` calls and `exec`/file operations.
- In streaming loops, treat a cancelled context as a normal disconnect:
  `if ctx.Err() != nil { return nil }`.

### Slices, maps, nil

```go
pct, err := cpu.PercentWithContext(ctx, time.Second, false)
if len(pct) > 0 { // always check before pct[0]
    value := pct[0]
}
```

- Slices are dynamically sized arrays, like Python lists/TS arrays.
- Map keys are read with `value, ok := m[key]`.
- A pointer/interface can be `nil`. Always check before using pointer fields.
- `defer` is like `finally`: `s.mu.Lock(); defer s.mu.Unlock()`.

### Mutexes and goroutines

The Agent handles multiple requests at once (goroutines, like async tasks
running concurrently). Shared data must be protected:

```go
s.mu.Lock()
defer s.mu.Unlock()
running := s.running
```

- Do **not** hold a mutex while sleeping, walking a large folder, or doing
  network/process I/O. Copy the data you need under the lock, unlock, then do
  the slow thing. Otherwise `Start`/`Stop`/`SendCommand` will freeze.
- `go func() { ... }()` starts a goroutine.
- `<-ctx.Done()` waits for cancellation; `select` waits on whichever channel
  is ready first (used in streaming handlers).

### Streaming handlers

A server-streaming RPC is a function that sends messages repeatedly until
either side closes:

```go
func (s *Servers) WatchConsole(ctx context.Context, req *tinkerv1.WatchConsoleRequest, stream tinkerv1connect.ServerServiceWatchConsoleServerStream) error {
    for {
        select {
        case <-ctx.Done():
            return nil
        case line := <-lines:
            if err := stream.Send(&tinkerv1.WatchConsoleResponse{Line: line}); err != nil {
                return err
            }
        }
    }
}
```

There is no `stream.Send` returning a value plus error; it returns only an
`error`.

---

## 3. Protobuf in 5 minutes

A `.proto` file is a schema. You define the messages (data) and services
(functions). `buf generate` creates Go structs and ConnectRPC interfaces from
it. **The generated Go names are determined by the proto field names.**

### Scalar types

| Proto type | Generated Go type | Notes |
| --- | --- | --- |
| `double` | `float64` | CPU percent, ratios |
| `float` | `float32` | Rarely needed |
| `int32` / `uint32` | `int32` / `uint32` | Counts, ports |
| `int64` / `uint64` | `int64` / `uint64` | Bytes, seconds, timestamps |
| `bool` | `bool` | |
| `string` | `string` | |
| `bytes` | `[]byte` | Raw binary |
| `repeated T` | `[]T` | Arrays |
| `message Foo` field | `*Foo` | Pointer to generated struct |
| `google.protobuf.Timestamp` | `*timestamppb.Timestamp` | Import `google/protobuf/timestamp.proto` |
| `enum Foo` | `Foo` | Integers with names |

### Field names and generated Go names

Use `snake_case` in proto. It becomes `PascalCase` in Go, with acronyms
lowercased after the first letter:

| Proto field | Generated Go field |
| --- | --- |
| `cpu_percent` | `CpuPercent` |
| `mem_rss_bytes` | `MemRssBytes` |
| `mem_total_bytes` | `MemTotalBytes` |
| `server_id` | `ServerId` |
| `disk_used_percent` | `DiskUsedPercent` |
| `os` | `Os` |

This is why the existing code says `req.ServerId` and `AgentVersion`, and why
`server.go` sets `Id: info.ID` instead of `ID: info.ID`.

Generated messages also get getter methods (`GetCpuPercent()`), but in this
codebase handlers build and read the fields directly.

### Field numbers are the wire contract

```proto
message WatchHostStatsResponse {
  double cpu_percent = 1;
  uint64 mem_used_bytes = 2;
  uint64 mem_total_bytes = 3;
  uint64 host_uptime_seconds = 4; // new field
}
```

- The `= 1`, `= 2`, ... are field numbers, not defaults.
- Never change or reuse the number of an existing field: old Dash builds
  would decode it as the wrong thing.
- To add a field, use the next unused number. Old clients ignore unknown
  fields, so adding fields is backwards-compatible.
- To remove a field, delete it and add `reserved <number>;` (and optionally
  `reserved "old_name";`). See `jar_link` in `server.proto`.

### Services and RPCs

```proto
service AgentService {
  rpc GetInfo(GetInfoRequest) returns (GetInfoResponse);
  rpc WatchHostStats(WatchHostStatsRequest) returns (stream WatchHostStatsResponse);
}
```

- Unary: `returns (Response)`.
- Server-streaming: `returns (stream Response)`.
- `buf lint` with `STANDARD` rules expects each RPC to have request/response
  messages named `<RpcName>Request` and `<RpcName>Response`, and each RPC must
  use its own message types.
- `buf lint` also expects enum values to be prefixed with the enum name and to
  have a `_UNSPECIFIED = 0` value (see `ServerType` in `server.proto`).
- `buf lint` checks packages etc. Run it before generating so errors are clear.

### Generated ConnectRPC handler shape

In `gen/tinker/v1/tinkerv1connect/*.connect.go`, a unary RPC generates:

```go
GetInfo(context.Context, *v1.GetInfoRequest) (*v1.GetInfoResponse, error)
```

A server-streaming RPC generates:

```go
WatchConsole(context.Context, *v1.WatchConsoleRequest, ServerServiceWatchConsoleServerStream) error
```

Your handler struct embeds `UnimplementedXServiceHandler`, which supplies
stub methods so you only have to write the RPCs you care about. If you forget
to implement a new RPC, it still compiles and returns "unimplemented" at
runtime.

---

## 4. The universal recipe

Use this checklist for **any** new capability:

1. **Pick the shape.**
   - One snapshot at call time -> unary RPC.
   - Live updates every few seconds -> server-streaming RPC.
   - Is it about the machine/agent or a specific Minecraft server? ->
     `agent.proto`/`AgentService` or `server.proto`/`ServerService`.
2. **Edit the `.proto` file.**
   Add new fields to an existing message if it already exists; add a new RPC
   only if needed. Use new field numbers.
3. **Run `buf lint && buf generate`.**
   Fix lint errors before writing Go.
4. **Write the core logic.**
   - Host/agent metrics can live in `internal/api/agent.go`.
   - Per-server metrics belong in `internal/mc/stats.go` as methods on
     `Manager`, so the API layer stays thin and testable.
5. **Implement the handler method(s)** in `internal/api/...`.
   Convert internal data to protobuf messages with a `toProto...` helper.
6. **Wire anything new** in `cmd/tinker-agent/main.go`.
   For example, pass `root` into `api.NewAgent(root)`.
7. **Test.**
   `go test ./...`, `go vet ./...`, `go build ./...`, then smoke-test with
   `curl` or the Dash client.

### Where does my metric go?

| Kind of data | Service | File | Has `Manager`? |
| --- | --- | --- | --- |
| Agent version, hostname, OS | `AgentService` | `internal/api/agent.go` | Yes if added |
| Host CPU/RAM/uptime/disk | `AgentService` | `internal/api/agent.go` | No need |
| Agent uptime | `AgentService` | `internal/api/agent.go` | No |
| Server running state, PID, CPU/RAM | `ServerService` | `internal/api/server.go` -> `internal/mc/stats.go` | Yes |
| Server folder size | `ServerService` | `internal/api/server.go` -> `internal/mc/stats.go` | Yes |

---

## 5. Ingredient pages

These are the building blocks. You can jump to any page and copy the pattern.

### 5.1 Add a unary RPC

**Proto** (`proto/tinker/v1/server.proto`):

```proto
service ServerService {
  // ... existing rpcs ...
  rpc GetServerStats(GetServerStatsRequest) returns (GetServerStatsResponse);
}

message GetServerStatsRequest {
  string server_id = 1;
}
message GetServerStatsResponse {
  ServerStats stats = 1;
}
```

**Generate:**

```bash
buf lint && buf generate
```

**Handler** (`internal/api/server.go`):

```go
func (s *Servers) GetServerStats(ctx context.Context, req *tinkerv1.GetServerStatsRequest) (*tinkerv1.GetServerStatsResponse, error) {
    stats, err := s.Manager.Stats(ctx, req.ServerId, 500*time.Millisecond)
    if err != nil {
        return nil, toConnect(err)
    }
    return &tinkerv1.GetServerStatsResponse{Stats: toProtoServerStats(stats)}, nil
}
```

Done. `ServerService` is already registered in `main.go`, so no wiring is
needed for a new RPC on an existing service.

### 5.2 Add a streaming RPC

**Proto** (`proto/tinker/v1/server.proto`):

```proto
service ServerService {
  // ... existing rpcs ...
  rpc WatchServerStats(WatchServerStatsRequest) returns (stream WatchServerStatsResponse);
}

message WatchServerStatsRequest {
  string server_id = 1;
  uint32 interval_ms = 2; // 0 = default 2000ms
}
message WatchServerStatsResponse {
  ServerStats stats = 1;
}
```

**Generate:**

```bash
buf lint && buf generate
```

**Handler** (`internal/api/server.go`):

```go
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
                return nil // client disconnected
            }
            return toConnect(err)
        }
        if ctx.Err() != nil {
            return nil
        }
        if err := stream.Send(&tinkerv1.WatchServerStatsResponse{Stats: toProtoServerStats(stats)}); err != nil {
            return err
        }
        // When the server is stopped, Stats returns immediately (no CPU wait).
        // Sleep so the loop does not spin at 100% CPU.
        if !stats.Running {
            select {
            case <-ctx.Done():
                return nil
            case <-time.After(interval):
            }
        }
    }
}
```

Key ideas:

- The generated stream type name is
  `<ServiceName><RpcName>ServerStream`.
- `stream.Send` failing means the client closed or the network broke; return
  the error.
- `ctx.Done()` means a normal disconnect; return `nil`, not an error.
- Always clamp user-supplied intervals so a client can't hammer the Agent.

### 5.3 Add fields to an existing message

This is the easiest change and is fully backwards-compatible.

```proto
message WatchHostStatsResponse {
  double cpu_percent = 1;
  uint64 mem_used_bytes = 2;
  uint64 mem_total_bytes = 3;

  // added:
  uint64 host_uptime_seconds = 4;
  uint64 agent_uptime_seconds = 5;
}
```

After `buf generate`, your existing handler can leave them unset (they become
`0`), or you can populate them:

```go
stream.Send(&tinkerv1.WatchHostStatsResponse{
    CpuPercent:         pct[0],
    MemUsedBytes:       vm.Used,
    MemTotalBytes:      vm.Total,
    HostUptimeSeconds:  hostUp,
    AgentUptimeSeconds: a.uptimeSeconds(),
})
```

In proto3, unset scalar fields are zero, not `nil`. Message fields are pointers
(`*Foo`) and can be `nil`. There is no required/optional distinction unless
you use `optional`.

### 5.4 Expose something from `mc.Manager` safely

`Manager` owns all server state. The server struct is private:

```go
type server struct {
    mu       sync.Mutex
    running  bool
    stdin    io.WriteCloser
    cmd      *exec.Cmd
    history  []string
    watchers map[chan string]bool
}
```

To read something like the PID from `internal/api`, add an exported method in
`internal/mc`:

```go
// PID returns the OS process ID of a running server, or ErrNotRunning.
func (m *Manager) PID(id string) (int32, error) {
    info, err := m.Info(id)
    if err != nil {
        return 0, err // ErrBadID or ErrNotFound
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
```

Rules:

- Validate `id` through `m.Info(id)` or `m.get(id)` — it checks `validID` and
  prevents `../` escaping the server root.
- Lock `s.mu` only while reading `s.running`/`s.cmd`/`s.cmd.Process`.
- Do not lock `m.mu` or `s.mu` while walking disk or calling gopsutil.
- The process could exit between `Info` and the lock. Return `ErrNotRunning`
  in that case; callers should treat it as a normal race.

### 5.5 Call an OS/gopsutil function

Use the `WithContext` variants so disconnects and shutdown cancel work:

```go
import (
    "github.com/shirou/gopsutil/v4/disk"
    "github.com/shirou/gopsutil/v4/host"
    "github.com/shirou/gopsutil/v4/process"
)

up, err := host.UptimeWithContext(ctx)              // seconds since boot
usage, err := disk.UsageWithContext(ctx, dir)        // filesystem stats for dir
proc, err := process.NewProcessWithContext(ctx, pid)
memInfo, err := proc.MemoryInfoWithContext(ctx)      // memInfo.RSS, memInfo.VMS (bytes)
cpuPct, err := proc.PercentWithContext(ctx, window)  // CPU % (100 = one full core)
```

The context argument is often unused internally by gopsutil, but it still
allows the implementation to honour cancellation now or later.

Useful gopsutil fields:

| Function | Fields |
| --- | --- |
| `host.UptimeWithContext(ctx)` | returns `uint64` seconds |
| `host.BootTimeWithContext(ctx)` | returns `uint64` Unix seconds |
| `disk.UsageWithContext(ctx, path)` | `Total`, `Free`, `Used`, `UsedPercent` |
| `proc.PercentWithContext(ctx, window)` | `float64` CPU percent |
| `proc.MemoryInfoWithContext(ctx)` | `RSS`, `VMS`, `HWM`, `Swap` (all bytes) |
| `proc.CreateTimeWithContext(ctx)` | process start time in Unix milliseconds |

### 5.6 Convert an internal struct to protobuf

Keep OS/process code in `internal/mc`, and keep proto conversion in
`internal/api`. `server.go` already does this for `ServerInfo` and `ModInfo`:

```go
func toProtoServerStats(s mc.ServerStats) *tinkerv1.ServerStats {
    return &tinkerv1.ServerStats{
        ServerId:         s.ID,
        Running:          s.Running,
        CpuPercent:       s.CPUPercent,
        MemRssBytes:      s.MemRSSBytes,
        MemVmsBytes:      s.MemVMSBytes,
        MemLimitBytes:    s.MemLimitBytes,
        StorageUsedBytes: s.StorageBytes,
        DiskTotalBytes:   s.DiskTotalBytes,
        DiskFreeBytes:    s.DiskFreeBytes,
        DiskUsedPercent:  s.DiskUsedPercent,
    }
}
```

Why use a conversion function: if a proto field or internal field changes, you
only update one mapping instead of every handler.

### 5.7 Return errors properly

The API layer uses Connect error codes. Existing helper in
`internal/api/server.go`:

```go
func toConnect(err error) error {
    switch {
    case errors.Is(err, mc.ErrModNotFound), errors.Is(err, mc.ErrNotFound):
        return connect.NewError(connect.CodeNotFound, err.Error())
    // ...
    case errors.Is(err, mc.ErrAlreadyRunning), errors.Is(err, mc.ErrNotRunning), errors.Is(err, mc.ErrSourceRunning):
        return connect.NewError(connect.CodeFailedPrecondition, err.Error())
    default:
        return connect.NewError(connect.CodeInternal, err.Error())
    }
}
```

For `GetServerStats` / `WatchServerStats`:

- `ErrBadID` -> `InvalidArgument` (already mapped).
- `ErrNotFound` -> `NotFound` (already mapped).
- A stopped server is **not** an error for stats: return `running: false`
  with storage/disk data and zero CPU/memory.
- Use `toConnect(err)` for any error coming from `Manager`.

In `agent.go`, returning a raw `error` from an RPC handler becomes
`CodeInternal` on the wire. If you want a specific code, import
`connectrpc.com/connect/v2` and use `connect.NewError(connect.Code..., msg)`.

### 5.8 Add a whole new proto service

You usually do not need this. Prefer adding RPCs to `AgentService` or
`ServerService`. But if you want a separate service:

1. Create `proto/tinker/v1/stats.proto`:

   ```proto
   syntax = "proto3";
   package tinker.v1;

   service StatsService {
     rpc GetStats(GetStatsRequest) returns (GetStatsResponse);
   }

   message GetStatsRequest {}
   message GetStatsResponse {}
   ```

2. Run `buf lint && buf generate`.
   New files appear:
   `gen/tinker/v1/stats.pb.go` and
   `gen/tinker/v1/tinkerv1connect/stats.connect.go`.
3. Create `internal/api/stats.go`:

   ```go
   package api

   type Stats struct {
       tinkerv1connect.UnimplementedStatsServiceHandler
       Manager *mc.Manager
   }
   ```

4. Register it in `cmd/tinker-agent/main.go` next to the other services:

   ```go
   tinkerv1connect.RegisterStatsServiceHandler(server, &api.Stats{Manager: manager})
   ```

The token/CORS middleware wraps the whole mux, so new services automatically
get the same auth and CORS behavior.

---

## 6. Recipe pages

### 6.1 Host uptime

**Meaning:** how long the physical/virtual machine has been running since
boot. This comes from the OS, not from Tinker.

**Proto** (`proto/tinker/v1/agent.proto`):

```proto
message GetInfoResponse {
  string agent_version = 1;
  string hostname = 2;
  string os = 3;
  uint64 host_uptime_seconds = 4;
}

message WatchHostStatsResponse {
  double cpu_percent = 1;
  uint64 mem_used_bytes = 2;
  uint64 mem_total_bytes = 3;
  uint64 host_uptime_seconds = 4;
}
```

**Generate:** `buf lint && buf generate`.

**Handler** (`internal/api/agent.go`):

```go
import "github.com/shirou/gopsutil/v4/host"

func (a *Agent) GetInfo(ctx context.Context, req *tinkerv1.GetInfoRequest) (*tinkerv1.GetInfoResponse, error) {
    hostname, _ := os.Hostname()
    hostUp, _ := host.UptimeWithContext(ctx) // best effort; 0 if OS refuses

    return &tinkerv1.GetInfoResponse{
        AgentVersion:      Version,
        Hostname:          hostname,
        Os:                runtime.GOOS,
        HostUptimeSeconds: hostUp,
    }, nil
}
```

In `WatchHostStats`, also call `host.UptimeWithContext(ctx)` each loop and set
`HostUptimeSeconds` on the response. See recipe 6.4 for the assembled loop.

**Bonus fields if you want boot time:**

```proto
import "google/protobuf/timestamp.proto";

message GetInfoResponse {
  // ...
  google.protobuf.Timestamp host_boot_time = 5;
}
```

```go
bootUnix, _ := host.BootTimeWithContext(ctx)
boot := timestamppb.New(time.Unix(int64(bootUnix), 0))
```

Remember to import `google.golang.org/protobuf/types/known/timestamppb`;
`internal/mc/file_service.go` already uses it.

> **Note:** gopsutil's `host.UptimeWithContext` currently ignores the context
> argument internally, but call it the same way so the code stays consistent.

### 6.2 Agent uptime

**Meaning:** how long the Tinker Agent process has been running. This should
reset when the Agent service is restarted, even if the host was not rebooted.

**Approach:** store the start time on `Agent`. Do not use a package `init()`
or a global if you can avoid it, because tests and restarts are easier with
explicit state.

**Proto** (`proto/tinker/v1/agent.proto`):

```proto
message GetInfoResponse {
  string agent_version = 1;
  string hostname = 2;
  string os = 3;
  uint64 host_uptime_seconds = 4;
  uint64 agent_uptime_seconds = 5;
}

message WatchHostStatsResponse {
  // ... existing fields ...
  uint64 agent_uptime_seconds = 5;
}
```

**Generate:** `buf lint && buf generate`.

**Go struct** (`internal/api/agent.go`):

```go
import "time"

type Agent struct {
    tinkerv1connect.UnimplementedAgentServiceHandler
    DataDir   string    // folder for disk usage (see recipe 6.3)
    StartedAt time.Time // when this Agent process started
}

func NewAgent(dataDir string) *Agent {
    return &Agent{
        DataDir:   dataDir,
        StartedAt: time.Now(),
    }
}

// uptimeSeconds is safe even if someone constructs &Agent{} directly:
// a zero time would otherwise produce a huge number.
func (a *Agent) uptimeSeconds() uint64 {
    if a.StartedAt.IsZero() {
        return 0
    }
    elapsed := time.Since(a.StartedAt)
    if elapsed < 0 { // clock adjustment safety
        return 0
    }
    return uint64(elapsed / time.Second)
}
```

**Handler** (`internal/api/agent.go`):

```go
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
```

**Wiring change** (`cmd/tinker-agent/main.go`):

Replace:

```go
tinkerv1connect.RegisterAgentServiceHandler(server, &api.Agent{})
```

with:

```go
agent := api.NewAgent(root)
tinkerv1connect.RegisterAgentServiceHandler(server, agent)
```

`root` is already computed a few lines above in `run` as
`env("TINKER_DATA_DIR", filepath.Join(home, "tinker", "servers"))`.

**Why constructor instead of `time.Now()` in a global?** If you run tests or
restart components, `NewAgent` makes the start time explicit and easy to
control.

> **Alternative:** You could compute Agent uptime from the OS process start
> time: `process.NewProcessWithContext(ctx, int32(os.Getpid()))` then
> `proc.CreateTimeWithContext(ctx)`. That survives even if `StartedAt` is not
> wired, but `NewAgent` is simpler and avoids an extra OS call per request.

### 6.3 Host storage (filesystem capacity)

There are **two different meanings of "storage"**. Decide which one you need:

1. **Filesystem capacity** — how full is the disk that stores the servers?
   Use `disk.UsageWithContext(ctx, path)`.
2. **Folder footprint** — how many bytes do the files owned by a specific
   Minecraft server take? Use `filepath.WalkDir` (recipe 6.6).

For a host dashboard, you usually want meaning #1. Use the Agent's server data
folder as the path (`root`), not hardcoded `/`, because the servers might live
on a dedicated mount point or drive.

**Proto** (`proto/tinker/v1/agent.proto`):

```proto
message WatchHostStatsResponse {
  double cpu_percent = 1;
  uint64 mem_used_bytes = 2;
  uint64 mem_total_bytes = 3;

  uint64 host_uptime_seconds = 4;
  uint64 agent_uptime_seconds = 5;

  uint64 disk_total_bytes = 6;
  uint64 disk_used_bytes = 7;
  uint64 disk_free_bytes = 8;
  double disk_used_percent = 9;
  string disk_path = 10;
}
```

**Generate:** `buf lint && buf generate`.

**Handler helper** (`internal/api/agent.go`):

```go
import (
    "os"

    "github.com/shirou/gopsutil/v4/disk"
)

func (a *Agent) diskPath() string {
    if a.DataDir != "" {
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
```

Then in `WatchHostStats`:

```go
diskPath := a.diskPath()

var diskTotal, diskUsed, diskFree uint64
var diskUsedPct float64
if du, err := disk.UsageWithContext(ctx, diskPath); err == nil {
    diskTotal = du.Total
    diskUsed = du.Used
    diskFree = du.Free
    diskUsedPct = du.UsedPercent
}
```

`disk.UsageStat.UsedPercent` is already `0..100`. `du.Used` may differ from
`Total - Free` by a small amount depending on the OS/reserved blocks; trust
the fields gopsutil returns.

**Degrade gracefully:** if the disk query fails (for example the path was
unmounted), returning zero disk values keeps the CPU/memory stream alive. If
you prefer to fail the whole stream, return the error instead.

If you want all mounted disks, see recipe 6.8.

### 6.4 Assemble all host/agent stats into `WatchHostStats`

This combines recipes 6.1, 6.2 and 6.3 into a complete
`internal/api/agent.go`.

**Proto** (`proto/tinker/v1/agent.proto`):

```proto
syntax = "proto3";
package tinker.v1;

service AgentService {
  rpc GetInfo(GetInfoRequest) returns (GetInfoResponse);
  rpc WatchHostStats(WatchHostStatsRequest) returns (stream WatchHostStatsResponse);
}

message GetInfoRequest {}
message GetInfoResponse {
  string agent_version = 1;
  string hostname = 2;
  string os = 3;
  uint64 host_uptime_seconds = 4;
  uint64 agent_uptime_seconds = 5;
}

message WatchHostStatsRequest {}
message WatchHostStatsResponse {
  double cpu_percent = 1;
  uint64 mem_used_bytes = 2;
  uint64 mem_total_bytes = 3;
  uint64 host_uptime_seconds = 4;
  uint64 agent_uptime_seconds = 5;
  uint64 disk_total_bytes = 6;
  uint64 disk_used_bytes = 7;
  uint64 disk_free_bytes = 8;
  double disk_used_percent = 9;
  string disk_path = 10;
}
```

**Run:** `buf lint && buf generate`.

**Complete handler** (`internal/api/agent.go`):

```go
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
    DataDir   string
    StartedAt time.Time
}

func NewAgent(dataDir string) *Agent {
    return &Agent{DataDir: dataDir, StartedAt: time.Now()}
}

func (a *Agent) uptimeSeconds() uint64 {
    if a.StartedAt.IsZero() {
        return 0
    }
    elapsed := time.Since(a.StartedAt)
    if elapsed < 0 {
        return 0
    }
    return uint64(elapsed / time.Second)
}

func (a *Agent) diskPath() string {
    if a.DataDir != "" {
        return a.DataDir
    }
    if home, err := os.UserHomeDir(); err == nil {
        return home
    }
    return "."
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
    diskPath := a.diskPath()

    for {
        pct, err := cpu.PercentWithContext(ctx, time.Second, false)
        if err != nil {
            if ctx.Err() != nil {
                return nil
            }
            return err
        }
        vm, err := mem.VirtualMemoryWithContext(ctx)
        if err != nil {
            if ctx.Err() != nil {
                return nil
            }
            return err
        }

        hostUp, _ := host.UptimeWithContext(ctx)

        var diskTotal, diskUsed, diskFree uint64
        var diskUsedPct float64
        if du, err := disk.UsageWithContext(ctx, diskPath); err == nil {
            diskTotal = du.Total
            diskUsed = du.Used
            diskFree = du.Free
            diskUsedPct = du.UsedPercent
        }

        cpuPct := 0.0
        if len(pct) > 0 {
            cpuPct = pct[0]
        }

        resp := &tinkerv1.WatchHostStatsResponse{
            CpuPercent:         cpuPct,
            MemUsedBytes:       vm.Used,
            MemTotalBytes:      vm.Total,
            HostUptimeSeconds:  hostUp,
            AgentUptimeSeconds: a.uptimeSeconds(),
            DiskTotalBytes:     diskTotal,
            DiskUsedBytes:      diskUsed,
            DiskFreeBytes:      diskFree,
            DiskUsedPercent:    diskUsedPct,
            DiskPath:           diskPath,
        }
        if err := stream.Send(resp); err != nil {
            return err
        }
    }
}
```

**Main wiring** (`cmd/tinker-agent/main.go`):

```go
agent := api.NewAgent(root)
tinkerv1connect.RegisterAgentServiceHandler(server, agent)
```

**Notes:**

- `cpu.PercentWithContext(ctx, time.Second, false)` blocks for one second
  and returns a slice with one overall CPU percentage. That one-second wait
  is what controls the stream rate (one update per second).
- Reading `disk.Usage` once per second is usually cheap, but on some Windows
  or network filesystems it can be slower. If you need to reduce load, only
  refresh disk usage every 10-30 seconds and reuse the last value in between.
- If you want a one-shot snapshot (no stream), add
  `rpc GetHostStats(GetHostStatsRequest) returns (GetHostStatsResponse);` and
  call the same metric code once. Keep the streams and unary responses
  separate messages because of `buf lint` uniqueness rules.

### 6.5 Per-server CPU and memory

**Meaning:** how much CPU and RAM the specific Java process for one Minecraft
server is using, not the whole machine.

The Manager starts Java with `exec.Command` and stores it in `s.cmd`. The PID
is available through `s.cmd.Process.Pid`. We need a safe exported Manager
method to get it (from recipe 5.4).

**Proto** (`proto/tinker/v1/server.proto`):

```proto
service ServerService {
  // ... existing rpcs ...
  rpc GetServerStats(GetServerStatsRequest) returns (GetServerStatsResponse);
}

message ServerStats {
  string server_id = 1;
  bool running = 2;
  double cpu_percent = 3;
  uint64 mem_rss_bytes = 4;
  uint64 mem_vms_bytes = 5;
  uint64 mem_limit_bytes = 6;
}

message GetServerStatsRequest {
  string server_id = 1;
}
message GetServerStatsResponse {
  ServerStats stats = 1;
}
```

**Generate:** `buf lint && buf generate`.

**New file** `internal/mc/stats.go`:

```go
package mc

import (
    "context"
    "time"

    "github.com/shirou/gopsutil/v4/process"
)

type ServerStats struct {
    ID            string
    Running       bool
    CPUPercent    float64
    MemRSSBytes   uint64
    MemVMSBytes   uint64
    MemLimitBytes uint64
}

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

    out := ServerStats{
        ID:            id,
        Running:       info.Running,
        MemLimitBytes: uint64(info.MemoryMB) * 1024 * 1024,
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
```

**Handler** (`internal/api/server.go`):

```go
func (s *Servers) GetServerStats(ctx context.Context, req *tinkerv1.GetServerStatsRequest) (*tinkerv1.GetServerStatsResponse, error) {
    stats, err := s.Manager.Stats(ctx, req.ServerId, 500*time.Millisecond)
    if err != nil {
        return nil, toConnect(err)
    }
    return &tinkerv1.GetServerStatsResponse{Stats: toProtoServerStats(stats)}, nil
}
```

**Important gopsutil CPU gotcha:**

- `proc.PercentWithContext(ctx, 0)` on a **brand-new** `Process` object returns
  `0` the first time. It needs a previous sample to compare against. A second
  call on the **same** `*process.Process` gives the percentage since the last
  call.
- Passing a positive window (`500ms`, `2s`, ...) makes gopsutil take a sample,
  wait the window, take another sample, and return the delta. That is why this
  recipe blocks for `cpuWindow` when the server is running.
- CPU percent is per-core: `100` means one full core. Java using 2 full cores
  on a 4-core machine shows about `200`. Divide by `runtime.NumCPU()` if you
  want 0-100 normalised.
- `MemRSSBytes` is resident physical RAM actually in use (most useful).
  `MemVMSBytes` is virtual address space (often much larger, especially for
  Java). `MemLimitBytes` is the configured Java max heap (`memory_mb` from
  `tinker.json`), not the actual current usage.
- The process can exit between any calls. Returning `Running: false`/zeros is
  safer than returning an RPC error for this race.

**If a server spawns child processes** (some Java launchers do), you can add
their stats too with `proc.ChildrenWithContext(ctx)`. Do not count the parent
twice; sum RSS and CPU percentages from each process. Most setups here start
`java` directly, so the single-process version is enough.

### 6.6 Per-server storage (server folder size)

**Meaning:** how many bytes the files inside `<TINKER_DATA_DIR>/<server_id>`
occupy (worlds, region files, logs, jars, mods, etc.). This is different from
free disk space: the disk may have 50 GB free while this server uses 3 GB, or
the disk may be almost full even if this server is tiny.

Add to `internal/mc/stats.go`:

```go
import (
    "io/fs"
    "path/filepath"
)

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
```

Then extend `ServerStats` and `Stats`:

```go
type ServerStats struct {
    // ... existing fields ...
    StorageBytes    uint64 // size of this server's folder
    DiskTotalBytes  uint64 // filesystem that holds the folder
    DiskFreeBytes   uint64
    DiskUsedPercent float64
}
```

```go
import "github.com/shirou/gopsutil/v4/disk"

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
    if size, err := dirSize(ctx, dir); err == nil {
        out.StorageBytes = size
    }

    // ... rest of running/CPU/memory code from 6.5 ...
}
```

**Performance warning:** walking a large Minecraft world can take tens or
hundreds of milliseconds. Do not run `dirSize` every 2 seconds in a live
stream for a big server. Options:

- Only return folder size from the unary `GetServerStats` RPC and omit it from
  the stream.
- Cache it in a map / variable and refresh every 30-60 seconds.
- Measure it in its own RPC so the UI can show a "calculating..." state.

**Accounting notes:**

- `WalkDir` does not follow directory symlinks, so it will not escape the
  server folder (good). Symlink file sizes themselves are counted as their
  target path length, not target contents.
- Hard links are counted once per link (over-counting duplicates).
- `info.Size()` is apparent file size, not allocated disk blocks (sparse files
  may use less actual disk space).
- The `ctx.Err()` check lets a client disconnect abort a long walk.
- Skipping `walkErr` makes stats resilient to a single permission-denied
  cache folder; log it if you want visibility.

### 6.7 Assemble per-server stats: unary + streaming RPC

This combines 6.5 and 6.6 into a complete, copy-pasteable example.

**Proto** (`proto/tinker/v1/server.proto`). Add to the existing
`service ServerService`:

```proto
  // --- stats ---
  rpc GetServerStats(GetServerStatsRequest) returns (GetServerStatsResponse);
  rpc WatchServerStats(WatchServerStatsRequest) returns (stream WatchServerStatsResponse);
```

Add these messages at the end of `server.proto`:

```proto
message ServerStats {
  string server_id = 1;
  bool running = 2;
  double cpu_percent = 3;

  uint64 mem_rss_bytes = 4;   // resident RAM actually used
  uint64 mem_vms_bytes = 5;   // virtual memory
  uint64 mem_limit_bytes = 6; // configured -Xmx

  uint64 storage_used_bytes = 7; // size of this server's folder
  uint64 disk_total_bytes = 8;   // filesystem holding the server folder
  uint64 disk_free_bytes = 9;
  double disk_used_percent = 10;
}

message GetServerStatsRequest {
  string server_id = 1;
}
message GetServerStatsResponse {
  ServerStats stats = 1;
}

message WatchServerStatsRequest {
  string server_id = 1;
  uint32 interval_ms = 2; // 0 = 2000ms, clamped 500ms..30000ms
}
message WatchServerStatsResponse {
  ServerStats stats = 1;
}
```

**Generate:** `buf lint && buf generate`.

**Complete `internal/mc/stats.go`:**

```go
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

// PID returns the OS process ID of a running server, or ErrNotRunning.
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

// Stats returns a snapshot for one server. When the server is running and
// cpuWindow > 0, it blocks for roughly cpuWindow while sampling CPU.
func (m *Manager) Stats(ctx context.Context, id string, cpuWindow time.Duration) (ServerStats, error) {
    info, err := m.Info(id)
    if err != nil {
        return ServerStats{}, err
    }

    dir := filepath.Join(m.Root, id) // id already validated by m.Info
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
    if size, err := dirSize(ctx, dir); err == nil {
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
        return out, nil // exited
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

func dirSize(ctx context.Context, root string) (uint64, error) {
    var total uint64
    err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
        if walkErr != nil {
            return nil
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
```

**Handlers** (`internal/api/server.go`). Add `"time"` to imports and add:

```go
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

func toProtoServerStats(s mc.ServerStats) *tinkerv1.ServerStats {
    return &tinkerv1.ServerStats{
        ServerId:         s.ID,
        Running:          s.Running,
        CpuPercent:       s.CPUPercent,
        MemRssBytes:      s.MemRSSBytes,
        MemVmsBytes:      s.MemVMSBytes,
        MemLimitBytes:    s.MemLimitBytes,
        StorageUsedBytes: s.StorageBytes,
        DiskTotalBytes:   s.DiskTotalBytes,
        DiskFreeBytes:    s.DiskFreeBytes,
        DiskUsedPercent:  s.DiskUsedPercent,
    }
}
```

No change in `main.go` is needed because `ServerService` is already
registered with the `Manager`.

**Behavior summary:**

- Unknown/invalid `server_id` -> Connect `NotFound` / `InvalidArgument`.
- Valid stopped server -> successful response with `running: false`, storage
  size, disk capacity, and zero CPU/memory.
- Running server -> response includes CPU over the sampling window and
  current RSS/VMS.
- Client disconnects -> handler exits cleanly.
- `WatchServerStats` updates every `interval_ms` (default 2s). Because
  `proc.PercentWithContext` waits the interval to sample CPU, the loop
  naturally paces itself while the server is running.

### 6.8 Optional: all host disks/partitions

If you want a list instead of one root filesystem:

**Proto** (`proto/tinker/v1/agent.proto`):

```proto
message DiskUsage {
  string mountpoint = 1;
  string device = 2;
  string fs_type = 3;
  uint64 total_bytes = 4;
  uint64 used_bytes = 5;
  uint64 free_bytes = 6;
  double used_percent = 7;
}

message WatchHostStatsResponse {
  // ... existing fields ...
  repeated DiskUsage disks = 11;
}
```

**Generate:** `buf lint && buf generate`.

**Handler** (`internal/api/agent.go`):

```go
import "github.com/shirou/gopsutil/v4/disk"

parts, err := disk.PartitionsWithContext(ctx, false)
if err == nil {
    seen := make(map[string]bool)
    for _, p := range parts {
        if seen[p.Mountpoint] {
            continue
        }
        seen[p.Mountpoint] = true

        du, err := disk.UsageWithContext(ctx, p.Mountpoint)
        if err != nil {
            continue
        }
        resp.Disks = append(resp.Disks, &tinkerv1.DiskUsage{
            Mountpoint:  p.Mountpoint,
            Device:      p.Device,
            FsType:      p.Fstype,
            TotalBytes:  du.Total,
            UsedBytes:   du.Used,
            FreeBytes:   du.Free,
            UsedPercent: du.UsedPercent,
        })
    }
}
```

Notes:

- `PartitionsWithContext(ctx, false)` returns physical partitions; `true`
  includes pseudo filesystems and container overlays. You may still get
  duplicate or container mounts on Linux/macOS, hence the `seen` map.
- `FsType` is the generated Go name for `fs_type`.
- Generating a second message named `DiskUsage` is fine; remember `buf lint`
  requires unique messages per RPC only for request/response types, not
  arbitrary nested messages.

---

## 7. Mix-and-match worksheet

Pick the rows you need and follow the listed pages in order.

| I want to show... | Proto file | Core recipe | Handler recipe |
| --- | --- | --- | --- |
| Host uptime in `GetInfo` | `agent.proto` | 6.1 | 6.1 |
| Agent uptime in `GetInfo` | `agent.proto` | 6.2 | 6.2 |
| Host CPU/RAM/uptime/disk stream | `agent.proto` | 6.1-6.4 | 6.4 |
| Host storage only | `agent.proto` | 6.3 | 6.3 |
| All mounted disks | `agent.proto` | 6.8 | 6.8 |
| Per-server CPU/RAM one-shot | `server.proto` | 6.5 | 6.7 |
| Per-server CPU/RAM live stream | `server.proto` | 6.5 | 6.7 |
| Per-server folder size one-shot | `server.proto` | 6.6 | 6.7 |
| Per-server folder size in stream | `server.proto` | 6.6 | 6.7 (add caching note) |
| A brand-new service (not recommended unless needed) | new `.proto` | 5.8 | 5.8 |

### Combining `AgentService` and `ServerService`

A common final dashboard wants:

1. `AgentService.GetInfo` -> connection status, version, host uptime, agent
   uptime.
2. `AgentService.WatchHostStats` -> live host CPU/RAM/disk/uptime stream.
3. `ServerService.ListServers` -> server list.
4. `ServerService.WatchServerStats` -> live CPU/RAM/storage for the selected
   server.

Each part is independent. You can implement only #2 and #4 first, leave the
other RPCs alone, and add them later without breaking Dash.

---

## 8. Testing and smoke tests

### Compile and lint

```bash
buf lint
buf generate
go vet ./...
go test ./...
go build ./...
```

`gofmt` your edited Go files (`gofmt -w internal/api/agent.go ...`) or run
`go fmt ./...`.

### Unit test example for folder size

Create `internal/mc/stats_test.go`:

```go
package mc

import (
    "context"
    "os"
    "path/filepath"
    "testing"
)

func TestDirSize(t *testing.T) {
    dir := t.TempDir()
    if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o600); err != nil {
        t.Fatal(err)
    }
    if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
        t.Fatal(err)
    }
    if err := os.WriteFile(filepath.Join(dir, "sub", "b.txt"), []byte("world!"), 0o600); err != nil {
        t.Fatal(err)
    }

    got, err := dirSize(context.Background(), dir)
    if err != nil {
        t.Fatal(err)
    }
    if got != 11 { // len("hello") + len("world!")
        t.Fatalf("dirSize = %d, want 11", got)
    }
}
```

### Curl smoke tests

Start the Agent (default listens on `:7122`):

```bash
TINKER_TOKEN=dev ./tinker-agent
```

In another terminal, call a unary RPC using the Connect JSON protocol:

```bash
curl -s http://localhost:7122/tinker.v1.AgentService/GetInfo \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -H "Authorization: Bearer dev" \
  -d '{}'

curl -s http://localhost:7122/tinker.v1.ServerService/GetServerStats \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -H "Authorization: Bearer dev" \
  -d '{"serverId":"survival"}'
```

If `TINKER_TOKEN` is unset, omit the `Authorization` header.

**Proto JSON gotcha:** in JSON, 64-bit integer fields (`uint64`) are encoded as
decimal **strings** (for example `"memRssBytes":"123456789"`), because
JavaScript numbers cannot safely represent all 64-bit integers. That is normal
protobuf JSON behavior, not a bug in your Go code. Binary protobuf clients
handled by the generated Connect client keep the real integer types.

Server-streaming RPCs (`WatchHostStats`, `WatchServerStats`) are easier to
test with the generated Go/TS client or Dash than with `curl`, because Connect
streams use length-prefixed envelopes.

---

## 9. Reference tables and common mistakes

### Connect error codes used in this repo

| Go error | Connect code | HTTP-ish meaning |
| --- | --- | --- |
| `mc.ErrBadID`, `ErrBadName`, `ErrBadMemory`, ... | `InvalidArgument` | Client sent bad input |
| `mc.ErrNotFound`, `ErrModNotFound`, `ErrNoJar` | `NotFound` | Resource does not exist |
| `mc.ErrAlreadyRunning`, `ErrNotRunning`, `ErrSourceRunning` | `FailedPrecondition` | Wrong state |
| `mc.ErrNoAccess` | `PermissionDenied` | File permissions |
| `mc.ErrModAlreadyAdded` | `AlreadyExists` | Duplicate |
| anything unmapped | `Internal` | Server bug/IO failure |

### Proto field -> Go name cheat sheet

- `snake_case` -> `PascalCase`
- Acronyms are words: `cpu` -> `Cpu`, `mem` -> `Mem`, `id` -> `Id`, `os` -> `Os`, `rss` -> `Rss`, `vms` -> `Vms`, `fs` -> `Fs`
- `repeated Foo` -> `[]*Foo` (for message types) or `[]T` (for scalars)
- `Foo foo = 1;` -> `Foo *Foo`
- `google.protobuf.Timestamp` -> `*timestamppb.Timestamp`

### Common mistakes checklist

- [ ] **Edited `gen/` by hand.** Do not. Edit `.proto` and run
      `buf lint && buf generate`.
- [ ] **Forgot to run `buf generate` after editing proto.** You will get
      "field not found" errors or your new RPC won't be registered.
- [ ] **Reused/changed a proto field number.** Old clients decode wrong data.
      Always use a new number for new fields.
- [ ] **Wrong Go field casing.** `CpuPercent`, not `CPUPercent`; `ServerId`,
      not `ServerID`; `Os`, not `OS`.
- [ ] **Used `buf lint`-invalid RPC/message names.** Request must be
      `<RpcName>Request`, response `<RpcName>Response`, unique per RPC.
      Enum values must be prefixed and have a `_UNSPECIFIED = 0`.
- [ ] **Forgot `context` cancellation in a stream.** Check `ctx.Err()` and
      `<-ctx.Done()`; return `nil` on normal disconnect.
- [ ] **Held a mutex during slow work.** Never hold `s.mu`/`m.mu` while walking
      a folder, sleeping for CPU samples, or reading disk usage.
- [ ] **New `process.Process` every tick with `PercentWithContext(ctx, 0)`.**
      The first sample on a fresh object is always 0. Use a positive window or
      reuse the same process object.
- [ ] **Expected CPU percent to be 0..100 for a multi-core Java process.** It
      can exceed 100; 100 means one full core.
- [ ] **Used a zero `time.Time` for Agent uptime.** `time.Since(time.Time{})`
      is huge. Use `api.NewAgent(root)` and guard `IsZero()`.
- [ ] **Hardcoded `/` for disk path or folder paths.** Use the configured
      `root`/`DataDir` and `filepath.Join`.
- [ ] **Confused filesystem free space with server folder size.** Use
      `disk.UsageWithContext` for capacity and `filepath.WalkDir` for folder
      footprint.
- [ ] **Walked a huge world folder every 2 seconds in a stream.** Cache or
      move folder-size calculation to an on-demand RPC.
- [ ] **Trusted a client-supplied path.** Stats RPCs take `server_id`; validate
      it through `Manager.Info`/`m.get`, which checks `validID`.
- [ ] **Returned an error for a stopped server.** Return a successful snapshot
      with `running: false` and zero CPU/RAM; still include storage info.
- [ ] **Assumed `cpu.PercentWithContext` always returns a non-empty slice.**
      Check `len(pct) > 0`.
- [ ] **Forgot the Agent `DataDir` wiring.** Without `NewAgent(root)`,
      `DataDir` is empty and disk usage falls back to the user's home folder.
