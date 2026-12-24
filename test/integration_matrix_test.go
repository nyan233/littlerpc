package main

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nyan233/littlerpc/core/client"
	context2 "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/logger"
	"github.com/nyan233/littlerpc/core/common/msgparser"
	"github.com/nyan233/littlerpc/core/common/msgwriter"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/middle/ns"
	"github.com/nyan233/littlerpc/core/middle/plugin"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
	server2 "github.com/nyan233/littlerpc/core/server"
)

const (
	integrationServiceName = "IntegrationMatrix"
	integrationCallTimeout = 3 * time.Second
)

type integrationMatrixService struct{}

func (s *integrationMatrixService) Echo(_ *context2.Context, value string) (string, error) {
	return value, nil
}

func (s *integrationMatrixService) EchoBytes(_ *context2.Context, value []byte) ([]byte, error) {
	return value, nil
}

func (s *integrationMatrixService) Add(_ *context2.Context, a, b int64) (int64, error) {
	return a + b, nil
}

func (s *integrationMatrixService) Peer(ctx *context2.Context, _ string) (string, error) {
	return ctx.RemoteAddr.String(), nil
}

func (s *integrationMatrixService) SlowPeer(ctx *context2.Context, delay time.Duration) (string, error) {
	time.Sleep(delay)
	return ctx.RemoteAddr.String(), nil
}

