package msgparser

import (
	"io"
	"testing"
	"time"

	"github.com/nyan233/littlerpc/core/container"
	message2 "github.com/nyan233/littlerpc/core/protocol/message"
	mux2 "github.com/nyan233/littlerpc/core/protocol/message/mux"
)

func BenchmarkParserMuxVsNoMux(b *testing.B) {
	cases := []struct {
		name         string
		payloadSize  int
		messageCount int
	}{
		{name: "single-block", payloadSize: 256, messageCount: 128},
		{name: "multi-block", payloadSize: 16 << 10, messageCount: 32},
	}

	for _, tc := range cases {
		tc := tc
		noMuxWire, muxWire := buildBenchmarkWire(tc.payloadSize, tc.messageCount)
		b.Run(tc.name, func(b *testing.B) {
			b.Run("no-mux", func(b *testing.B) {
				benchmarkParseWire(b, noMuxWire, tc.messageCount)
			})
			b.Run("mux", func(b *testing.B) {
				benchmarkParseWire(b, muxWire, tc.messageCount)
			})
		})
	}
}

func benchmarkParseWire(b *testing.B, wire []byte, messageCount int) {
	b.Helper()

	parser := NewLRPCTrait(NewAllocTorForUnitTest(), MaxBufferSize*32)
	b.SetBytes(int64(len(wire)))
	b.ReportAllocs()
	b.ResetTimer()
	var elapsed time.Duration
	start := time.Now()

	for i := 0; i < b.N; i++ {
		messages, err := parser.ParseOnReader(func(dst []byte) (int, error) {
			return copy(dst, wire), io.EOF
		})
		if err != nil {
			b.Fatal(err)
		}
		if len(messages) != messageCount {
			b.Fatalf("parsed %d messages, want %d", len(messages), messageCount)
		}

		elapsed += time.Since(start)
		b.StopTimer()
		for _, msg := range messages {
			parser.FreeMessage(msg.Message)
		}
		parser.FreeContainer(messages)
		b.StartTimer()
		start = time.Now()
	}

	b.StopTimer()
	b.ReportMetric(float64(messageCount)*float64(b.N)/elapsed.Seconds(), "messages/s")
}

func buildBenchmarkWire(payloadSize, messageCount int) ([]byte, []byte) {
	noMuxWire := make([]byte, 0, messageCount*(payloadSize+256))
	muxWire := make([]byte, 0, messageCount*(payloadSize+512))
	payload := make([]byte, payloadSize)
	for i := range payload {
		payload[i] = byte('a' + i%26)
	}

	for i := 0; i < messageCount; i++ {
		msg := message2.New()
		msg.SetMsgId(uint64(i + 1))
		msg.SetMsgType(message2.Call)
		msg.SetServiceName("BenchmarkService.Echo")
		msg.MetaData.Store(message2.CodecScheme, message2.DefaultCodec)
		msg.AppendPayloads(payload)

		var raw container.Slice[byte]
		if err := message2.Marshal(msg, &raw); err != nil {
			panic(err)
		}
		noMuxWire = append(noMuxWire, raw...)

		for len(raw) > 0 {
			payloadLength := len(raw)
			if payloadLength > mux2.MaxPayloadSizeOnMux {
				payloadLength = mux2.MaxPayloadSizeOnMux
			}
			block := mux2.Block{
				Flags:    mux2.Enabled,
				StreamId: uint32(i + 1),
				MsgId:    msg.GetMsgId(),
			}
			block.SetPayloads(raw[:payloadLength])
			mux2.Marshal(&block, (*container.Slice[byte])(&muxWire))
			raw = raw[payloadLength:]
		}
	}
	return noMuxWire, muxWire
}
