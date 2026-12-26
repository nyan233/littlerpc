package stream

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nyan233/littlerpc/core/common/sharedpool"
	"github.com/nyan233/littlerpc/core/middle/codec"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

// Transport is implemented by a single connection. WriteMessage borrows the
// message until return. ReleaseMessage recycles an inbound parser message.
type Transport interface {
	WriteMessage(*message.Message) error
	ReleaseMessage(*message.Message)
}

// Acceptor prepares one server call. Call Start after authorization, before
// entering the method, then return its error and set Result for an upload.
type Acceptor interface{ Accept(*Incoming) error }

// Observer owns client-side call/connection bookkeeping. Finished is delivered
// once for a successful Open, outside the read loop.
type Observer interface {
	Sent(error) error
	Finished(error)
}

type OpenSpec struct {
	Request  *message.Message
	Codec    codec.Codec
	Observer Observer
}

const (
	maxPerConn    = 64
	maxActive     = 4096
	openTimeout   = 10 * time.Second
	creditTimeout = 30 * time.Second
)

var active atomic.Int64

// Session lives on a physical connection. Init once before publishing the
// connection. A nil Acceptor denotes the client side. Do not copy after Init.
type Session struct {
	link     Transport
	acceptor Acceptor
	mu       sync.Mutex
	streams  map[uint64]*state
	closed   error
	used     int
	replies  atomic.Int32
}

func (s *Session) Init(t Transport, a Acceptor) { s.link = t; s.acceptor = a }

// Active includes open handshakes and handlers still exiting after cancellation.
func (s *Session) Active() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.used
}

func (s *Session) register(st *state) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed != nil {
		return s.closed
	}
	if st.id == math.MaxUint64 || s.streams[st.id] != nil {
		return ErrProtocol
	}
	if s.used >= maxPerConn {
		return ErrLimit
	}
	if active.Add(1) > maxActive {
		active.Add(-1)
		return ErrLimit
	}
	if s.streams == nil {
		s.streams = make(map[uint64]*state)
	}
	s.streams[st.id] = st
	s.used++
	return nil
}

func (s *Session) lookup(id uint64) *state {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams[id]
}

func (s *Session) remove(st *state) {
	s.mu.Lock()
	delete(s.streams, st.id)
	s.mu.Unlock()
	// Canceled handlers still count against admission until they return.
	if s.acceptor == nil {
		s.releaseSlot()
	}
}

func (s *Session) releaseSlot() {
	s.mu.Lock()
	s.used--
	s.mu.Unlock()
	active.Add(-1)
}

// Close aborts all unfinished streams locally. The underlying connection is
// already closing, so it must not be written to or closed again here.
func (s *Session) Close(cause error) {
	s.mu.Lock()
	if s.closed != nil {
		s.mu.Unlock()
		return
	}
	err := connError(cause)
	s.closed = err
	pending := s.streams
	s.streams = nil
	s.mu.Unlock()
	for _, st := range pending {
		st.finish(err, nil, true)
	}
}

// Open registers the ID before sending. The caller retains the OPEN message.
func (s *Session) Open(ctx context.Context, spec OpenSpec, dst Endpoint) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m := spec.Request
	if s.acceptor != nil || spec.Codec == nil || m == nil || dst == nil || reflect.ValueOf(dst).Kind() != reflect.Pointer || reflect.ValueOf(dst).IsNil() {
		return ErrEndpoint
	}
	mode := dst.clientMode()
	n := 0
	if mode == ServerStreaming {
		n = 1
	}
	if !m.HasPayloads(n) || m.GetServiceName() == "" || !nativePacker(m) {
		return ErrProtocol
	}
	if scheme := spec.Codec.Scheme(); scheme != message.DefaultCodec {
		m.MetaData.Store(message.CodecScheme, scheme)
	} else {
		m.MetaData.Delete(message.CodecScheme)
	}
	if len(m.GetServiceName()) > math.MaxUint8 || m.MetaData.Len() > math.MaxUint8-4 {
		return ErrTooLarge
	}
	st := s.makeState(m.GetMsgId(), mode, spec.Codec)
	if err := s.register(st); err != nil {
		return err
	}
	if !dst.streamBinding().ptr.CompareAndSwap(nil, st) {
		st.finish(ErrEndpoint, nil, true)
		return ErrEndpoint
	}
	m.SetMsgType(openFrame)
	m.MetaData.Delete(message.ContextId)
	advertise(m, mode, st.queue != nil)
	var err error
	if m.Length() > maxBytes {
		err = ErrTooLarge
	} else {
		err = st.write(m)
	}
	m.SetMsgType(message.Call)
	if spec.Observer != nil {
		if e := spec.Observer.Sent(err); e != nil && err == nil {
			err = e
		}
	}
	if err != nil {
		st.abort(err)
		st.drain()
		return err
	}
	timer := time.NewTimer(openTimeout)
	defer timer.Stop()
	select {
	case <-st.ready:
	case <-st.done:
		if !st.accepted {
			return st.err
		}
	case <-ctx.Done():
		st.close()
		return ctx.Err()
	case <-timer.C:
		st.abort(context.DeadlineExceeded)
		return context.DeadlineExceeded
	}
	if ctx.Done() != nil || spec.Observer != nil {
		go st.monitor(ctx, spec.Observer)
	}
	return nil
}

