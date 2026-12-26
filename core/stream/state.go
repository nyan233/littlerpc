package stream

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nyan233/littlerpc/core/common/sharedpool"
	"github.com/nyan233/littlerpc/core/middle/codec"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

// A sender never waits for credit holding writeMu: a concurrent Recv may
// need that lock to return credit in the other direction.
type state struct {
	session *Session
	writer  Writer
	id      uint64
	mode    Mode
	codec   codec.Codec
	cancel  context.CancelFunc

	ready       chan struct{}
	done        chan struct{}
	queue       chan *message.Message
	wake        chan struct{}
	resultTaken atomic.Bool

	writeMu sync.Mutex
	// After done closes, err and result are immutable and safe to read
	// without mu. Until then mu protects both directions and termination.
	mu                     sync.Mutex
	accepted, finished     bool
	sendClosed, recvClosed bool
	err                    error
	result                 []byte
	tx, limit              credit
	rx, consumed           credit
}

func (s *Session) makeState(id uint64, mode Mode, c codec.Codec) *state {
	st := &state{
		session: s, writer: s.link, id: id, mode: mode, codec: c,
		ready: make(chan struct{}), done: make(chan struct{}), wake: make(chan struct{}, 1),
	}
	receive := mode&ServerStreaming != 0
	if s.acceptor != nil {
		receive = mode&ClientStreaming != 0
	}
	if receive {
		st.queue = make(chan *message.Message, maxCount)
		st.rx = credit{maxCount, maxBytes}
	}
	return st
}

func (st *state) accept(tx credit) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.accepted || st.finished {
		return false
	}
	st.tx, st.limit = tx, tx
	st.accepted = true
	close(st.ready)
	return true
}

func (st *state) drain() {
	if st.queue == nil {
		return
	}
	for m := range st.queue {
		st.session.link.ReleaseMessage(m)
	}
}

// finish publishes exactly one terminal result. END preserves previously
// received responses even if ACCEPT, DATA and END arrived in one read.
func (st *state) finish(err error, result []byte, drain bool) bool {
	st.mu.Lock()
	if st.finished {
		st.mu.Unlock()
		return false
	}
	st.finished, st.err, st.result = true, err, result
	if st.queue != nil && !st.recvClosed {
		st.recvClosed = true
		close(st.queue)
	}
	st.mu.Unlock()
	st.session.remove(st)
	if st.cancel != nil {
		st.cancel()
	}
	if drain {
		st.drain()
	}
	close(st.done)
	return true
}

func (st *state) close() {
	st.abort(context.Canceled)
	st.drain()
}

func (st *state) abort(err error) {
	if st.finish(err, nil, true) {
		// A protocol error can originate on the read reactor.
		go func() {
			st.writeMu.Lock()
			defer st.writeMu.Unlock()
			reply(st.writer, st.id, resetFrame, err)
		}()
	}
}

func (st *state) terminal() error {
	if st.err != nil {
		return st.err
	}
	return io.EOF
}

func (st *state) write(m *message.Message) error {
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	st.mu.Lock()
	if st.finished {
		err := st.terminal()
		st.mu.Unlock()
		return err
	}
	st.mu.Unlock()
	if err := st.writer.WriteMessage(m); err != nil {
		err = connError(err)
		st.finish(err, nil, true)
		return err
	}
	return nil
}

func (st *state) reserve(n uint32) error {
	var timer *time.Timer
	for {
		st.mu.Lock()
		switch {
		case st.finished:
			err := st.terminal()
			st.mu.Unlock()
			return err
		case !st.accepted || st.sendClosed:
			st.mu.Unlock()
			return ErrClosed
		case n > st.limit.bytes/2:
			st.mu.Unlock()
			return ErrTooLarge
		case st.tx.count > 0 && st.tx.bytes >= n:
			st.tx.count--
			st.tx.bytes -= n
			st.mu.Unlock()
			return nil
		}
		st.mu.Unlock()
		if timer == nil {
			timer = time.NewTimer(creditTimeout)
			defer timer.Stop()
		}
		select {
		case <-st.done:
			return st.terminal()
		case <-st.wake:
		case <-timer.C:
			return ErrStalled
		}
	}
}

func (st *state) send(v any) error {
	body, err := st.codec.Marshal(v)
	if err == nil && len(body) > maxBytes/2-dataHeader {
		err = ErrTooLarge
	}
	if err == nil {
		err = st.reserve(uint32(dataHeader + len(body)))
	}
	if err != nil {
		if !errors.Is(err, ErrClosed) {
			st.abort(err)
		}
		return err
	}
	m := frame(dataFrame, st.id)
	defer sharedpool.PutMessage(m)
	m.AppendPayloads(body)
	return st.write(m)
}

func (st *state) halfClose() error {
	st.mu.Lock()
	if st.finished {
		err := st.terminal()
		st.mu.Unlock()
		return err
	}
	if st.sendClosed {
		st.mu.Unlock()
		return ErrClosed
	}
	st.sendClosed = true
	st.mu.Unlock()
	m := frame(halfCloseFrame, st.id)
	defer sharedpool.PutMessage(m)
	return st.write(m)
}

func (st *state) update(raw []byte) bool {
	count, n := binary.BigEndian.Uint32(raw), binary.BigEndian.Uint32(raw[4:])
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.accepted || count == 0 || n == 0 || count > st.limit.count-st.tx.count || n > st.limit.bytes-st.tx.bytes {
		return false
	}
	st.tx.count += count
	st.tx.bytes += n
	select {
	case st.wake <- struct{}{}:
	default:
	}
	return true
}

func (st *state) enqueue(m *message.Message) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	size := m.Length()
	if !st.accepted || st.recvClosed || st.rx.count == 0 || size > st.rx.bytes {
		return false
	}
	// Never wait on the connection reader, even on a protocol violation.
	select {
	case st.queue <- m:
		st.rx.count--
		st.rx.bytes -= size
		return true
	default:
		return false
	}
}

func (st *state) receiveHalfClose() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.accepted || st.recvClosed || st.queue == nil {
		return false
	}
	st.recvClosed = true
	close(st.queue)
	return true
}

func (st *state) recv(dst any) error {
	m, ok := <-st.queue
	if !ok {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.terminal()
	}
	n := m.Length()
	err := st.codec.Unmarshal(argument(m), dst)
	st.session.link.ReleaseMessage(m)
	if err != nil {
		st.abort(err)
		st.drain()
		return err
	}
	st.consume(n)
	return nil
}

func (st *state) consume(n uint32) {
	st.mu.Lock()
	if st.recvClosed {
		st.mu.Unlock()
		return
	}
	st.consumed.count++
	st.consumed.bytes += n
	// With a half-window frame limit a fully drained receiver always
	// leaves enough advertised space for the next legal frame.
	if st.consumed.count < maxCount/2 && st.consumed.bytes < maxBytes/2 {
		st.mu.Unlock()
		return
	}
	delta := st.consumed
	st.consumed = credit{}
	st.rx.count += delta.count
	st.rx.bytes += delta.bytes
	st.mu.Unlock()
	var buf [8]byte
	binary.BigEndian.PutUint32(buf[:], delta.count)
	binary.BigEndian.PutUint32(buf[4:], delta.bytes)
	m := frame(windowFrame, st.id)
	defer sharedpool.PutMessage(m)
	m.AppendPayloads(buf[:])
	// Deliver the decoded item first. A write failure wakes the next Recv.
	_ = st.write(m)
}
