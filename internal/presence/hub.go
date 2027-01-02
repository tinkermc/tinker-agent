// Package presence keeps ephemeral live-cursor state in memory and fans it
// out to every watcher of the same Minecraft server on this Agent.
package presence

import (
	"sort"
	"sync"
)

// Cursor is one participant's last known pointer position on a server.
type Cursor struct {
	Key         string // internal owner + client id; never sent to clients
	ClientID    string
	Username    string
	Color       string
	Master      bool
	ServerID    string
	X, Y        float64
	Activity    string
	Page        string
	Image       string
	UpdatedAtMS uint64
}

type watcher struct {
	key string
	ch  chan struct{}
}

type room struct {
	watchers map[*watcher]struct{}
	cursors  map[string]Cursor // key = owner + ":" + client id
}

// Hub tracks live cursors per server id.
type Hub struct {
	mu    sync.Mutex
	rooms map[string]*room
}

func NewHub() *Hub {
	return &Hub{rooms: map[string]*room{}}
}

// Join registers a watcher for a server and returns:
//   - a coalescing signal channel that fires when the room or settings change
//   - a leave function that removes this watcher and its cursor when the last
//     tab for that participant disconnects
//   - the initial snapshot (excluding the caller's own cursor)
func (h *Hub) Join(serverID, key string) (<-chan struct{}, func(), []Cursor) {
	h.mu.Lock()
	defer h.mu.Unlock()
	rm := h.rooms[serverID]
	if rm == nil {
		rm = &room{watchers: map[*watcher]struct{}{}, cursors: map[string]Cursor{}}
		h.rooms[serverID] = rm
	}
	w := &watcher{key: key, ch: make(chan struct{}, 1)}
	rm.watchers[w] = struct{}{}
	initial := snapshotLocked(rm, key)
	leave := func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		current := h.rooms[serverID]
		if current == nil {
			return
		}
		if _, ok := current.watchers[w]; !ok {
			return
		}
		delete(current.watchers, w)
		stillWatched := false
		for other := range current.watchers {
			if other.key == key {
				stillWatched = true
				break
			}
		}
		if !stillWatched {
			if _, had := current.cursors[key]; had {
				delete(current.cursors, key)
				broadcastLocked(current)
			}
		}
		if len(current.watchers) == 0 && len(current.cursors) == 0 {
			delete(h.rooms, serverID)
		}
	}
	return w.ch, leave, initial
}

// Update records a cursor for a participant that has an active watch stream
// on serverID. It returns false if no such watcher exists (for example the
// client switched servers between two pointer updates).
func (h *Hub) Update(c Cursor) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	rm := h.rooms[c.ServerID]
	if rm == nil {
		return false
	}
	hasWatcher := false
	for w := range rm.watchers {
		if w.key == c.Key {
			hasWatcher = true
			break
		}
	}
	if !hasWatcher {
		return false
	}
	rm.cursors[c.Key] = c
	broadcastLocked(rm)
	return true
}

// Snapshot returns the current cursors on a server, excluding one key.
func (h *Hub) Snapshot(serverID, excludeKey string) []Cursor {
	h.mu.Lock()
	defer h.mu.Unlock()
	rm := h.rooms[serverID]
	if rm == nil {
		return nil
	}
	return snapshotLocked(rm, excludeKey)
}

// NotifyAll wakes every watcher. Used when the Agent's live-cursor setting
// changes so streams immediately send an enabled/disabled update.
func (h *Hub) NotifyAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, rm := range h.rooms {
		broadcastLocked(rm)
	}
}

func broadcastLocked(room *room) {
	for w := range room.watchers {
		select {
		case w.ch <- struct{}{}:
		default: // already has an unread notification; it will read fresh state
		}
	}
}

func snapshotLocked(room *room, excludeKey string) []Cursor {
	out := make([]Cursor, 0, len(room.cursors))
	for key, c := range room.cursors {
		if key == excludeKey {
			continue
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ClientID == out[j].ClientID {
			return out[i].Key < out[j].Key
		}
		return out[i].ClientID < out[j].ClientID
	})
	return out
}
