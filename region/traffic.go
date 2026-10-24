package region

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Traffic counts bytes forwarded since the process started. The counters are
// monotonic, so a caller derives a rate from two samples rather than the kernel
// keeping a sliding window.
type Traffic struct {
	Up   atomic.Int64
	Down atomic.Int64
}

// Connection is one forwarded stream as the controller reports it. Ended is zero
// while the stream is still open.
type Connection struct {
	ID          uint64    `json:"id"`
	Region      string    `json:"region"`
	Node        string    `json:"node"`
	Destination string    `json:"destination"`
	Started     time.Time `json:"started"`
	Ended       time.Time `json:"ended,omitempty"`
}

// connectionLogSize bounds the connection log. The ring is fixed so recording a
// connection never grows the heap, and 256 entries cover what a console shows
// without keeping every closed stream alive for the process lifetime.
const connectionLogSize = 256

// connectionLog is a fixed ring of the most recent connections. Writes are O(1)
// and do not allocate; a snapshot copies only the slots that have been used.
type connectionLog struct {
	mu      sync.Mutex
	entries [connectionLogSize]Connection
	next    int
	id      uint64
}

func (l *connectionLog) start(region, node, destination string) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	slot := l.next
	l.next = (l.next + 1) % connectionLogSize
	l.id++
	l.entries[slot] = Connection{
		ID:          l.id,
		Region:      region,
		Node:        node,
		Destination: destination,
		Started:     time.Now(),
	}
	return slot
}

func (l *connectionLog) finish(slot int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if slot >= 0 && slot < connectionLogSize {
		l.entries[slot].Ended = time.Now()
	}
}

func (l *connectionLog) snapshot() []Connection {
	l.mu.Lock()
	defer l.mu.Unlock()

	out := make([]Connection, 0, connectionLogSize)
	for _, entry := range l.entries {
		if entry.ID == 0 {
			continue
		}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

// Traffic reports the byte counters.
func (m *Manager) Traffic() *Traffic { return &m.traffic }

// BeginConnection records a forwarded stream and returns the slot that Finish
// must be given. The slot is an index, not a handle, so it costs no allocation
// on the hot path.
func (m *Manager) BeginConnection(region, node, destination string) int {
	return m.connections.start(region, node, destination)
}

// FinishConnection marks a recorded stream closed.
func (m *Manager) FinishConnection(slot int) {
	m.connections.finish(slot)
}

// Connections returns the retained connection log, newest first.
func (m *Manager) Connections() []Connection {
	return m.connections.snapshot()
}
