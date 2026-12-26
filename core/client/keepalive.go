package client

import (
	"time"

	"github.com/nyan233/littlerpc/core/common/msgwriter"
	"github.com/nyan233/littlerpc/core/common/sharedpool"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

// One outstanding Ping per physical connection. Idle eviction and stream
// cancellation are independent of this connection-health timer.
type heartbeat struct {
	done chan struct{}
	id   uint64
	sent time.Time
}

// Called under cs.mu while publishing the connection.
func (cs *connSource) startKeepAlive(cfg *Config) {
	if cfg.KeepAliveTimeout <= 0 || !msgwriter.SupportsStream(cfg.Writer) {
		return
	}
	h := &heartbeat{done: make(chan struct{})}
	cs.heartbeat = h
	go cs.pingLoop(h, cfg.KeepAliveTimeout)
}

func (cs *connSource) receivePong(id uint64) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if h := cs.heartbeat; h != nil && h.id == id {
		h.sent = time.Time{}
	}
}

func (cs *connSource) pingLoop(h *heartbeat, timeout time.Duration) {
	interval := timeout / 2
	if interval == 0 {
		interval = time.Nanosecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-h.done:
			return
		case now := <-ticker.C:
			cs.mu.Lock()
			if cs.heartbeat != h {
				cs.mu.Unlock()
				return
			}
			if !h.sent.IsZero() {
				expired := now.Sub(h.sent) >= timeout
				cs.mu.Unlock()
				if expired {
					_ = cs.Close()
					return
				}
				continue
			}
			id := cs.GetMsgId()
			h.id, h.sent = id, now
			cs.mu.Unlock()
			m := sharedpool.GetMessage()
			m.SetMsgType(message.Ping)
			m.SetMsgId(id)
			err := cs.WriteMessage(m)
			sharedpool.PutMessage(m)
			if err != nil {
				return
			}
		}
	}
}