func (st *state) monitor(ctx context.Context, observer Observer) {
	select {
	case <-ctx.Done():
		st.abort(ctx.Err())
		<-st.done
	case <-st.done:
	}
	if observer != nil {
		observer.Finished(st.err)
	}
}

// TryRejectOpen handles an old server's ordinary Return for an unknown OPEN.
// The caller still owns m. An established stream never consumes a unary reply.
func (s *Session) TryRejectOpen(m *message.Message) {
	st := s.lookup(m.GetMsgId())
	if st == nil {
		return
	}
	st.mu.Lock()
	opening := !st.accepted && !st.finished
	st.mu.Unlock()
	if opening {
		err := status(m)
		if err == nil {
			err = ErrProtocol
		}
		st.finish(err, nil, true)
	}
}

// Handle takes ownership of m, even for a late or malformed frame. No handler,
// network write or credit wait runs on the connection's read reactor.
func (s *Session) Handle(m *message.Message) {
	if m.GetMsgType() == openFrame && s.acceptor != nil {
		s.incoming(m)
		return
	}
	st := s.lookup(m.GetMsgId())
	if st != nil {
		ok, retained := st.handle(m)
		if !ok {
			st.abort(ErrProtocol)
		}
		if retained {
			return
		}
	}
	s.link.ReleaseMessage(m)
}

func (st *state) handle(m *message.Message) (ok, retained bool) {
	typ := m.GetMsgType()
	if m.GetServiceName() != "" || m.Length() > MaxFrameSize(typ) {
		return false, false
	}
	client := st.session.acceptor == nil
	switch typ {
	case acceptFrame:
		mode, tx, err := handshake(m)
		return client && err == nil && mode == st.mode && m.HasPayloads(0) && m.MetaData.Load(message.CodecScheme) == st.codec.Scheme() && st.accept(tx), false
	case dataFrame:
		if m.MetaData.Len() == 0 && m.HasPayloads(1) && st.enqueue(m) {
			return true, true
		}
	case windowFrame:
		return m.MetaData.Len() == 0 && m.HasPayloads(1) && len(m.Payloads()) == 8 && st.update(m.Payloads()), false
	case halfCloseFrame:
		return !client && m.MetaData.Len() == 0 && m.HasPayloads(0) && st.receiveHalfClose(), false
	case resetFrame:
		if !m.HasPayloads(0) {
			return false, false
		}
		err := status(m)
		if err == nil {
			err = ErrProtocol
		}
		st.finish(err, nil, true)
		return true, false
	case endFrame:
		if !client {
			return false, false
		}
		err := status(m)
		var result []byte
		n := 0
		if err == nil {
			select {
			case <-st.ready:
			default:
				return false, false
			}
			if st.mode == ClientStreaming {
				n = 1
				result = append([]byte(nil), m.Payloads()...)
			}
		}
		if !m.HasPayloads(n) {
			return false, false
		}
		st.finish(err, result, false)
		return true, false
	}
	return false, false
}

func (s *Session) reply(id uint64, typ byte, err error) {
	m := frame(typ, id)
	defer sharedpool.PutMessage(m)
	setStatus(m, err)
	_ = s.link.WriteMessage(m)
}

