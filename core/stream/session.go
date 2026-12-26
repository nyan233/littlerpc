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

// Writer submits a complete message on a connection. The connection assigns
// the message ID and owns all transport framing. The message is borrowed.
type Writer interface {
	WriteMessage(*message.Message) error
}

// Transport is implemented by a single connection. ReleaseMessage recycles
// an inbound parser message, including messages received after cancellation.
type Transport interface {
	Writer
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
	Writer   Writer       // optional per-call transport binding
	Rejected <-chan error // optional rejection from a pre-stream peer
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
	nextID   atomic.Uint64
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
	if s.streams[st.id] != nil {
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

// Open allocates an ID scoped to this session before sending. The caller
// retains its logical request, including its original business arguments.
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
	st := s.makeState(s.nextID.Add(1), mode, spec.Codec)
	if spec.Writer != nil {
		st.writer = spec.Writer
	}
	if err := s.register(st); err != nil {
		return err
	}
	if !dst.streamBinding().ptr.CompareAndSwap(nil, st) {
		st.finish(ErrEndpoint, nil, true)
		return ErrEndpoint
	}
	m.SetMsgType(openFrame)
	id := streamID(st.id)
	m.PrependPayload(id[:])
	m.MetaData.Delete(message.ContextId)
	advertise(m, mode, st.queue != nil)
	var err error
	if m.Length() > maxBytes {
		err = ErrTooLarge
	} else {
		err = st.write(m)
	}
	m.DropFirstPayload()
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
	case err := <-spec.Rejected:
		if err == nil {
			err = ErrProtocol
		}
		st.finish(err, nil, true)
		return err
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

// Handle takes ownership of m, even for a late or malformed frame. No handler,
// network write or credit wait runs on the connection's read reactor.
func (s *Session) Handle(m *message.Message) {
	s.HandleWithWriter(m, s.link)
}

// HandleWithWriter binds an incoming OPEN to the connection's reply writer.
// Subsequent messages are routed exclusively by the first argument.
func (s *Session) HandleWithWriter(m *message.Message, writer Writer) {
	id, ok := readStreamID(m)
	if !ok {
		// No trustworthy destination to reset. Never guess from a message ID.
		s.link.ReleaseMessage(m)
		return
	}
	if m.GetMsgType() == openFrame && s.acceptor != nil {
		s.incoming(m, id, writer)
		return
	}
	st := s.lookup(id)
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
		return client && err == nil && mode == st.mode && m.HasPayloads(1) && m.MetaData.Load(message.CodecScheme) == st.codec.Scheme() && st.accept(tx), false
	case dataFrame:
		if m.MetaData.Len() == 0 && m.HasPayloads(2) && st.enqueue(m) {
			return true, true
		}
	case windowFrame:
		return m.MetaData.Len() == 0 && m.HasPayloads(2) && len(argument(m)) == 8 && st.update(argument(m)), false
	case halfCloseFrame:
		return !client && m.MetaData.Len() == 0 && m.HasPayloads(1) && st.receiveHalfClose(), false
	case resetFrame:
		if !m.HasPayloads(1) {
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
		n := 1
		if err == nil {
			select {
			case <-st.ready:
			default:
				return false, false
			}
			if st.mode == ClientStreaming {
				n = 2
			}
		}
		if !m.HasPayloads(n) {
			return false, false
		}
		if n == 2 {
			result = append([]byte(nil), argument(m)...)
		}
		st.finish(err, result, false)
		return true, false
	}
	return false, false
}

func reply(writer Writer, id uint64, typ byte, err error) {
	m := frame(typ, id)
	defer sharedpool.PutMessage(m)
	setStatus(m, err)
	_ = writer.WriteMessage(m)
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

func (s *Session) incoming(m *message.Message, id uint64, writer Writer) {
	mode, tx, err := handshake(m)
	scheme := m.MetaData.Load(message.CodecScheme)
	if scheme == "" {
		scheme = message.DefaultCodec
	}
	c := codec.Get(scheme)
	n := 1
	if mode == ServerStreaming {
		n = 2
	}
	if err == nil && (m.Length() > maxBytes || m.GetServiceName() == "" || !m.HasPayloads(n) || c == nil || !nativePacker(m)) {
		err = ErrProtocol
	}
	if err == nil {
		ctx, cancel := context.WithCancel(context.Background())
		st := s.makeState(id, mode, c)
		st.writer = writer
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
			reply(writer, id, endFrame, err)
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
	// Authorization, decoding and handler arguments see a logical Call.
	req.DropFirstPayload()
	req.SetMsgType(message.Call)
	for _, key := range []string{versionKey, modeKey, countKey, bytesKey, message.ContextId} {
		req.MetaData.Delete(key)
	}
	err := st.session.acceptor.Accept(in)
	in.release()
	if in.Context.Err() != nil {
		return
	}
	m := sharedpool.GetMessage()
	m.SetMsgType(endFrame)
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
			m.SetMsgType(endFrame)
			err = e
			setStatus(m, err)
		}
		m.SetMsgType(endFrame)
	}
	id := streamID(st.id)
	m.PrependPayload(id[:])
	if m.Length() > maxBytes || m.MetaData.Len() > math.MaxUint8 {
		// A reply plugin may have added metadata after the result was encoded.
		m.Reset()
		m.SetMsgType(endFrame)
		m.AppendPayloads(id[:])
		err = ErrTooLarge
		setStatus(m, err)
	}
	writeErr := st.write(m)
	if in.Reply != nil {
		m.DropFirstPayload()
		m.SetMsgType(message.Return)
		in.Reply.AfterReply(m, writeErr)
	}
	if writeErr != nil {
		err = writeErr
	}
	st.finish(err, nil, true)
}