func integrationPeer(t *testing.T, c *client.Client) string {
	t.Helper()
	var p string
	if err := requestWithTimeout(c, integrationServiceName+".Peer", 2, context2.Background(), "", &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClientConnectionsPerNode(t *testing.T) {
	addr := integrationTCPAddress(t)
	startIntegrationServer(t, transport.DDIOTCP, addr)
	for _, tc := range []struct {
		name string
		opts []client.Option
		want int
	}{
		{"default", nil, 1},
		{"zero", []client.Option{client.WithMuxConnectionNumber(0)}, 1},
		{"negative", []client.Option{client.WithMuxConnectionNumber(-2)}, 1},
		{"three", []client.Option{client.WithMuxConnectionNumber(3)}, 3},
		{"disabled", []client.Option{client.WithMuxConnectionNumber(3), client.WithMuxConnection(false)}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var opened atomic.Int32
			countParsers := func(cfg *client.Config) {
				factory := cfg.ParserFactory
				cfg.ParserFactory = func(a msgparser.Allocator, size uint32) msgparser.Parser {
					opened.Add(1)
					return factory(a, size)
				}
			}
			c, err := client.New(append(tc.opts, client.WithNsStorage(ns.NewFixedStorage([]string{addr})), countParsers)...)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if opened.Load() != 0 {
				t.Fatal("dialed before the first request")
			}
			first := make([]string, tc.want)
			seen := make(map[string]bool)
			ctx, cancel := context2.WithTimeout(context2.Background(), integrationCallTimeout)
			defer cancel()
			const method = integrationServiceName + ".Peer"
			for i := 0; i < 3*tc.want; i++ {
				var peer string
				switch i % 3 {
				case 0:
					err = c.Request2(method, nil, 2, ctx, "", &peer)
				case 1:
					err = c.Post(method, []client.CallOption{client.WithAddr(addr)}, ctx, "", &peer)
				case 2:
					var replies [][]byte
					replies, err = c.RawCall(method, nil, ctx, [][]byte{[]byte(`""`)})
					if err == nil && len(replies) == 1 {
						peer, err = strconv.Unquote(string(replies[0]))
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				if i < tc.want {
					if peer == "" || seen[peer] {
						t.Fatalf("call %d: expected a new peer, got %q", i, peer)
					}
					first[i], seen[peer] = peer, true
				} else if peer != first[i%tc.want] {
					t.Fatalf("call %d: got %q, expected rotation through %v", i, peer, first)
				}
				if n := int(opened.Load()); n != len(seen) {
					t.Fatalf("created %d parsers for %d active peers", n, len(seen))
				}
			}
		})
	}
}

// Drop one request after its waiter is bound, so its return guarantees
// the close event was processed before the next call.
type disconnectWriter struct {
	msgwriter.Writer
	drop atomic.Bool
}

func (w *disconnectWriter) Write(arg msgwriter.Argument, header byte) perror.LErrorDesc {
	if w.drop.Swap(false) {
		_ = arg.Conn.Close()
		return nil
	}
	return w.Writer.Write(arg, header)
}

func TestClientPoolDisconnect(t *testing.T) {
	addr := integrationTCPAddress(t)
	startIntegrationServer(t, transport.DDIOTCP, addr)
	w := &disconnectWriter{Writer: msgwriter.NewLRPCNoMux()}
	c := newIntegrationClient(t, transport.DDIOTCP, addr,
		client.WithMuxConnectionNumber(2), client.WithMessageWriter(w))
	peer := func() string { return integrationPeer(t, c) }
	first, second := peer(), peer()
	w.drop.Store(true)
	var reply string
	err := requestWithTimeout(c, integrationServiceName+".Peer", 2, context2.Background(), "", &reply)
	if desc, ok := err.(perror.LErrorDesc); !ok || desc.Code() != perror.ConnectionErr {
		t.Fatalf("wanted a connection error for the interrupted call, got %v", err)
	}
	if got := peer(); got != second {
		t.Fatalf("healthy peer changed from %q to %q", second, got)
	}
	replacement := peer()
	if replacement == first || replacement == second || peer() != second || peer() != replacement {
		t.Fatalf("expected replacement and healthy peer to rotate, got %q, %q, %q", first, second, replacement)
	}
}

type peerCloses struct {
	plugin.AbstractServer
	closed chan struct{}
}

func (p *peerCloses) Event4S(event plugin.Event) bool {
	if event == plugin.OnClose {
		p.closed <- struct{}{}
	}
	return true
}

func (p *peerCloses) wait(t *testing.T) {
	t.Helper()
	select {
	case <-p.closed:
	case <-time.After(integrationCallTimeout):
		t.Fatal("server did not observe a connection close")
	}
}

func TestClientIdlePool(t *testing.T) {
	for _, network := range []string{transport.DDIOTCP, transport.DDIOUDS} {
		t.Run(network, func(t *testing.T) {
			addr := integrationAddress(t, network)
			peers := &peerCloses{closed: make(chan struct{}, 8)}
			startIntegrationServer(t, network, addr, server2.WithPlugin(peers))
			peers.wait(t) // waitForIntegrationServer's probe
			c := newIntegrationClient(t, network, addr,
				client.WithMuxConnectionNumber(2), client.WithIdleConnTimeout(60*time.Millisecond))
			assertIntegrationEcho(t, c, "one")
			assertIntegrationEcho(t, c, "two")
			// Both physical connections should disappear without any new calls.
			peers.wait(t)
			peers.wait(t)
			assertIntegrationEcho(t, c, "reconnected")
		})
	}
}

func TestClientIdleWhileAwaitingReply(t *testing.T) {
	const timeout = 100 * time.Millisecond
	addr := integrationTCPAddress(t)
	peers := &peerCloses{closed: make(chan struct{}, 8)}
	startIntegrationServer(t, transport.DDIOTCP, addr, server2.WithPlugin(peers))
	peers.wait(t)
	c := newIntegrationClient(t, transport.DDIOTCP, addr,
		client.WithMuxConnectionNumber(2), client.WithIdleConnTimeout(timeout))
	// Arm both timers, then reuse the first connection for a slow request.
	first := integrationPeer(t, c)
	assertIntegrationEcho(t, c, "other connection")
	var slow string
	if err := requestWithTimeout(c, integrationServiceName+".SlowPeer", 2, context2.Background(), 3*timeout, &slow); err != nil {
		t.Fatal(err)
	}
	if slow != first {
		t.Fatalf("expected to reuse %s, got %s", first, slow)
	}
	peers.wait(t) // the idle sibling
	select {
	case <-peers.closed:
		t.Fatal("slow request did not get a fresh idle interval after its reply")
	case <-time.After(timeout / 3):
	}
	peers.wait(t) // the first connection is now idle, too
}

func TestClientIdleTimeoutDisabled(t *testing.T) {
	addr := integrationTCPAddress(t)
	startIntegrationServer(t, transport.DDIOTCP, addr)
	c := newIntegrationClient(t, transport.DDIOTCP, addr,
		client.WithMuxConnectionNumber(1), client.WithIdleConnTimeout(0))
	first := integrationPeer(t, c)
	time.Sleep(100 * time.Millisecond)
	next := integrationPeer(t, c)
	if first != next {
		t.Fatalf("idle timeout disabled, peer changed from %s to %s", first, next)
	}
}

type pauseBeforeSend struct {
	plugin.AbstractClient
	started chan struct{}
	resume  chan struct{}
}

func (p *pauseBeforeSend) Request4C(_ *context2.Context, _ any, m *message.Message) perror.LErrorDesc {
	if m.GetServiceName() == integrationServiceName+".Peer" {
		close(p.started)
		<-p.resume
	}
	return nil
}

func TestClientIdleDuringRequestSetup(t *testing.T) {
	const timeout = 60 * time.Millisecond
	addr := integrationTCPAddress(t)
	peers := &peerCloses{closed: make(chan struct{}, 8)}
	startIntegrationServer(t, transport.DDIOTCP, addr, server2.WithPlugin(peers))
	peers.wait(t)
	pause := &pauseBeforeSend{started: make(chan struct{}), resume: make(chan struct{})}
	c := newIntegrationClient(t, transport.DDIOTCP, addr, client.WithMuxConnectionNumber(1),
		client.WithIdleConnTimeout(timeout), client.WithPlugin(pause))
	assertIntegrationEcho(t, c, "warm up")
	done := make(chan error, 1)
	go func() {
		var peer string
		done <- c.Post(integrationServiceName+".Peer", nil, context2.Background(), "", &peer)
	}()
	select {
	case <-pause.started:
	case <-time.After(integrationCallTimeout):
		close(pause.resume)
		t.Fatal("request did not reach the plugin")
	}
	// This call completes while the first has selected the same connection
	// but has not registered a response waiter yet.
	assertIntegrationEcho(t, c, "overlap")
	select {
	case <-peers.closed:
		t.Error("connection closed while a call was preparing its request")
	case <-time.After(2 * timeout):
	}
	close(pause.resume)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(integrationCallTimeout):
		t.Fatal("paused call did not complete")
	}
	peers.wait(t)
}

func integrationAddress(t *testing.T, network string) string {
	t.Helper()
	if network == transport.DDIOUDS {
		if runtime.GOOS == "windows" {
			t.Skip("ddio does not support Unix domain sockets on Windows")
		}
		return integrationUnixAddress(t)
	}
	return integrationTCPAddress(t)
}

func TestIntegrationTransportMatrix(t *testing.T) {
	modes := []struct {
		name   string
		option client.Option
	}{
		{name: "no-mux", option: client.WithNoMuxWriter()},
		{name: "mux", option: client.WithMuxWriter()},
	}

	for _, network := range []string{transport.DDIOTCP, transport.DDIOUDS} {
		for _, mode := range modes {
			t.Run(network+"/"+mode.name, func(t *testing.T) {
				address := integrationAddress(t, network)
				startIntegrationServer(t, network, address)
				exerciseIntegrationProtocol(t, network, address, mode.option)
			})
		}
	}
}

func TestUnregisteredTransport(t *testing.T) {
	const scheme = "not-registered"
	if _, err := client.New(client.WithNetWork(scheme)); err == nil || !strings.Contains(err.Error(), scheme) {
		t.Fatalf("expected client transport error for %q, got %v", scheme, err)
	}
	s := server2.New(server2.WithNetwork(scheme))
	if err := s.Service(); err == nil || !strings.Contains(err.Error(), scheme) {
		t.Fatalf("expected server transport error for %q, got %v", scheme, err)
	}
}

type readerOnlyParser struct{ msgparser.Parser }

func (p readerOnlyParser) Parse([]byte) ([]msgparser.ParserMessage, error) {
	return nil, fmt.Errorf("expected ParseOnReader for the built-in transport")
}

func TestIntegrationOnRead(t *testing.T) {
	factory := func(alloc msgparser.Allocator, size uint32) msgparser.Parser {
		return readerOnlyParser{msgparser.NewLRPCTrait(alloc, size)}
	}
	for _, network := range []string{transport.DDIOTCP, transport.DDIOUDS} {
		t.Run(network, func(t *testing.T) {
			address := integrationAddress(t, network)
			startIntegrationServer(t, network, address, server2.WithReadBufferSize(1),
				func(cfg *server2.Config) { cfg.ParserFactory = factory })
			c := newIntegrationClient(t, network, address,
				func(cfg *client.Config) { cfg.ParserFactory = factory })
			assertIntegrationEcho(t, c, "first")
			assertIntegrationLargeEcho(t, c, strings.Repeat("a", 32<<10))
			assertIntegrationEcho(t, c, "last")
		})
	}
}

func integrationUnixAddress(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "lrpc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "rpc.sock")
}

func TestIntegrationGzip(t *testing.T) {
	modes := []struct {
		name   string
		option client.Option
	}{
		{name: "no-mux", option: client.WithNoMuxWriter()},
		{name: "mux", option: client.WithMuxWriter()},
	}

	for _, mode := range modes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			address := integrationTCPAddress(t)
			startIntegrationServer(t, transport.DDIOTCP, address)
			exerciseIntegrationProtocol(
				t,
				transport.DDIOTCP,
				address,
				mode.option,
				client.WithPacker("gzip"),
			)

			c := newIntegrationClient(
				t,
				transport.DDIOTCP,
				address,
				mode.option,
				client.WithPacker("gzip"),
			)
			assertIntegrationBytesEcho(t, c, integrationIncompressibleBytes(32<<10))
		})
	}
}

