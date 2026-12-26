package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nyan233/littlerpc/core/client"
	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/logger"
	"github.com/nyan233/littlerpc/core/middle/ns"
	"github.com/nyan233/littlerpc/core/middle/plugin"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/server"
	"github.com/nyan233/littlerpc/core/stream"
)

type watchRequest struct {
	Count int
	Size  int
	Fail  bool
}
type streamsFixture struct {
	unaryFixture
	started, stopped chan struct{}
	sent             atomic.Int64
}

func (f *streamsFixture) Watch(ctx *rpcctx.Context, out *stream.Sender[string], r *watchRequest) error {
	if r.Count < 0 {
		if f.started != nil {
			close(f.started)
		}
		<-ctx.Done()
		if f.stopped != nil {
			close(f.stopped)
		}
		return ctx.Err()
	}
	v := strings.Repeat("X", r.Size)
	for i := 0; i < r.Count; i++ {
		if r.Size == 0 {
			v = fmt.Sprint(i)
		}
		if err := out.Send(&v); err != nil {
			return err
		}
	}
	if r.Fail {
		return perror.LNewStdError(5011, "expired", 17)
	}
	return nil
}
func (f *streamsFixture) Slow(ctx *rpcctx.Context, out *stream.Sender[int], _ int) error {
	defer close(f.stopped)
	for i := 0; ; i++ {
		if i == 16 {
			close(f.started)
		}
		if err := out.Send(&i); err != nil {
			return err
		}
		f.sent.Add(1)
	}
}
func (*streamsFixture) Publish(_ *rpcctx.Context, in *stream.Receiver[int]) (int, error) {
	total := 0
	for {
		n, err := in.Recv()
		if err == io.EOF {
			return total, nil
		}
		if err != nil {
			return 0, err
		}
		total += *n
	}
}
func (*streamsFixture) Early(_ *rpcctx.Context, _ *stream.Receiver[int]) (int, error) { return 42, nil }
func (*streamsFixture) Chat(_ *rpcctx.Context, st *stream.BidiServer[int, string]) error {
	for {
		n, err := st.Recv()
		if err == io.EOF {
			last := "after half-close"
			return st.Send(&last)
		}
		if err != nil {
			return err
		}
		v := fmt.Sprint(*n)
		if err := st.Send(&v); err != nil {
			return err
		}
	}
}

func waitSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("stream signal timed out")
	}
}
func testContext(t *testing.T) *rpcctx.Context {
	ctx, cancel := rpcctx.WithTimeout(rpcctx.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestStreamWatch(t *testing.T) {
	c, _ := loopbackRPC(t, new(streamsFixture), nil)
	for _, n := range []int{0, 1, 16, 257} {
		rx := new(stream.Receiver[string])
		if err := c.OpenStream("Test.Watch", nil, testContext(t), &watchRequest{Count: n, Fail: n == 16}, rx); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < n; i++ {
			v, err := rx.Recv()
			if err != nil || *v != fmt.Sprint(i) {
				t.Fatalf("event %d: %v %v", i, v, err)
			}
		}
		_, err := rx.Recv()
		if n == 16 {
			var status perror.LErrorDesc
			if !errors.As(err, &status) || status.Code() != 5011 || status.Message() != "expired" || len(status.Mores()) != 1 {
				t.Fatal(err)
			}
		} else if err != io.EOF {
			t.Fatalf("expected EOF: %v", err)
		}
		rx.Close()
	}
}

func TestStreamPublish(t *testing.T) {
	c, _ := loopbackRPC(t, new(streamsFixture), nil)
	for _, n := range []int{0, 1, 300} {
		tx := new(stream.ClientStream[int, int])
		if err := c.OpenStream("Test.Publish", nil, testContext(t), nil, tx); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= n; i++ {
			if err := tx.Send(&i); err != nil {
				t.Fatal(err)
			}
		}
		res, err := tx.CloseAndRecv()
		if err != nil || *res != n*(n+1)/2 {
			t.Fatal(res, err)
		}
		if _, err := tx.CloseAndRecv(); !errors.Is(err, stream.ErrClosed) {
			t.Fatal(err)
		}
	}
	tx := new(stream.ClientStream[int, int])
	if err := c.OpenStream("Test.Early", nil, testContext(t), nil, tx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 32; i++ {
		if err := tx.Send(&i); err != nil {
			break
		}
	}
	if res, err := tx.CloseAndRecv(); err != nil || *res != 42 {
		t.Fatal(res, err)
	}
}

func TestStreamBidirectional(t *testing.T) {
	c, _ := loopbackRPC(t, new(streamsFixture), nil)
	ch := new(stream.BidiClient[int, string])
	if err := c.OpenStream("Test.Chat", nil, testContext(t), nil, ch); err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	sent := make(chan error, 1)
	go func() {
		for i := 0; i < 600; i++ {
			if err := ch.Send(&i); err != nil {
				sent <- err
				return
			}
		}
		sent <- ch.CloseSend()
	}()
	for i := 0; i < 600; i++ {
		if v, err := ch.Recv(); err != nil || *v != fmt.Sprint(i) {
			t.Fatal(i, v, err)
		}
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if v, err := ch.Recv(); err != nil || *v != "after half-close" {
		t.Fatal(v, err)
	}
	if _, err := ch.Recv(); err != io.EOF {
		t.Fatal(err)
	}
}

func TestStreamSlowReaderIsolation(t *testing.T) {
	f := &streamsFixture{started: make(chan struct{}), stopped: make(chan struct{})}
	c, _ := loopbackRPC(t, f, nil)
	slow := new(stream.Receiver[int])
	if err := c.OpenStream("Test.Slow", nil, rpcctx.Background(), 0, slow); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, f.started)
	var res string
	if err := c.Post("Test.Echo", nil, testContext(t), "hello", &res); err != nil || res != "hello" {
		t.Fatal(res, err)
	}
	other := new(stream.Receiver[string])
	if err := c.OpenStream("Test.Watch", nil, testContext(t), watchRequest{Count: 20, Size: 30000}, other); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if v, err := other.Recv(); err != nil || len(*v) != 30000 {
			t.Fatal(i, err)
		}
	}
	if _, err := other.Recv(); err != io.EOF {
		t.Fatal(err)
	}
	if f.sent.Load() != 16 {
		t.Fatal("window not enforced", f.sent.Load())
	}
	slow.Close()
	slow.Close()
	waitSignal(t, f.stopped)
	if _, err := slow.Recv(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestStreamLifecycle(t *testing.T) {
	for _, action := range []string{"cancel", "deadline", "disconnect", "client close"} {
		t.Run(action, func(t *testing.T) {
			f := &streamsFixture{started: make(chan struct{}), stopped: make(chan struct{})}
			c, s := loopbackRPC(t, f, nil, client.WithIdleConnTimeout(10*time.Millisecond))
			ctx, cancel := rpcctx.WithCancel(rpcctx.Background())
			if action == "deadline" {
				ctx, cancel = rpcctx.WithTimeout(rpcctx.Background(), 250*time.Millisecond)
			}
			defer cancel()
			rx := new(stream.Receiver[string])
			if err := c.OpenStream("Test.Watch", nil, ctx, watchRequest{Count: -1}, rx); err != nil {
				t.Fatal(err)
			}
			waitSignal(t, f.started)
			select {
			case <-f.stopped:
				t.Fatal("active watch retired")
			case <-time.After(40 * time.Millisecond):
			}
			want := stream.ErrConnection
			switch action {
			case "disconnect":
				if err := s.Stop(); err != nil {
					t.Fatal(err)
				}
			case "client close":
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
			case "cancel":
				cancel()
				want = context.Canceled
			case "deadline":
				want = context.DeadlineExceeded
			}
			// Cancellation must reach the handler without a pending Recv.
			waitSignal(t, f.stopped)
			if _, err := rx.Recv(); !errors.Is(err, want) {
				t.Fatalf("expected %v, got %v", want, err)
			}
		})
	}
}

type streamGate struct {
	plugin.AbstractServer
	calls atomic.Int32
	pings atomic.Int32
}

func (g *streamGate) Receive4S(_ *rpcctx.Context, m *message.Message) perror.LErrorDesc {
	if m.GetMsgType() == message.Ping {
		g.pings.Add(1)
	}
	if m.GetMsgType() == message.Call {
		g.calls.Add(1)
		if m.MetaData.Load("auth") != "pass" {
			return errorhandler.ErrPlugin
		}
	}
	return nil
}
func TestStreamAuthorizationAndModes(t *testing.T) {
	gate := new(streamGate)
	c, _ := loopbackRPC(t, new(streamsFixture), []server.Option{server.WithPlugin(gate)})
	ctx := testContext(t)
	if err := c.OpenStream("Test.Watch", nil, ctx, watchRequest{}, new(stream.Receiver[string])); err == nil {
		t.Fatal("missing auth")
	}
	ctx.Header.Store("auth", "pass")
	ctx.Header.Store("stream-mode", "3")
	ctx.Header.Store("stream-bytes", "1")
	rx := new(stream.Receiver[string])
	if err := c.OpenStream("Test.Watch", nil, ctx, watchRequest{Count: 25}, rx); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := rx.Recv(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if gate.calls.Load() != 2 {
		t.Fatal(gate.calls.Load())
	}
	for _, name := range []string{"Test.Echo", "Test.Publish", "Test.Chat", "Test.NoSuchMethod"} {
		if err := c.OpenStream(name, nil, ctx, watchRequest{}, new(stream.Receiver[string])); err == nil {
			t.Fatal(name)
		}
	}
	var res string
	if err := c.Post("Test.Watch", nil, ctx, watchRequest{}, &res); err == nil {
		t.Fatal("unary invoked stream")
	}
	for _, opt := range []client.CallOption{client.WithCallJsonRpc2(), client.WithCallPacker("gzip")} {
		if err := c.OpenStream("Test.Watch", []client.CallOption{opt}, ctx, watchRequest{}, new(stream.Receiver[string])); err == nil {
			t.Fatal("unsupported options accepted")
		}
	}
}

func TestStreamIdleHeartbeat(t *testing.T) {
	gate := new(streamGate)
	f := &streamsFixture{started: make(chan struct{}), stopped: make(chan struct{})}
	c, _ := loopbackRPC(t, f, []server.Option{server.WithPlugin(gate), server.WithKeepAlive(true, 300*time.Millisecond)}, client.WithKeepAlive(120*time.Millisecond))
	ctx := testContext(t)
	ctx.Header.Store("auth", "pass")
	rx := new(stream.Receiver[string])
	if err := c.OpenStream("Test.Watch", nil, ctx, watchRequest{Count: -1}, rx); err != nil {
		t.Fatal(err)
	}
	defer rx.Close()
	waitSignal(t, f.started)
	select {
	case <-f.stopped:
		t.Fatal("heartbeat did not keep watch alive")
	case <-time.After(500 * time.Millisecond):
	}
	if gate.pings.Load() < 3 {
		t.Fatalf("received %d pings", gate.pings.Load())
	}
	rx.Close()
	waitSignal(t, f.stopped)
}

func TestStreamMissingPong(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	// A TCP peer that reads but never responds to OPEN or Ping.
	go func() {
		if conn, err := l.Accept(); err == nil {
			defer conn.Close()
			_, _ = io.Copy(io.Discard, conn)
		}
	}()
	c, err := client.New(client.WithNsStorage(ns.NewFixedStorage([]string{l.Addr().String()})), client.WithKeepAlive(100*time.Millisecond), client.WithCustomLogger(logger.NilLogger{}))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	err = c.OpenStream("Test.Watch", nil, testContext(t), watchRequest{}, new(stream.Receiver[int]))
	if !errors.Is(err, stream.ErrConnection) {
		t.Fatal(err)
	}
}

type streamClientHooks struct {
	plugin.AbstractClient
	sent, received atomic.Int32
	completed      chan error
}

func (p *streamClientHooks) AfterSend4C(_ *rpcctx.Context, m *message.Message, _ perror.LErrorDesc) perror.LErrorDesc {
	if m.GetMsgType() == message.Call {
		p.sent.Add(1)
	}
	return nil
}
func (p *streamClientHooks) Receive4C(_ *rpcctx.Context, m *message.Message, _ perror.LErrorDesc) perror.LErrorDesc {
	if m.GetMsgType() == message.Return {
		p.received.Add(1)
	}
	return nil
}
func (p *streamClientHooks) AfterReceive4C(_ *rpcctx.Context, _ any, err perror.LErrorDesc) perror.LErrorDesc {
	p.completed <- err
	return nil
}

func TestStreamRepeatedCallsAndHooks(t *testing.T) {
	hooks := &streamClientHooks{completed: make(chan error, 128)}
	c, _ := loopbackRPC(t, new(streamsFixture), nil, client.WithPlugin(hooks))
	ctx := testContext(t)
	for i := 0; i < 100; i++ {
		rx := new(stream.Receiver[string])
		if err := c.OpenStream("Test.Watch", nil, ctx, watchRequest{Count: 1}, rx); err != nil {
			t.Fatal(i, err)
		}
		if _, err := rx.Recv(); err != nil {
			t.Fatal(err)
		}
		if _, err := rx.Recv(); err != io.EOF {
			t.Fatal(err)
		}
		if err := c.OpenStream("Test.Watch", nil, ctx, watchRequest{}, rx); !errors.Is(err, stream.ErrEndpoint) {
			t.Fatal(err)
		}
		select {
		case err := <-hooks.completed:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := c.OpenStream("Test.Missing", nil, ctx, watchRequest{}, new(stream.Receiver[string])); err == nil {
		t.Fatal("accepted missing method")
	}
	if hooks.sent.Load() != 101 || hooks.received.Load() != 101 || len(hooks.completed) != 1 || <-hooks.completed == nil {
		t.Fatal("incorrect lifecycle hook counts", hooks.sent.Load(), hooks.received.Load())
	}
}

func TestStreamOversizeAndRecovery(t *testing.T) {
	t.Run("NoMux", func(t *testing.T) { testStreamSizeLimit(t, client.WithNoMuxWriter()) })
	t.Run("Mux", func(t *testing.T) { testStreamSizeLimit(t, client.WithMuxWriter()) })
}

func testStreamSizeLimit(t *testing.T, writer client.Option) {
	// 17 bytes of envelope, two argument lengths, the ID and JSON quotes.
	const maxString = 32*1024 - 17 - 2*4 - 8 - 2
	c, _ := loopbackRPC(t, new(streamsFixture), nil, writer)
	ctx := testContext(t)
	rx := new(stream.Receiver[string])
	if err := c.OpenStream("Test.Watch", nil, ctx, watchRequest{Count: 1, Size: maxString + 1}, rx); err != nil {
		t.Fatal(err)
	}
	if _, err := rx.Recv(); !errors.Is(err, stream.ErrTooLarge) {
		t.Fatal(err)
	}
	ch := new(stream.BidiClient[string, string])
	if err := c.OpenStream("Test.BidiEcho", nil, ctx, nil, ch); err != nil {
		t.Fatal(err)
	}
	// A full-size DATA consumes exactly half the window. Repeated echoes
	// require both peers to return the credit, including the ID overhead.
	value := strings.Repeat("x", maxString)
	for i := 0; i < 3; i++ {
		if err := ch.Send(&value); err != nil {
			t.Fatal(err)
		}
		if v, err := ch.Recv(); err != nil || *v != value {
			t.Fatal("full-size DATA", err)
		}
	}
	value += "x"
	if err := ch.Send(&value); !errors.Is(err, stream.ErrTooLarge) {
		t.Fatal(err)
	}
	var output string
	if err := c.Post("Test.Echo", nil, ctx, "ok", &output); err != nil || output != "ok" {
		t.Fatal(output, err)
	}
}