// Incoming is valid only for the duration of Acceptor.Accept. Request is a
// logical Call and is released by Start. Result is the sole upload response.
type Incoming struct {
	Mode    Mode
	Context context.Context
	Request *message.Message
	Result  any
	Reply   ReplyObserver
	st      *state
	tx      credit
}

// ReplyObserver exposes one logical Return to server plugins, never DATA or
// control frames. Release also runs on cancellation and rejected opens.
type ReplyObserver interface {
	BeforeReply(*message.Message) error
	AfterReply(*message.Message, error)
	Release()
}

func (s *Session) incoming(m *message.Message) {
	mode, tx, err := handshake(m)
	id := m.GetMsgId()
	scheme := m.MetaData.Load(message.CodecScheme)
	if scheme == "" {
		scheme = message.DefaultCodec
	}
	c := codec.Get(scheme)
	n := 0
	if mode == ServerStreaming {
		n = 1
	}
	if err == nil && (m.Length() > maxBytes || m.GetServiceName() == "" || !m.HasPayloads(n) || c == nil || !nativePacker(m)) {
		err = ErrProtocol
	}
	if err == nil {
		ctx, cancel := context.WithCancel(context.Background())
		st := s.makeState(id, mode, c)
		st.cancel = cancel
		if err = s.register(st); err == nil {
			in := &Incoming{Mode: mode, Context: ctx, Request: m, st: st, tx: tx}
			go in.run()
			return
		}
		cancel()
	}
	s.link.ReleaseMessage(m)
	if st := s.lookup(id); st != nil {
		st.abort(ErrProtocol)
		return
	}
	if !errors.Is(err, ErrConnection) {
		// A peer sending malformed OPENs must not spawn unbounded writers.
		if s.replies.Add(1) > maxPerConn {
			s.replies.Add(-1)
			return
		}
		go func() {
			defer s.replies.Add(-1)
			s.reply(id, endFrame, err)
		}()
	}
}

func (in *Incoming) release() {
	if in.Request != nil {
		in.st.session.link.ReleaseMessage(in.Request)
		in.Request = nil
	}
}

func (in *Incoming) Start() error {
	in.release()
	st := in.st
	if !st.accept(in.tx) {
		return contextError(in.Context)
	}
	m := frame(acceptFrame, st.id)
	defer sharedpool.PutMessage(m)
	advertise(m, in.Mode, st.queue != nil)
	m.MetaData.Store(message.CodecScheme, st.codec.Scheme())
	return st.write(m)
}

func (in *Incoming) run() {
	st := in.st
	defer st.session.releaseSlot()
	defer in.release()
	defer func() {
		if in.Reply != nil {
			in.Reply.Release()
		}
	}()
	defer func() {
		if e := recover(); e != nil {
			st.abort(fmt.Errorf("stream handler panic: %v", e))
		}
	}()
	if in.Context.Err() != nil {
		return
	}
	req := in.Request
	req.SetMsgType(message.Call)
	for _, key := range []string{versionKey, modeKey, countKey, bytesKey, message.ContextId} {
		req.MetaData.Delete(key)
	}
	err := st.session.acceptor.Accept(in)
	in.release()
	if in.Context.Err() != nil {
		return
	}
	m := frame(endFrame, st.id)
	defer sharedpool.PutMessage(m)
	if err == nil {
		select {
		case <-st.ready:
		default:
			err = ErrProtocol
		}
	}
	if err == nil && in.Mode == ClientStreaming {
		var data []byte
		data, err = st.codec.Marshal(in.Result)
		if err == nil {
			if len(data) > maxBytes-128 {
				err = ErrTooLarge
			} else {
				m.AppendPayloads(data)
			}
		}
	}
	setStatus(m, err)
	if in.Reply != nil {
		m.SetMsgType(message.Return)
		if e := in.Reply.BeforeReply(m); e != nil {
			m.Reset()
			m.SetMsgId(st.id)
			m.SetMsgType(endFrame)
			err = e
			setStatus(m, err)
		}
		m.SetMsgType(endFrame)
	}
	writeErr := st.write(m)
	if in.Reply != nil {
		m.SetMsgType(message.Return)
		in.Reply.AfterReply(m, writeErr)
	}
	if writeErr != nil {
		err = writeErr
	}
	st.finish(err, nil, true)
}