func TestIntegrationMuxFragmentBoundary(t *testing.T) {
	address := integrationTCPAddress(t)
	startIntegrationServer(t, transport.DDIOTCP, address)

	cases := []struct {
		name string
		size int
	}{
		{name: "single-block", size: 800},
		{name: "multi-block", size: 1600},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			c := newIntegrationClient(t, transport.DDIOTCP, address, client.WithMuxWriter())
			assertIntegrationLargeEcho(t, c, strings.Repeat("m", tc.size))
		})
	}
}

func TestIntegrationJSONRPC2(t *testing.T) {
	address := integrationTCPAddress(t)
	startIntegrationServer(t, transport.DDIOTCP, address)
	c := newIntegrationClient(
		t,
		transport.DDIOTCP,
		address,
		client.WithJsonRpc2Writer(),
	)

	assertIntegrationEcho(t, c, "json-rpc2")
	replies, err := c.RawCall(integrationServiceName+".Add", nil, context2.Background(), [][]byte{[]byte("19"), []byte("23")})
	if err != nil || len(replies) != 1 || string(replies[0]) != "42" {
		t.Fatalf("RawCall Add = %v, %v, want [42], nil", replies, err)
	}
	assertIntegrationAdd(t, c, 21, 21, 42)

	cLarge := newIntegrationClient(
		t,
		transport.DDIOTCP,
		address,
		client.WithJsonRpc2Writer(),
	)
	large := strings.Repeat("json-rpc2-large-payload-", 2048)
	assertIntegrationLargeEcho(t, cLarge, large)

	cConcurrent := newIntegrationClient(
		t,
		transport.DDIOTCP,
		address,
		client.WithJsonRpc2Writer(),
	)
	assertIntegrationConcurrentEcho(t, cConcurrent)
}

