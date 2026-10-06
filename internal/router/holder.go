package router

import "sync"

// Holder makes a routing table swappable while it is in use.
//
// The data plane reads the table per connection and the panel reads it per
// request, while a configuration change replaces it. A holder keeps that
// replacement atomic and keeps the readers lock-free in the common case: they
// take a read lock for the duration of a pointer read, not for the life of a
// connection. A connection that resolved a route before a change keeps serving
// it, which is the intended behaviour — an edit must not cut players off.
type Holder struct {
	mu    sync.RWMutex
	table *Table
}

// NewHolder wraps a table.
func NewHolder(t *Table) *Holder { return &Holder{table: t} }

// Get returns the current table.
func (h *Holder) Get() *Table {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.table
}

// Set replaces the table.
func (h *Holder) Set(t *Table) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.table = t
}
