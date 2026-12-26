package stream

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/middle/codec"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

type testLink struct {
	write func(*message.Message) error
	freed atomic.Int32
}

func (l *testLink) WriteMessage(m *message.Message) error {
	if l.write != nil {
		return l.write(m)
	}
	return nil
}
func (l *testLink) ReleaseMessage(m *message.Message) {
	m.Reset()
	l.freed.Add(1)
}

func incomingFrame(typ byte, id uint64, payload ...string) *message.Message {
	m := message.New()
	m.SetMsgType(typ)
	// Deliberately unrelated to the logical stream ID.
	m.SetMsgId(9000 + id)
	if IsFrame(typ) {
		b := streamID(id)
		m.AppendPayloads(b[:])
	}
	for _, p := range payload {
		m.AppendPayloads([]byte(p))
	}
	return m
}
func watchOpen(id uint64) OpenSpec {
	m := incomingFrame(message.Call, id, "{}")
	m.SetServiceName("Test.Watch")
	return OpenSpec{Request: m, Codec: codec.Json{}}
}
func acceptance(id uint64, mode Mode) *message.Message {
	m := incomingFrame(acceptFrame, id)
	advertise(m, mode, mode&ClientStreaming != 0)
	m.MetaData.Store(message.CodecScheme, message.DefaultCodec)
	return m
}

func TestFrameOwnership(t *testing.T) {
	for typ := 0; typ <= math.MaxUint8; typ++ {
		if IsFrame(byte(typ)) != (typ >= 0x40 && typ <= 0x4f) {
			t.Fatal(typ)
		}
	}
	var s Session
	l := new(testLink)
	s.Init(l, nil)
	// Complete the whole call synchronously before Open starts waiting.
	l.write = func(m *message.Message) error {
		if m.GetMsgType() != openFrame {
			return nil
		}
		id, ok := readStreamID(m)
		if !ok || id == m.GetMsgId() {
			t.Fatal("missing independent stream ID")
		}
		s.Handle(acceptance(id, ServerStreaming))
		for i := 0; i < maxCount; i++ {
			s.Handle(incomingFrame(dataFrame, id, "7"))
		}
		end := incomingFrame(endFrame, id)
		setStatus(end, nil)
		s.Handle(end)
		s.Handle(incomingFrame(dataFrame, id, "9"))
		return nil
	}
	rx := new(Receiver[int])
	if err := s.Open(context.Background(), watchOpen(73), rx); err != nil {
		t.Fatal(err)
	}
	s.Close(io.EOF)
	if l.freed.Load() != 3 || s.used != 0 {
		t.Fatal(l.freed.Load(), s.used)
	}
	for i := 0; i < maxCount; i++ {
		v, err := rx.Recv()
		if err != nil || *v != 7 {
			t.Fatal(v, err)
		}
	}
	if _, err := rx.Recv(); err != io.EOF {
		t.Fatal(err)
	}
	rx.Close()
	if l.freed.Load() != 3+maxCount {
		t.Fatal(l.freed.Load())
	}
}

func TestRejectLegacyReply(t *testing.T) {
	var s Session
	l := new(testLink)
	s.Init(l, nil)
	rejected := make(chan error, 1)
	l.write = func(m *message.Message) error {
		rejected <- perror.LNewStdError(690, "unsupported")
		return nil
	}
	spec := watchOpen(4)
	spec.Rejected = rejected
	err := s.Open(context.Background(), spec, new(Receiver[int]))
	var status perror.LErrorDesc
	if !errors.As(err, &status) || status.Code() != 690 || s.used != 0 || l.freed.Load() != 0 {
		t.Fatal(err)
	}
}