func exerciseIntegrationProtocol(
	t *testing.T,
	network string,
	address string,
	options ...client.Option,
) {
	t.Helper()

	c := newIntegrationClient(t, network, address, options...)
	assertIntegrationEcho(t, c, "small request")
	assertIntegrationAdd(t, c, 20, 22, 42)

	cLarge := newIntegrationClient(t, network, address, options...)
	large := bytes.Repeat([]byte("0123456789abcdef"), 4096)
	assertIntegrationBytesEcho(t, cLarge, large)

	cConcurrent := newIntegrationClient(t, network, address, options...)
	assertIntegrationConcurrentEcho(t, cConcurrent)
}

func assertIntegrationEcho(t *testing.T, c *client.Client, input string) {
	t.Helper()

	ctx := context2.Background()
	var result string
	if err := requestWithTimeout(c, integrationServiceName+".Echo", 2, ctx, input, &result); err != nil {
		t.Errorf("Echo failed: %v", err)
		return
	}
	if result != input {
		t.Errorf("Echo returned %q, want %q", result, input)
	}
}

func assertIntegrationLargeEcho(t *testing.T, c *client.Client, input string) {
	t.Helper()

	ctx := context2.Background()
	var result string
	if err := requestWithTimeout(c, integrationServiceName+".Echo", 2, ctx, input, &result); err != nil {
		t.Errorf("large Echo failed: %v", err)
		return
	}
	if result != input {
		t.Errorf("large Echo returned %d bytes, want %d", len(result), len(input))
	}
}

func assertIntegrationBytesEcho(t *testing.T, c *client.Client, input []byte) {
	t.Helper()

	ctx := context2.Background()
	var result []byte
	if err := requestWithTimeout(c, integrationServiceName+".EchoBytes", 2, ctx, input, &result); err != nil {
		t.Errorf("EchoBytes failed: %v", err)
		return
	}
	if !bytes.Equal(result, input) {
		t.Errorf("EchoBytes returned %d bytes, want %d", len(result), len(input))
	}
}

