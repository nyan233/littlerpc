package main

import (
	"sync"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/stream"
)

// The demo watches a single value, so a snapshot and a change have the same
// shape. A production log also needs a durable revision across server restarts.
type Change struct {
	Revision uint64
	Value    string
}
type WatchRequest struct{ AfterRevision uint64 }

const (
	historyLimit  = 32
	cursorExpired = 410
)

type Registry struct {
	mu      sync.Mutex
	latest  Change
	history [historyLimit]Change
	changed chan struct{}
}

func newRegistry() *Registry {
	return &Registry{changed: make(chan struct{})}
}

func (r *Registry) put(value string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.latest.Revision++
	r.latest.Value = value
	r.history[(r.latest.Revision-1)%historyLimit] = r.latest
	close(r.changed)
	r.changed = make(chan struct{})
}

func (r *Registry) List(_ *rpcctx.Context) (*Change, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	snapshot := r.latest
	return &snapshot, nil
}

// Look up history and subscribe to the next notification under the same lock.
// No update can slip between replay and waiting. Never hold the lock in Send.
func (r *Registry) next(ctx *rpcctx.Context, after uint64) (Change, error) {
	for {
		r.mu.Lock()
		latest := r.latest.Revision
		if after > latest || latest-after > historyLimit {
			r.mu.Unlock()
			return Change{}, perror.LNewStdError(cursorExpired, "watch cursor expired")
		}
		if after < latest {
			change := r.history[after%historyLimit]
			r.mu.Unlock()
			return change, nil
		}
		changed := r.changed
		r.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return Change{}, ctx.Err()
		}
	}
}

func (r *Registry) Watch(ctx *rpcctx.Context, out *stream.Sender[Change], req *WatchRequest) error {
	after := req.AfterRevision
	for {
		change, err := r.next(ctx, after)
		if err != nil {
			return err
		}
		if err := out.Send(&change); err != nil {
			return err
		}
		after = change.Revision
	}
}