func TestStreamInvalidFrames(t *testing.T) {
	for _, tc := range []struct {
		name string
		feed func(*Session)
	}{
		{"missing payload", func(s *Session) { s.Handle(incomingFrame(dataFrame, 1)) }},
		{"two payloads", func(s *Session) { s.Handle(incomingFrame(dataFrame, 1, "", "")) }},
		{"reserved", func(s *Session) { s.Handle(incomingFrame(0x45, 1)) }},
		{"over window", func(s *Session) {
			for i := 0; i <= maxCount; i++ {
				s.Handle(incomingFrame(dataFrame, 1, "1"))
			}
		}},
		{"server half close", func(s *Session) { s.Handle(incomingFrame(halfCloseFrame, 1)) }},
		{"duplicate accept", func(s *Session) { s.Handle(acceptance(1, ServerStreaming)) }},
		{"window overflow", func(s *Session) {
			var buf [8]byte
			binary.BigEndian.PutUint32(buf[:], math.MaxUint32)
			binary.BigEndian.PutUint32(buf[4:], 1)
			s.Handle(incomingFrame(windowFrame, 1, string(buf[:])))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s Session
			reset := make(chan byte, 1)
			l := &testLink{write: func(m *message.Message) error { reset <- m.GetMsgType(); return nil }}
			s.Init(l, nil)
			st := s.makeState(1, ServerStreaming, codec.Json{})
			if err := s.register(st); err != nil {
				t.Fatal(err)
			}
			st.accept(credit{})
			tc.feed(&s)
			select {
			case typ := <-reset:
				if typ != resetFrame {
					t.Fatal(typ)
				}
			case <-time.After(time.Second):
				t.Fatal("no reset")
			}
			if !errors.Is(st.err, ErrProtocol) || s.used != 0 || len(st.queue) != 0 {
				t.Fatal(st.err)
			}
		})
	}
}

func TestStreamHandshake(t *testing.T) {
	for _, mode := range []Mode{ClientStreaming, ServerStreaming, Bidirectional} {
		for _, typ := range []byte{openFrame, acceptFrame} {
			m := incomingFrame(typ, 1)
			advertise(m, mode, (typ == openFrame && mode&ServerStreaming != 0) || (typ == acceptFrame && mode&ClientStreaming != 0))
			if got, _, err := handshake(m); err != nil || got != mode {
				t.Fatal(got, err)
			}
			m.MetaData.DirectStore(modeKey, "1")
			if _, _, err := handshake(m); !errors.Is(err, ErrProtocol) {
				t.Fatal(err)
			}
		}
	}
}

func TestSessionCloseRace(t *testing.T) {
	before := active.Load()
	for i := 0; i < 300; i++ {
		var s Session
		s.Init(new(testLink), nil)
		st := s.makeState(1, Bidirectional, codec.Json{})
		var wg sync.WaitGroup
		wg.Add(3)
		go func() { defer wg.Done(); s.Close(io.EOF) }()
		go func() { defer wg.Done(); s.Close(nil) }()
		go func() {
			defer wg.Done()
			if err := s.register(st); err == nil {
				<-st.done
				if !errors.Is(st.err, ErrConnection) {
					t.Error(st.err)
				}
			} else if !errors.Is(err, ErrConnection) {
				t.Error(err)
			}
		}()
		wg.Wait()
		if s.used != 0 || s.lookup(1) != nil {
			t.Fatal("leaked stream")
		}
	}
	if active.Load() != before {
		t.Fatal("leaked admission slot")
	}
}

func TestSessionAdmissionAndCancellation(t *testing.T) {
	var s Session
	l := new(testLink)
	s.Init(l, nil)
	for i := 0; i < maxPerConn; i++ {
		if err := s.register(s.makeState(uint64(i), Bidirectional, codec.Json{})); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.register(s.makeState(0, ServerStreaming, codec.Json{})); !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
	if err := s.register(s.makeState(100, ServerStreaming, codec.Json{})); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	st := s.lookup(0)
	st.accept(credit{2, dataHeader * 2})
	s.Handle(incomingFrame(dataFrame, 0, "0"))
	st.tx = credit{}
	sent := make(chan error, 1)
	go func() { sent <- st.reserve(dataHeader) }()
	s.Close(nil)
	if err := <-sent; !errors.Is(err, ErrConnection) {
		t.Fatal(err)
	}
	if l.freed.Load() != 1 || s.used != 0 {
		t.Fatal(l.freed.Load(), s.used)
	}
}

func TestStreamSignatureValidation(t *testing.T) {
	for _, f := range []any{
		func(*rpcctx.Context, *Sender[string]) error { return nil },
		func(*rpcctx.Context, *BidiClient[int, int]) error { return nil },
		func(*rpcctx.Context, *Receiver[int]) error { return nil },
		func(*rpcctx.Context, string, *Sender[string]) error { return nil },
		func(*rpcctx.Context, *Sender[string], int) (int, error) { return 0, nil },
	} {
		if _, err := Describe(reflect.TypeOf(f)); err == nil {
			t.Errorf("accepted %T", f)
		}
	}
}