func assertIntegrationAdd(t *testing.T, c *client.Client, a, b, want int64) {
	t.Helper()

	ctx := context2.Background()
	var result int64
	if err := requestWithTimeout(c, integrationServiceName+".Add", 3, ctx, a, b, &result); err != nil {
		t.Errorf("Add failed: %v", err)
		return
	}
	if result != want {
		t.Errorf("Add returned %d, want %d", result, want)
	}
}

func assertIntegrationConcurrentEcho(t *testing.T, c *client.Client) {
	t.Helper()

	const (
		workers     = 6
		callsPerJob = 2
	)

	var wg sync.WaitGroup
	errCh := make(chan error, workers*callsPerJob)
	for worker := 0; worker < workers; worker++ {
		worker := worker
		wg.Add(1)
		go func() {
			defer wg.Done()
			for call := 0; call < callsPerJob; call++ {
				input := fmt.Sprintf("worker-%02d/call-%02d/", worker, call) +
					strings.Repeat(strconv.Itoa(worker), 256)
				ctx := context2.Background()
				var result string
				err := requestWithTimeout(
					c,
					integrationServiceName+".Echo",
					2,
					ctx,
					input,
					&result,
				)
				if err != nil {
					errCh <- fmt.Errorf("worker %d call %d failed: %w", worker, call, err)
					continue
				}
				if result != input {
					errCh <- fmt.Errorf(
						"worker %d call %d received mismatched result: got %d bytes, want %d",
						worker,
						call,
						len(result),
						len(input),
					)
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Error(err)
	}
}

func requestWithTimeout(c *client.Client, service string, requestCount int, args ...interface{}) error {
	done := make(chan error, 1)
	go func() {
		done <- c.Request2(service, nil, requestCount, args...)
	}()

	select {
	case err := <-done:
		return err
	case <-time.After(integrationCallTimeout):
		return fmt.Errorf("%s timed out after %s", service, integrationCallTimeout)
	}
}

func integrationIncompressibleBytes(size int) []byte {
	result := make([]byte, size)
	var state uint64 = 0x9e3779b97f4a7c15
	for i := range result {
		state = state*6364136223846793005 + 1442695040888963407
		result[i] = byte(state >> 56)
	}
	return result
}

func startIntegrationServer(t *testing.T, network, address string, options ...server2.Option) {
	t.Helper()

	baseOptions := []server2.Option{
		server2.WithNetwork(network),
		server2.WithAddressServer(address),
		server2.WithLogger(logger.NilLogger{}),
		server2.WithOpenLogger(false),
	}
	s := server2.New(append(baseOptions, options...)...)
	if err := s.RegisterClass(integrationServiceName, new(integrationMatrixService), nil); err != nil {
		t.Fatalf("register integration service: %v", err)
	}

	serviceDone := make(chan error, 1)
	go func() {
		serviceDone <- s.Service()
	}()
	waitForIntegrationServer(t, network, address)

	t.Cleanup(func() {
		if err := s.Stop(); err != nil {
			t.Errorf("stop integration server: %v", err)
		}
		select {
		case err := <-serviceDone:
			if err != nil {
				t.Errorf("integration server exited with error: %v", err)
			}
		case <-time.After(integrationCallTimeout):
			t.Errorf("integration server did not stop within %s", integrationCallTimeout)
		}
	})
}

func newIntegrationClient(
	t *testing.T,
	network string,
	address string,
	options ...client.Option,
) *client.Client {
	t.Helper()

	baseOptions := []client.Option{
		client.WithNetWork(network),
		client.WithNsStorage(ns.NewFixedStorage([]string{address})),
		client.WithMuxConnectionNumber(8),
		client.WithCustomLogger(logger.NilLogger{}),
	}
	c, err := client.New(append(baseOptions, options...)...)
	if err != nil {
		t.Fatalf("create integration client: %v", err)
	}
	t.Cleanup(func() {
		closed := make(chan error, 1)
		go func() {
			closed <- c.Close()
		}()
		select {
		case err := <-closed:
			if err != nil {
				t.Errorf("close integration client: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Errorf("close integration client timed out")
		}
	})
	return c
}

func integrationTCPAddress(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve TCP address: %v", err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release reserved TCP address: %v", err)
	}
	return address
}

func waitForIntegrationServer(t *testing.T, network, address string) {
	t.Helper()

	socketNetwork := "tcp"
	if network == transport.DDIOUDS {
		socketNetwork = "unix"
	}

	deadline := time.Now().Add(integrationCallTimeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout(socketNetwork, address, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("integration server %s/%s did not become ready within %s", network, address, integrationCallTimeout)
}
