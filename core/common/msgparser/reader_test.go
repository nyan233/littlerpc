package msgparser

import (
	"bytes"
	"io"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/nyan233/littlerpc/core/container"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/stretchr/testify/require"
)

func TestDefaultReaderAccumulatesShortReads(t *testing.T) {
	data := []byte("abcdefghij")
	src := io.MultiReader(bytes.NewReader(data[:4]), bytes.NewReader(data[4:]))
	dst := make([]byte, len(data))
	n, err := DefaultReader(src)(dst)
	require.NoError(t, err)
	require.Equal(t, len(data), n)
	require.Equal(t, data, dst[:n])
}

func TestParseOnReaderLargeBinaryMessage(t *testing.T) {
	payload := bytes.Repeat([]byte("abcdefgh"), 1024)
	msg := message.New()
	msg.SetMsgId(42)
	msg.SetMsgType(message.Call)
	msg.AppendPayloads(payload)
	var wire container.Slice[byte]
	require.NoError(t, message.Marshal(msg, &wire))

	p := NewLRPCTrait(NewDefaultAllocator(), DefaultBufferSize)
	src := bytes.NewReader(wire)
	var received int
	for src.Len() > 0 {
		before := src.Len()
		msgs, err := p.ParseOnReader(src.Read)
		require.NoError(t, err)
		require.Less(t, src.Len(), before, "reader made no progress")
		for _, parsed := range msgs {
			require.Equal(t, msg.GetMsgId(), parsed.Message.GetMsgId())
			require.Equal(t, payload, []byte(parsed.Message.Payloads()))
			p.FreeMessage(parsed.Message)
			received++
		}
		p.FreeContainer(msgs)
	}
	require.Equal(t, 1, received)
}

func TestParseOnReaderSplitHeader(t *testing.T) {
	wire, _ := buildBenchmarkWire(256, 2)
	p := NewLRPCTrait(NewDefaultAllocator(), 1)
	src := bytes.NewReader(wire)
	var ids []uint64
	for src.Len() > 0 {
		before := src.Len()
		msgs, err := p.ParseOnReader(src.Read)
		require.NoError(t, err)
		require.Less(t, src.Len(), before, "reader made no progress")
		for _, parsed := range msgs {
			ids = append(ids, parsed.Message.GetMsgId())
			p.FreeMessage(parsed.Message)
		}
		p.FreeContainer(msgs)
	}
	require.Equal(t, []uint64{1, 2}, ids)
}

func TestMuxReadGrowth(t *testing.T) {
	_, wire := buildBenchmarkWire(30000, 5)
	p := NewLRPCTrait(NewDefaultAllocator(), DefaultBufferSize).(*lRPCTrait)
	src := bytes.NewReader(wire)
	read := func(reader func([]byte) (int, error)) int {
		msgs, err := p.ParseOnReader(reader)
		require.NoError(t, err)
		for _, pm := range msgs {
			require.Equal(t, 30000, len(pm.Message.Payloads()))
			p.FreeMessage(pm.Message)
		}
		n := len(msgs)
		p.FreeContainer(msgs)
		return n
	}
	// A header or a short read cannot trigger speculative allocation.
	require.Zero(t, read(func(dst []byte) (int, error) { return src.Read(dst[:48]) }))
	require.Equal(t, 4096, cap(p.halfBuffer))
	var received int
	for _, want := range []int{8192, 16384, 32768, 32768} {
		received += read(src.Read)
		require.Equal(t, want, cap(p.halfBuffer))
	}
	for src.Len() != 0 {
		received += read(src.Read)
	}
	require.Equal(t, 5, received)
	require.Empty(t, p.muxAssemblies)
	require.Equal(t, 32768, cap(p.halfBuffer))
}

func TestParserBatchOwnership(t *testing.T) {
	a := NewDefaultAllocator()
	first := append(a.AllocContainer(), ParserMessage{Message: message.New()})
	second := append(a.AllocContainer(), ParserMessage{Message: message.New()})
	a.FreeContainer(first)
	require.NotNil(t, second[0].Message)
	reused := a.AllocContainer()
	require.Empty(t, reused)
	require.Same(t, &first[0], &reused[:1][0])
	require.Nil(t, reused[:1][0].Message)
	a.FreeContainer(second)
	a.FreeContainer(make(container.Slice[ParserMessage], 1000))
	require.Less(t, cap(a.AllocContainer()), 1000)
}

func TestDefaultReaderKeepsBytesAcrossReadLimit(t *testing.T) {
	data := []byte("more than eight bytes")
	src := io.MultiReader(iotest.OneByteReader(bytes.NewReader(data)), iotest.ErrReader(syscall.EWOULDBLOCK))
	read := DefaultReader(src)
	dst := make([]byte, 64)
	var total int
	for total < len(data) {
		n, err := read(dst[total:])
		require.NoError(t, err)
		require.Positive(t, n)
		total += n
	}
	require.Equal(t, data, dst[:total])
}
