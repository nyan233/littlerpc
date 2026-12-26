package msgparser

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/nyan233/littlerpc/core/container"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/protocol/message/mux"
	"github.com/nyan233/littlerpc/core/stream"
)

func TestStreamParserSplits(t *testing.T) {
	var wire []byte
	types := []byte{0x40, 0x41, 0x42, message.Return, 0x42, 0x42, 0x43, 0x44, 0x4e, 0x4f}
	for i, typ := range types {
		m := message.New()
		m.SetMsgType(typ)
		m.SetMsgId(100 + uint64(i))
		if stream.IsFrame(typ) {
			var id [8]byte
			binary.BigEndian.PutUint64(id[:], 42)
			m.AppendPayloads(id[:])
		}
		if typ == 0x42 {
			if i == 4 {
				m.AppendPayloads(nil)
			} else {
				m.AppendPayloads([]byte{byte(i)})
			}
		}
		if typ == 0x43 {
			m.AppendPayloads(make([]byte, 8))
		}
		var raw container.Slice[byte]
		if err := message.Marshal(m, &raw); err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			var blocks container.Slice[byte]
			b := mux.Block{Flags: mux.Enabled, StreamId: 777, MsgId: m.GetMsgId()}
			b.SetPayloads(raw)
			mux.Marshal(&b, &blocks)
			wire = append(wire, blocks...)
		} else {
			wire = append(wire, raw...)
		}
	}
	for cut := 0; cut <= len(wire); cut++ {
		p := NewLRPCTrait(NewDefaultAllocator(), 4096)
		n := 0
		for _, piece := range [][]byte{wire[:cut], wire[cut:]} {
			if len(piece) == 0 {
				continue
			}
			batch, err := p.Parse(piece)
			if err != nil {
				t.Fatalf("cut %d: %v", cut, err)
			}
			for _, pm := range batch {
				m := pm.Message
				if m.GetMsgType() != types[n] || m.GetMsgId() != 100+uint64(n) {
					t.Fatal(cut, n)
				}
				if stream.IsFrame(types[n]) && (len(m.FirstPayload()) != 8 || binary.BigEndian.Uint64(m.FirstPayload()) != 42) {
					t.Fatal("logical stream ID lost", cut, n)
				}
				if types[n] == 0x42 && (!m.HasPayloads(2) || (n == 4) != (len(m.Payloads()) == 8)) {
					t.Fatal("invalid DATA", cut, n)
				}
				n++
				p.FreeMessage(m)
			}
			p.FreeContainer(batch)
		}
		if n != len(types) {
			t.Fatal(cut, n)
		}
	}
}

func TestStreamRejectOversizedHeader(t *testing.T) {
	for typ := byte(0x40); typ <= 0x4f; typ++ {
		header := make([]byte, message.BaseLen)
		header[0], header[1] = message.MagicNumber, typ
		binary.BigEndian.PutUint32(header[10:], stream.MaxFrameSize(typ)+1)
		p := NewLRPCTrait(NewDefaultAllocator(), 4096)
		if _, err := p.Parse(header); !errors.Is(err, stream.ErrTooLarge) {
			t.Fatalf("type %x: %v", typ, err)
		}
		b := mux.Block{Flags: mux.Enabled, StreamId: 42}
		b.SetPayloads(header)
		var wire container.Slice[byte]
		mux.Marshal(&b, &wire)
		p = NewLRPCTrait(NewDefaultAllocator(), 4096)
		if _, err := p.Parse(wire); !errors.Is(err, stream.ErrTooLarge) {
			t.Fatalf("mux type %x: %v", typ, err)
		}
	}
}
