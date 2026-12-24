package client

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/middle/ns"
)

type testDialer struct {
	transport.ClientBuilder
	transport.ClientEngine
	dial func(*rpcctx.Context, transport.NetworkClientConfig) (transport.ConnAdapter, error)
}

func (d *testDialer) Client() transport.ClientEngine { return d }

func (d *testDialer) NewConn(ctx *rpcctx.Context, cfg transport.NetworkClientConfig) (transport.ConnAdapter, error) {
	return d.dial(ctx, cfg)
}

func newDialTestClient(n int) *Client {
	cfg := new(Config)
	WithDefault()(cfg)
	WithMuxConnectionNumber(n)(cfg)
	return &Client{cfg: cfg, logger: cfg.Logger, eHandle: cfg.ErrHandler}
}

func TestCallContextReachesDial(t *testing.T) {
	opts := []CallOption{WithAddr("peer")}
	for _, method := range []string{"Request2", "Post", "PostWithBytes", "RawCall"} {
		t.Run(method, func(t *testing.T) {
			c := newDialTestClient(1)
			ctx, cancel := rpcctx.WithTimeout(rpcctx.Background(), time.Minute)
			defer cancel()
			c.engine = &testDialer{dial: func(got *rpcctx.Context, _ transport.NetworkClientConfig) (transport.ConnAdapter, error) {
				if got != ctx {
					t.Fatal("dial did not get the original request context")
				}
				cancel()
				return nil, got.Err()
			}}
			var err error
			switch method {
			case "Request2":
				err = c.Request2("wait", opts, 1, ctx)
			case "Post":
				err = c.Post("wait", opts, ctx, "", new(string))
			case "PostWithBytes":
				_, err = c.PostWithBytes("wait", opts, ctx, nil)
			case "RawCall":
				_, err = c.RawCall("wait", opts, ctx, nil)
			}
			if !errors.Is(err, context.Canceled) || c.connCache.Len() != 0 {
				t.Fatalf("canceled dial: err=%v, pools=%d", err, c.connCache.Len())
			}
		})
	}
}

func TestExpiredCallSkipsDial(t *testing.T) {
	c := newDialTestClient(1)
	c.engine = &testDialer{dial: func(*rpcctx.Context, transport.NetworkClientConfig) (transport.ConnAdapter, error) {
		t.Fatal("dialed after the deadline")
		return nil, io.EOF
	}}
	ctx, cancel := rpcctx.WithTimeout(rpcctx.Background(), -time.Second)
	defer cancel()
	err := c.Request2("wait", []CallOption{WithAddr("peer")}, 1, ctx)
	if !errors.Is(err, context.DeadlineExceeded) || c.connCache.Len() != 0 {
		t.Fatalf("expired call: err=%v, pools=%d", err, c.connCache.Len())
	}
}

// Signal when the pool selects on this waiter's cancellation channel.
type dialWaitContext struct {
	context.Context
	waiting chan struct{}
}

func (ctx dialWaitContext) Done() <-chan struct{} {
	select {
	case ctx.waiting <- struct{}{}:
	default:
	}
	return ctx.Context.Done()
}

func waitForDial[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for dial")
		var zero T
		return zero
	}
}

