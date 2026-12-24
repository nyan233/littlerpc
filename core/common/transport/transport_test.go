package transport

import (
	"context"
	"net"
	"testing"
	"time"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/stretchr/testify/require"
)

func TestBuiltinTransports(t *testing.T) {
	require.Equal(t, 2, Manager.serverEngineCollection.Len())
	require.Equal(t, 2, Manager.clientEngineCollection.Len())
	for _, scheme := range []string{"ddio_tcp", "ddio_uds"} {
		require.NotNil(t, Manager.GetServerEngine(scheme))
		require.NotNil(t, Manager.GetClientEngine(scheme))
		server := Manager.GetServerEngine(scheme)(NetworkServerConfig{Reactors: 2})
		require.Equal(t, 2, server.(*ddioEngine).reactors)
		require.Zero(t, Manager.GetClientEngine(scheme)().(*ddioEngine).reactors)
	}
}

func TestDDIOReadAndClose(t *testing.T) {
	server := Manager.GetServerEngine(DDIOTCP)(NetworkServerConfig{Addrs: []string{"127.0.0.1:0"}})
	server.EventDriveInter().OnRead(func(c ConnAdapter) {
		var buf [3]byte
		if n, _ := c.Read(buf[:]); n > 0 {
			if _, err := c.Write(buf[:n]); err != nil {
				t.Errorf("echo: %v", err)
			}
		}
	})
	require.NoError(t, server.Server().Start())
	defer server.Server().Stop()
	addr := server.(*ddioEngine).engine.Addrs()[0].String()

	const payload = "hello world!"
	opened := make(chan ConnAdapter, 1)
	closed := make(chan ConnAdapter, 1)
	received := make(chan string, 1)
	client := Manager.GetClientEngine(DDIOTCP)()
	events := client.EventDriveInter()
	events.OnOpen(func(c ConnAdapter) {
		c.SetSource(new([]byte))
		opened <- c
	})
	events.OnRead(func(c ConnAdapter) {
		var buf [2]byte
		if n, _ := c.Read(buf[:]); n > 0 {
			data := c.Source().(*[]byte)
			*data = append(*data, buf[:n]...)
			if len(*data) >= len(payload) {
				received <- string(*data)
			}
		}
	})
	events.OnClose(func(c ConnAdapter, err error) { closed <- c })
	require.NoError(t, client.Client().Start())
	defer client.Client().Stop()
	ctx, cancel := rpcctx.WithCancel(rpcctx.Background())
	conn, err := client.Client().NewConn(ctx, NetworkClientConfig{ServerAddr: addr})
	cancel() // A completed dial must outlive the RPC that opened it.
	require.NoError(t, err)
	select {
	case c := <-opened:
		require.Same(t, conn, c)
	default:
		t.Fatal("NewConn returned before OnOpen")
	}
	n, err := conn.Write([]byte(payload))
	require.NoError(t, err)
	require.Equal(t, len(payload), n)
	select {
	case data := <-received:
		require.Equal(t, payload, data)
	case <-time.After(3 * time.Second):
		t.Fatal("incomplete echo across read notifications")
	}
	require.NoError(t, conn.Close())
	select {
	case c := <-closed:
		require.Same(t, conn, c)
		require.Equal(t, payload, string(*c.Source().(*[]byte)))
	case <-time.After(3 * time.Second):
		t.Fatal("missing OnClose")
	}
}

func TestDDIOCancelDialDuringOpen(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	// Hold OnOpen so the dial is still pending when the caller cancels.
	opened, release := make(chan struct{}), make(chan struct{})
	client := Manager.GetClientEngine(DDIOTCP)()
	client.EventDriveInter().OnRead(func(ConnAdapter) {})
	client.EventDriveInter().OnOpen(func(ConnAdapter) {
		close(opened)
		<-release
	})
	require.NoError(t, client.Client().Start())
	defer client.Client().Stop()
	defer close(release)

	ctx, cancel := rpcctx.WithCancel(rpcctx.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.Client().NewConn(ctx, NetworkClientConfig{ServerAddr: listener.Addr().String()})
		done <- err
	}()
	select {
	case <-opened:
	case err := <-done:
		t.Fatalf("dial returned before OnOpen: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("OnOpen did not start")
	}
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("dial did not return on cancellation")
	}
}

func TestDDIOAddress(t *testing.T) {
	for _, tc := range []struct{ network, input, want string }{
		{"tcp", "127.0.0.1:80", "tcp://127.0.0.1:80"},
		{"tcp", "tcp://[::1]:80", "tcp://[::1]:80"},
		{"unix", "rpc.sock", "unix://rpc.sock"},
		{"unix", "/tmp/rpc.sock", "unix:///tmp/rpc.sock"},
		{"unix", "unix:///tmp/rpc.sock", "unix:///tmp/rpc.sock"},
	} {
		addr, err := (&ddioEngine{network: tc.network}).address(tc.input)
		require.NoError(t, err)
		require.Equal(t, tc.want, addr)
	}
	for _, network := range []string{"tcp", "unix"} {
		_, err := (&ddioEngine{network: network}).address("udp://127.0.0.1:80")
		require.Error(t, err)
	}
}
