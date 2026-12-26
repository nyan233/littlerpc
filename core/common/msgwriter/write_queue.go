package msgwriter

import (
	"sync"
	"sync/atomic"

	"github.com/nyan233/littlerpc/core/protocol/message/mux"
)

// WriteQueue belongs to one physical connection. It is shared by per-call
// writers. Its zero value is ready for use. No worker goroutine is required.
type WriteQueue struct {
	muxUsed atomic.Bool
	mu      sync.Mutex
	busy    bool
	small   writeLine
	bulk    writeLine
}

type writeLine struct {
	head, tail *writeWaiter
}

type writeWaiter struct {
	next  *writeWaiter
	ready chan struct{}
}

var writeWaiters = sync.Pool{New: func() any {
	return &writeWaiter{ready: make(chan struct{}, 1)}
}}

// acquire returns true after waiting for another writer. Only a contended
// write needs a waiter. The current owner hands off directly to its successor.
func (q *WriteQueue) acquire(small bool) bool {
	q.mu.Lock()
	if !q.busy {
		q.busy = true
		q.mu.Unlock()
		return false
	}
	line := &q.bulk
	if small {
		line = &q.small
	}
	w := writeWaiters.Get().(*writeWaiter)
	if line.tail == nil {
		line.head = w
	} else {
		line.tail.next = w
	}
	line.tail = w
	q.mu.Unlock()

	<-w.ready
	writeWaiters.Put(w)
	return true
}

// Both classes are FIFO. Alternate when both have work, so a short message
// can pass a backlog of large ones and continuous short traffic cannot starve
// a fragmented message. The mutex is never held across I/O or callbacks.
func (q *WriteQueue) release(small bool) {
	q.mu.Lock()
	first, second := &q.small, &q.bulk
	if small {
		first, second = second, first
	}
	if first.head == nil {
		first = second
	}
	w := first.head
	if w == nil {
		q.busy = false
		q.mu.Unlock()
		return
	}
	first.head = w.next
	if first.head == nil {
		first.tail = nil
	}
	w.next = nil
	q.mu.Unlock()
	w.ready <- struct{}{}
}

// A NoMux message is indivisible. Keep the direct transport path on
// connections that have never used Mux.
func (arg *Argument) writeNoMux(data []byte) (int, error) {
	if q := arg.Queue; q != nil && q.muxUsed.Load() {
		small := len(data) <= mux.MaxBlockSize
		q.acquire(small)
		defer q.release(small)
	}
	return arg.Conn.Write(data)
}