func TestSharedDialCancellation(t *testing.T) {
	c := newDialTestClient(1)
	node := ns.Node{Addr: "peer"}
	started := make(chan struct{})
	var dials atomic.Int32
	c.engine = &testDialer{dial: func(ctx *rpcctx.Context, _ transport.NetworkClientConfig) (transport.ConnAdapter, error) {
		if dials.Add(1) == 1 {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return new(transport.NilConn), nil
	}}
	type result struct {
		conn *connSource
		err  error
	}
	get := func(ctx context.Context) <-chan result {
		done := make(chan result, 1)
		go func() {
			conn, err := c.takeConnSourceWithNode(rpcctx.NewContext(ctx), node)
			done <- result{conn, err}
		}()
		return done
	}
	leader, cancelLeader := context.WithCancel(context.Background())
	defer cancelLeader()
	first := get(leader)
	waitForDial(t, started)

	waiting := make(chan struct{}, 1)
	ctx, cancelWaiter := context.WithCancel(context.Background())
	defer cancelWaiter()
	second := get(dialWaitContext{ctx, waiting})
	waitForDial(t, waiting)
	cancelWaiter()
	if got := waitForDial(t, second); !errors.Is(got.err, context.Canceled) || got.conn != nil {
		t.Fatalf("canceled waiter got %v", got)
	}

	third := get(dialWaitContext{context.Background(), waiting})
	waitForDial(t, waiting)
	cancelLeader()
	if got := waitForDial(t, first); !errors.Is(got.err, context.Canceled) || got.conn != nil {
		t.Fatalf("canceled initiator got %v", got)
	}
	got := waitForDial(t, third)
	if got.err != nil || got.conn == nil || dials.Load() != 2 {
		t.Fatalf("live waiter got %v after %d dials", got, dials.Load())
	}
	if cached, err := c.takeConnSourceWithNode(rpcctx.Background(), node); err != nil || cached != got.conn {
		t.Fatal("replacement connection was not cached")
	}
}

// A peer can disconnect after OnOpen but before the dialing goroutine resumes.
func TestCloseDuringDial(t *testing.T) {
	c := newDialTestClient(1)
	c.engine = &testDialer{dial: func(*rpcctx.Context, transport.NetworkClientConfig) (transport.ConnAdapter, error) {
		conn := new(transport.NilConn)
		c.onOpen(conn)
		c.onClose(conn, io.EOF)
		return conn, nil
	}}
	if _, err := c.takeConnSourceWithNode(rpcctx.Background(), ns.Node{Addr: "localhost:9090"}); err == nil {
		t.Fatal("dial returned a closed connection")
	}
	if c.connCache.Len() != 0 {
		t.Fatal("cached a connection after OnClose")
	}
}

func TestPoolConcurrentCloseDuringDial(t *testing.T) {
	c := newDialTestClient(1)
	closed := make(chan struct{})
	c.engine = &testDialer{dial: func(*rpcctx.Context, transport.NetworkClientConfig) (transport.ConnAdapter, error) {
		conn := new(transport.NilConn)
		c.onOpen(conn)
		go func() {
			c.onClose(conn, io.EOF)
			closed <- struct{}{}
		}()
		return conn, nil
	}}
	for i := 0; i < 100; i++ {
		// Either the dial or the close may win. Once both have returned,
		// the next request must be able to dial a fresh connection.
		_, _ = c.takeConnSourceWithNode(rpcctx.Background(), ns.Node{Addr: "peer"})
		<-closed
		if c.connCache.Len() != 0 {
			t.Fatalf("attempt %d left a closed connection cached", i)
		}
	}
}

func TestIndependentPoolDials(t *testing.T) {
	c := newDialTestClient(2)
	started, unblock := make(chan struct{}), make(chan struct{})
	defer close(unblock)
	var dials atomic.Int32
	c.engine = &testDialer{dial: func(*rpcctx.Context, transport.NetworkClientConfig) (transport.ConnAdapter, error) {
		if dials.Add(1) == 1 {
			close(started)
			<-unblock
		}
		conn := new(transport.NilConn)
		c.onOpen(conn)
		return conn, nil
	}}
	get := func(addr string) <-chan *connSource {
		result := make(chan *connSource, 1)
		go func() {
			cs, _ := c.takeConnSourceWithNode(rpcctx.Background(), ns.Node{Addr: addr})
			result <- cs
		}()
		return result
	}
	wait := func(result <-chan *connSource) *connSource {
		t.Helper()
		select {
		case cs := <-result:
			if cs == nil {
				t.Fatal("dial failed")
			}
			return cs
		case <-time.After(3 * time.Second):
			t.Fatal("blocked by unrelated dial")
			return nil
		}
	}
	first := get("a")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first dial did not start")
	}
	b1 := wait(get("b"))
	if dials.Load() != 2 {
		t.Fatal("dialed slots before use")
	}
	a2 := wait(get("a"))
	b2 := wait(get("b"))
	if b1 == b2 || b1 != wait(get("b")) {
		t.Fatal("node b did not have its own rotation")
	}
	const calls = 64
	results := make([]<-chan *connSource, calls)
	for i := range results {
		results[i] = get("a")
	}
	unblock <- struct{}{}
	a1 := wait(first)
	counts := make(map[*connSource]int)
	for _, result := range results {
		counts[wait(result)]++
	}
	if dials.Load() != 4 || counts[a1] != calls/2 || counts[a2] != calls/2 {
		t.Fatalf("got %d dials, calls per connection %v", dials.Load(), counts)
	}
}

func TestPoolRetriesFailedDial(t *testing.T) {
	c := newDialTestClient(2)
	node := ns.Node{Addr: "peer"}
	dials := 0
	c.engine = &testDialer{dial: func(*rpcctx.Context, transport.NetworkClientConfig) (transport.ConnAdapter, error) {
		dials++
		if dials == 2 {
			return nil, io.EOF
		}
		conn := new(transport.NilConn)
		c.onOpen(conn)
		return conn, nil
	}}
	first, err := c.takeConnSourceWithNode(rpcctx.Background(), node)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.takeConnSourceWithNode(rpcctx.Background(), node); err == nil {
		t.Fatal("failed dial did not return an error")
	}
	if got, err := c.takeConnSourceWithNode(rpcctx.Background(), node); err != nil || got != first {
		t.Fatal("dial failure evicted the healthy connection")
	}
	if got, err := c.takeConnSourceWithNode(rpcctx.Background(), node); err != nil || got == first || dials != 3 {
		t.Fatalf("failed slot not redialed: %d dials, %v", dials, err)
	}
}
