package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/nyan233/littlerpc/core/client"
	"github.com/nyan233/littlerpc/core/common/msgparser"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/protocol/message/mux"
	"github.com/nyan233/littlerpc/core/server"
	"github.com/nyan233/littlerpc/core/stream"
)

// Capture the actual input on both peers after transport reassembly, before
// dispatch or plugins can strip the stream argument or recycle the message.
type wireTrace struct {
	mu     sync.Mutex
	frames []wireFrame
}

type wireFrame struct {
	header, typ byte
	mid, sid    uint64
	args        [][]byte
}

type tracingParser struct {
	msgparser.Parser
	trace *wireTrace
}

func (tr *wireTrace) parser(a msgparser.Allocator, n uint32) msgparser.Parser {
	return tracingParser{msgparser.NewLRPCTrait(a, n), tr}
}
func (p tracingParser) Parse(data []byte) ([]msgparser.ParserMessage, error) {
	return p.capture(p.Parser.Parse(data))
}
func (p tracingParser) ParseOnReader(read func([]byte) (int, error)) ([]msgparser.ParserMessage, error) {
	return p.capture(p.Parser.ParseOnReader(read))
}
func (p tracingParser) capture(batch []msgparser.ParserMessage, err error) ([]msgparser.ParserMessage, error) {
	p.trace.mu.Lock()
	defer p.trace.mu.Unlock()
	for _, pm := range batch {
		m := pm.Message
		if !stream.IsFrame(m.GetMsgType()) {
			continue
		}
		f := wireFrame{header: pm.Header, typ: m.GetMsgType(), mid: m.GetMsgId()}
		for iter := m.PayloadsIterator(); iter.Next(); {
			f.args = append(f.args, append([]byte(nil), iter.Take()...))
		}
		if len(f.args) > 0 && len(f.args[0]) == 8 {
			f.sid = binary.BigEndian.Uint64(f.args[0])
		}
		p.trace.frames = append(p.trace.frames, f)
	}
	return batch, err
}

func TestStreamWireIDsAndFraming(t *testing.T) {
	for _, defaultMux := range []bool{false, true} {
		name, writer, override := "nomux", client.WithNoMuxWriter(), client.WithCallLRPCMuxWriter()
		first, second := byte(message.MagicNumber), byte(mux.Enabled)
		if defaultMux {
			name, writer, override = "mux", client.WithMuxWriter(), client.WithCallLRPCNoMuxWriter()
			first, second = second, first
		}
		t.Run(name, func(t *testing.T) {
			tr := new(wireTrace)
			c, _ := loopbackRPC(t, new(streamsFixture), []server.Option{func(cfg *server.Config) { cfg.ParserFactory = tr.parser }},
				writer, func(cfg *client.Config) { cfg.ParserFactory = tr.parser })
			ctx := testContext(t)
			var streams [2]stream.BidiClient[string, string]
			for i := range streams {
				var opts []client.CallOption
				if i == 1 {
					opts = []client.CallOption{override}
				}
				if err := c.OpenStream("Test.BidiEcho", opts, ctx, nil, &streams[i]); err != nil {
					t.Fatal(err)
				}
				defer streams[i].Close()
			}
			// Each DATA spans many Mux blocks and forces a byte-window update
			// after two messages. Interleave the two calls on one socket.
			body := strings.Repeat("x", 30000)
			for round := 0; round < 5; round++ {
				for i := range streams {
					if err := streams[i].Send(&body); err != nil {
						t.Fatal(err)
					}
				}
				for i := range streams {
					v, err := streams[i].Recv()
					if err != nil || *v != body {
						t.Fatalf("echo %d/%d: %v", round, i, err)
					}
				}
			}
			for i := range streams {
				if err := streams[i].CloseSend(); err != nil {
					t.Fatal(err)
				}
				if _, err := streams[i].Recv(); err != io.EOF {
					t.Fatal(err)
				}
			}
			var echo string
			if err := c.Post("Test.Echo", nil, ctx, "ok", &echo); err != nil || echo != "ok" {
				t.Fatal(echo, err)
			}

			tr.mu.Lock()
			defer tr.mu.Unlock()
			seen := make(map[uint64]bool)
			counts := make(map[uint64]map[byte]int)
			var opens int
			for _, f := range tr.frames {
				if f.mid == 0 || seen[f.mid] || f.mid == ^uint64(0) {
					t.Fatalf("invalid or reused MsgId %d", f.mid)
				}
				seen[f.mid] = true
				if f.typ == 0x40 {
					opens++
				}
				if f.sid < 1 || f.sid > 2 || f.header != []byte{first, second}[f.sid-1] {
					t.Fatalf("unexpected framing or stream ID: header=%x sid=%d type=%x", f.header, f.sid, f.typ)
				}
				if counts[f.sid] == nil {
					counts[f.sid] = map[byte]int{}
				}
				counts[f.sid][f.typ]++
				switch f.typ {
				case 0x42:
					var value string
					if len(f.args) != 2 || json.Unmarshal(f.args[1], &value) != nil || value != body {
						t.Fatal("invalid DATA argument")
					}
				case 0x43:
					if len(f.args) != 2 || len(f.args[1]) != 8 || binary.BigEndian.Uint32(f.args[1]) != 2 || binary.BigEndian.Uint32(f.args[1][4:]) != 2*(33+30002) {
						t.Fatalf("invalid WINDOW %v", f.args)
					}
				default:
					if len(f.args) != 1 {
						t.Fatalf("extra control argument: %x", f.typ)
					}
				}
			}
			if opens != 2 || len(counts) != 2 {
				t.Fatal(opens, counts)
			}
			for _, c := range counts {
				if c[0x40] != 1 || c[0x41] != 1 || c[0x42] != 10 || c[0x43] != 4 || c[0x44] != 1 || c[0x4e] != 1 {
					t.Fatalf("unexpected frame counts: %v", c)
				}
			}
		})
	}
}
