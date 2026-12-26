package main

import (
	"net"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nyan233/littlerpc/core/client"
	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/logger"
	"github.com/nyan233/littlerpc/core/middle/ns"
	"github.com/nyan233/littlerpc/core/server"
)

// This fixture also builds against v0.5.1 for the unary baseline.
type unaryFixture struct{}

func (*unaryFixture) Echo(_ *rpcctx.Context, in string) (string, error) { return in, nil }

func loopbackRPC(t testing.TB, service any, so []server.Option, co ...client.Option) (*client.Client, *server.Server) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	s := server.New(append([]server.Option{server.WithAddressServer(addr), server.WithOpenLogger(false)}, so...)...)
	if err := s.RegisterClass("Test", service, nil); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Service() }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			conn.Close()
			break
		}
		select {
		case err := <-done:
			t.Fatalf("start: %v", err)
		case <-time.After(time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("server not ready")
		}
	}
	t.Cleanup(func() {
		select {
		case <-done:
			return
		default:
		}
		_ = s.Stop()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	})
	c, err := client.New(append([]client.Option{client.WithNsStorage(ns.NewFixedStorage([]string{addr})), client.WithCustomLogger(logger.NilLogger{})}, co...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, s
}

func benchmarkEcho(b *testing.B, c *client.Client, events *atomic.Int64) {
	req := strings.Repeat("x", 128)
	ctx := rpcctx.Background()
	var res string
	if err := c.Post("Test.Echo", nil, ctx, req, &res); err != nil || res != req {
		b.Fatalf("warmup: %v", err)
	}
	latency := make([]time.Duration, b.N)
	var clock benchClock
	b.ReportAllocs()
	b.ResetTimer()
	if events != nil {
		events.Store(0)
	}
	started := clock.now()
	for i := 0; i < b.N; i++ {
		start := clock.now()
		if err := c.Post("Test.Echo", nil, ctx, req, &res); err != nil {
			b.Fatal(err)
		}
		latency[i] = time.Duration(clock.now() - start)
	}
	elapsed := clock.now() - started
	b.StopTimer()
	if events != nil && elapsed > 0 {
		b.ReportMetric(float64(events.Load())*1e9/float64(elapsed), "events/s")
	}
	sort.Slice(latency, func(i, j int) bool { return latency[i] < latency[j] })
	b.ReportMetric(float64(latency[(b.N*99-1)/100].Nanoseconds()), "p99-ns")
	if res != req {
		b.Fatal("incorrect reply")
	}
}

func BenchmarkUnaryEcho(b *testing.B) {
	c, _ := loopbackRPC(b, new(unaryFixture), nil)
	benchmarkEcho(b, c, nil)
}
