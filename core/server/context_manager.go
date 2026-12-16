package server

import (
	"context"
	"sync"
)

// Older clients can share a context ID across several concurrent calls.
type contextEntry struct {
	parent context.Context
	cancel context.CancelFunc
	refs   int
}

type contextManager struct {
	mu     sync.Mutex
	ctxSet map[uint64]*contextEntry
}

func newContextManager() *contextManager {
	return &contextManager{ctxSet: make(map[uint64]*contextEntry)}
}

// Acquire returns a child scoped to one call. A nil map means the connection
// has closed, including when Close races with dispatch.
func (cm *contextManager) Acquire(id uint64) (context.Context, context.CancelFunc, error) {
	cm.mu.Lock()
	if cm.ctxSet == nil {
		cm.mu.Unlock()
		return nil, nil, context.Canceled
	}
	entry := cm.ctxSet[id]
	if entry == nil {
		parent, cancel := context.WithCancel(context.Background())
		entry = &contextEntry{parent: parent, cancel: cancel}
		cm.ctxSet[id] = entry
	}
	entry.refs++
	cm.mu.Unlock()

	child, cancelChild := context.WithCancel(entry.parent)
	var once sync.Once
	return child, func() {
		once.Do(func() {
			cancelChild()
			cm.mu.Lock()
			// Cancel may already have detached this group and the ID may be reused.
			if cm.ctxSet[id] != entry {
				cm.mu.Unlock()
				return
			}
			entry.refs--
			last := entry.refs == 0
			if last {
				delete(cm.ctxSet, id)
			}
			cm.mu.Unlock()
			if last {
				entry.cancel()
			}
		})
	}, nil
}

// Cancel is idempotent. A delayed cancellation can race with the last reply.
func (cm *contextManager) Cancel(id uint64) {
	cm.mu.Lock()
	entry := cm.ctxSet[id]
	delete(cm.ctxSet, id)
	cm.mu.Unlock()
	if entry != nil {
		entry.cancel()
	}
}

func (cm *contextManager) Close() {
	cm.mu.Lock()
	entries := cm.ctxSet
	cm.ctxSet = nil
	cm.mu.Unlock()
	for _, entry := range entries {
		entry.cancel()
	}
}
