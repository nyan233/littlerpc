package client

import (
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/middle/ns"
)

type testDialer struct {
	transport.ClientBuilder
	transport.ClientEngine
	dial func(transport.NetworkClientConfig) (transport.ConnAdapter, error)
}

func (d *testDialer) Client() transport.ClientEngine { return d }

func (d *testDialer) NewConn(cfg transport.NetworkClientConfig) (transport.ConnAdapter, error) {
	return d.dial(cfg)
}

func newDialTestClient(n int) *Client {
	cfg := new(Config)
	WithDefault()(cfg)
	WithMuxConnectionNumber(n)(cfg)
	return &Client{cfg: cfg, logger: cfg.Logger, eHandle: cfg.ErrHandler}
}

// A peer can disconnect after OnOpen but before the dialing goroutine resumes.
func TestCloseDuringDial(t *testing.T) {
	c := newDialTestClient(1)
	c.engine = &testDialer{dial: func(transport.NetworkClientConfig) (transport.ConnAdapter, error) {
		conn := new(transport.NilConn)
		c.onOpen(conn)
		c.onClose(conn, io.EOF)
		return conn, nil
	}}
	if _, err := c.takeConnSourceWithNode(ns.Node{Addr: "localhost:9090"}); err == nil {
		t.Fatal("dial returned a closed connection")
	}
	if c.connCache.Len() != 0 {
		t.Fatal("cached a connection after OnClose")
	}
}

func TestPoolConcurrentCloseDuringDial(t *testing.T) {
	c := newDialTestClient(1)
	closed := make(chan struct{})
	c.engine = &testDialer{dial: func(transport.NetworkClientConfig) (transport.ConnAdapter, error) {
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
		_, _ = c.takeConnSourceWithNode(ns.Node{Addr: "peer"})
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
	c.engine = &testDialer{dial: func(transport.NetworkClientConfig) (transport.ConnAdapter, error) {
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
			cs, _ := c.takeConnSourceWithNode(ns.Node{Addr: addr})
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
	c.engine = &testDialer{dial: func(transport.NetworkClientConfig) (transport.ConnAdapter, error) {
		dials++
		if dials == 2 {
			return nil, io.EOF
		}
		conn := new(transport.NilConn)
		c.onOpen(conn)
		return conn, nil
	}}
	first, err := c.takeConnSourceWithNode(node)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.takeConnSourceWithNode(node); err == nil {
		t.Fatal("failed dial did not return an error")
	}
	if got, err := c.takeConnSourceWithNode(node); err != nil || got != first {
		t.Fatal("dial failure evicted the healthy connection")
	}
	if got, err := c.takeConnSourceWithNode(node); err != nil || got == first || dials != 3 {
		t.Fatalf("failed slot not redialed: %d dials, %v", dials, err)
	}
}
