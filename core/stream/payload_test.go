package stream

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/nyan233/littlerpc/core/common/sharedpool"
	"github.com/nyan233/littlerpc/core/middle/codec"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

func TestStreamArguments(t *testing.T) {
	const id uint64 = 0x0102030405060708
	m := frame(dataFrame, id)
	defer sharedpool.PutMessage(m)
	m.AppendPayloads(nil)
	if !m.HasPayloads(2) || m.Length() != dataHeader || !bytes.Equal(m.FirstPayload(), []byte{1, 2, 3, 4, 5, 6, 7, 8}) || len(argument(m)) != 0 {
		t.Fatal("empty DATA must have two distinct arguments")
	}
	m.Reset()
	m.AppendPayloads([]byte("request"))
	m.GetAndSetLength()
	prefix := streamID(id)
	m.PrependPayload(prefix[:])
	if !m.HasPayloads(2) || m.GetAndSetLength() != dataHeader+7 || string(argument(m)) != "request" {
		t.Fatal("prepend")
	}
	if !m.DropFirstPayload() || m.Length() != 28 || !m.HasPayloads(1) || string(m.FirstPayload()) != "request" {
		t.Fatal("plugin request not restored")
	}
}

func TestSessionRoutesOnlyByFirstArgument(t *testing.T) {
	var s Session
	l := new(testLink)
	s.Init(l, nil)
	defer s.Close(nil)
	a := s.makeState(7, ServerStreaming, codec.Json{})
	b := s.makeState(8, ServerStreaming, codec.Json{})
	for _, st := range []*state{a, b} {
		if err := s.register(st); err != nil {
			t.Fatal(err)
		}
		st.accept(credit{})
	}
	// Even a matching message ID cannot identify the recipient of a frame
	// with a missing or malformed first argument.
	for _, size := range []int{-1, 0, 1, 7, 9, 16} {
		m := message.New()
		m.SetMsgType(dataFrame)
		m.SetMsgId(7)
		if size >= 0 {
			m.AppendPayloads(make([]byte, size))
			m.AppendPayloads([]byte("1"))
		}
		s.Handle(m)
	}
	if s.Active() != 2 || l.freed.Load() != 6 || len(a.queue) != 0 || len(b.queue) != 0 {
		t.Fatal("invalid ID routed")
	}
	for _, sid := range []uint64{7, 8, 7} {
		m := incomingFrame(dataFrame, sid, "19")
		m.SetMsgId(8)
		s.Handle(m)
	}
	if len(a.queue) != 2 || len(b.queue) != 1 {
		t.Fatal("message ID affected routing")
	}
	// A bad argument layout with a valid ID terminates only that stream.
	m := incomingFrame(dataFrame, 7, "1")
	m.SetMsgId(8)
	m.ReWritePayload(append(m.Payloads(), 0))
	s.Handle(m)
	if !errors.Is(a.err, ErrProtocol) || s.Active() != 1 || len(b.queue) != 1 {
		t.Fatal(a.err)
	}
	var got int
	if err := b.recv(&got); err != nil || got != 19 {
		t.Fatal(got, err)
	}
}

func TestOpenPayloadAndCancellation(t *testing.T) {
	var s Session
	reset := make(chan uint64, 1)
	link := new(testLink)
	s.Init(link, nil)
	link.write = func(m *message.Message) error {
		id, ok := readStreamID(m)
		if !ok {
			return ErrProtocol
		}
		switch m.GetMsgType() {
		case openFrame:
			if !m.HasPayloads(2) || string(argument(m)) != "{}" || id == m.GetMsgId() {
				return ErrProtocol
			}
			s.Handle(acceptance(id, ServerStreaming))
		case resetFrame:
			if m.HasPayloads(1) {
				reset <- binary.BigEndian.Uint64(m.FirstPayload())
			}
		}
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	spec := watchOpen(100)
	if err := s.Open(ctx, spec, new(Receiver[int])); err != nil {
		t.Fatal(err)
	}
	if !spec.Request.HasPayloads(1) || string(spec.Request.Payloads()) != "{}" {
		t.Fatal("observer saw wire arguments")
	}
	cancel()
	select {
	case got := <-reset:
		if got != 1 {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("no RESET or wrong argument count")
	}
}
