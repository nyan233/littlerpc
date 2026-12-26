package mux

import (
	"bytes"
	"testing"

	"github.com/nyan233/littlerpc/core/container"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/utils/random"
	"github.com/stretchr/testify/assert"
)

func TestMarshalBlocksReusesBuffers(t *testing.T) {
	const id = 871
	base := Block{Flags: Enabled, StreamId: 17, MsgId: id}
	scratch := make(container.Slice[byte], 0, 64<<10)
	wire := make(container.Slice[byte], 0, 64<<10)
	start := &scratch[:1][0]
	for _, size := range []int{30000, 1, 30000, MaxPayloadSizeOnMux - 21, MaxPayloadSizeOnMux - 20} {
		msg := message.New()
		msg.SetMsgId(id)
		msg.SetMsgType(message.Call)
		msg.AppendPayloads(bytes.Repeat([]byte{'x'}, size))
		var plain container.Slice[byte]
		if err := message.Marshal(msg, &plain); err != nil {
			t.Fatal(err)
		}
		var want container.Slice[byte]
		var blocks int
		for len(plain) > 0 {
			n := len(plain)
			if n > MaxPayloadSizeOnMux {
				n = MaxPayloadSizeOnMux
			}
			base.SetPayloads(plain[:n])
			Marshal(&base, &want)
			blocks++
			plain = plain[n:]
		}
		got, err := MarshalBlocks(msg, &scratch, &wire, base)
		if err != nil || blocks != got || !bytes.Equal(want, wire) {
			t.Fatalf("size %d: got %d blocks, want %d: %v", size, got, blocks, err)
		}
		if len(scratch) != 0 || cap(scratch) != 64<<10 || &scratch[:1][0] != start {
			t.Fatalf("lost scratch buffer after %d bytes", size)
		}
	}
}

func GenProtocolMessage() *message.Message {
	msg := message.New()
	msg.SetMsgId(uint64(random.FastRand()))
	msg.MetaData.Store(message.CodecScheme, random.GenStringOnAscii(100))
	msg.MetaData.Store(message.PackerScheme, random.GenStringOnAscii(100))
	msg.SetMsgType(uint8(random.FastRand()))
	msg.SetServiceName(random.GenStringOnAscii(100))
	for i := 0; i < int(random.FastRandN(1000)+1); i++ {
		msg.AppendPayloads(random.GenBytesOnAscii(random.FastRandN(500)))
	}
	for i := 0; i < int(random.FastRandN(1000)+1); i++ {
		msg.MetaData.Store(random.GenStringOnAscii(100), random.GenStringOnAscii(100))
	}
	return msg
}

func FuzzMuxMessage(f *testing.F) {
	muxMsg := &Block{
		Flags:    Enabled,
		StreamId: random.FastRand(),
		MsgId:    uint64(random.FastRand()),
	}
	muxMsg.SetPayloads(random.GenBytesOnAscii(100))
	f.Add(muxMsg.Flags, muxMsg.StreamId, muxMsg.MsgId, ([]byte)(muxMsg.Payloads))
	f.Fuzz(func(t *testing.T, flags uint8, streamId uint32,
		msgId uint64, payloads []byte) {
		block := &Block{}
		block.SetFlags(flags)
		block.SetStreamId(streamId)
		block.SetMsgId(msgId)
		block.SetPayloads(payloads)
		assert.Equal(t, block.GetFlags(), flags)
		assert.Equal(t, block.GetStreamId(), streamId)
		assert.Equal(t, block.GetMsgId(), msgId)
		assert.Equal(t, block.GetPayloadLength(), uint16(len(payloads)))
	})
}

func TestMuxIterator(t *testing.T) {
	msg := GenProtocolMessage()
	buf1, buf2 := make([]byte, 100), make([]byte, 100)
	iter, err := MarshalIteratorFromMessage(msg,
		(*container.Slice[byte])(&buf1), (*container.Slice[byte])(&buf2), Block{
			Flags:         uint8(random.FastRand()),
			StreamId:      random.FastRand(),
			MsgId:         uint64(random.FastRand()),
			PayloadLength: 0,
			Payloads:      nil,
		})
	if err != nil {
		t.Fatal(err)
	}
	for iter.Next() {
		t.Log(len(iter.Take()))
	}
}
