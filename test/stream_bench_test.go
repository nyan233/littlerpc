package main

import (
	"context"
	"errors"
	"io"
	"math"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nyan233/littlerpc/core/client"
	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/middle/plugin"
	"github.com/nyan233/littlerpc/core/server"
	"github.com/nyan233/littlerpc/core/stream"
)

const streamPayload = 128

func (*streamsFixture) Upload(_ *rpcctx.Context, in *stream.Receiver[string]) (int, error) {
	n := 0
	for {
		v, err := in.Recv()
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return 0, err
		}
		n += len(*v)
	}
}

func (*streamsFixture) BidiEcho(_ *rpcctx.Context, ch *stream.BidiServer[string, string]) error {
	for {
		v, err := ch.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := ch.Send(v); err != nil {
			return err
		}
	}
}

// One operation is one delivered event. The stream and connection are reused.
// Include opening and draining to prevent pre-buffered events skewing results.
func BenchmarkStreamWatch(b *testing.B) {
	benchmarkStreamWatch(b, client.WithNoMuxWriter(), streamPayload)
}
func BenchmarkStreamMuxWatch(b *testing.B) {
	benchmarkStreamWatch(b, client.WithMuxWriter(), streamPayload)
}
func BenchmarkStreamWatch30K(b *testing.B) {
	benchmarkStreamWatch(b, client.WithNoMuxWriter(), 30000)
}
func BenchmarkStreamMuxWatch30K(b *testing.B) {
	benchmarkStreamWatch(b, client.WithMuxWriter(), 30000)
}

func benchmarkStreamWatch(b *testing.B, writer client.Option, size int) {
	c, _ := loopbackRPC(b, new(streamsFixture), nil, writer)
	ctx := rpcctx.Background()
	rx := new(stream.Receiver[string])
	if err := c.OpenStream("Test.Watch", nil, ctx, &watchRequest{}, rx); err != nil {
		b.Fatal(err)
	}
	if _, err := rx.Recv(); err != io.EOF {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(size))
	b.ResetTimer()
	rx = new(stream.Receiver[string])
	if err := c.OpenStream("Test.Watch", nil, ctx, &watchRequest{Count: b.N, Size: size}, rx); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < b.N; i++ {
		if v, err := rx.Recv(); err != nil || len(*v) != size {
			b.Fatalf("event %d: %v", i, err)
		}
	}
	if _, err := rx.Recv(); err != io.EOF {
		b.Fatal(err)
	}
	b.StopTimer()
}

func BenchmarkStreamPublish(b *testing.B) {
	benchmarkStreamPublish(b, client.WithNoMuxWriter())
}
func BenchmarkStreamMuxPublish(b *testing.B) {
	benchmarkStreamPublish(b, client.WithMuxWriter())
}
func benchmarkStreamPublish(b *testing.B, writer client.Option) {
	c, _ := loopbackRPC(b, new(streamsFixture), nil, writer)
	req := strings.Repeat("x", streamPayload)
	tx := new(stream.ClientStream[string, int])
	if err := c.OpenStream("Test.Upload", nil, rpcctx.Background(), nil, tx); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(streamPayload)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := tx.Send(&req); err != nil {
			b.Fatal(err)
		}
	}
	size, err := tx.CloseAndRecv()
	b.StopTimer()
	if err != nil || *size != b.N*streamPayload {
		b.Fatalf("upload %v: %v", size, err)
	}
}

// Lockstep send/recv, the same application payload as BenchmarkUnaryEcho.
func BenchmarkStreamBidiEcho(b *testing.B) {
	benchmarkStreamBidiEcho(b, client.WithNoMuxWriter())
}
func BenchmarkStreamMuxBidiEcho(b *testing.B) {
	benchmarkStreamBidiEcho(b, client.WithMuxWriter())
}
func benchmarkStreamBidiEcho(b *testing.B, writer client.Option) {
	c, _ := loopbackRPC(b, new(streamsFixture), nil, writer)
	req := strings.Repeat("x", streamPayload)
	ch := new(stream.BidiClient[string, string])
	if err := c.OpenStream("Test.BidiEcho", nil, rpcctx.Background(), nil, ch); err != nil {
		b.Fatal(err)
	}
	defer ch.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ch.Send(&req); err != nil {
			b.Fatal(err)
		}
		if v, err := ch.Recv(); err != nil || *v != req {
			b.Fatalf("echo %d: %v", i, err)
		}
	}
	b.StopTimer()
	if err := ch.CloseSend(); err != nil {
		b.Fatal(err)
	}
	if _, err := ch.Recv(); err != io.EOF {
		b.Fatal(err)
	}
}

func BenchmarkStreamOpenClose(b *testing.B) {
	c, _ := loopbackRPC(b, new(streamsFixture), nil)
	ctx := rpcctx.Background()
	req := &watchRequest{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rx := new(stream.Receiver[string])
		if err := c.OpenStream("Test.Watch", nil, ctx, req, rx); err != nil {
			b.Fatal(err)
		}
		if _, err := rx.Recv(); err != io.EOF {
			b.Fatal(err)
		}
	}
	b.StopTimer()
}

func BenchmarkUnaryWithStalledWatch(b *testing.B) {
	f := &streamsFixture{started: make(chan struct{}), stopped: make(chan struct{})}
	c, _ := loopbackRPC(b, f, nil)
	rx := new(stream.Receiver[int])
	if err := c.OpenStream("Test.Slow", nil, rpcctx.Background(), 0, rx); err != nil {
		b.Fatal(err)
	}
	defer rx.Close()
	select {
	case <-f.started:
	case <-time.After(3 * time.Second):
		b.Fatal("send window never filled")
	}
	benchmarkEcho(b, c, nil)
	if f.sent.Load() != 16 {
		b.Fatal("watch window exceeded")
	}
}

func BenchmarkUnaryWithIdleWatch(b *testing.B) {
	c, _ := loopbackRPC(b, new(streamsFixture), nil)
	rx := new(stream.Receiver[string])
	if err := c.OpenStream("Test.Watch", nil, rpcctx.Background(), watchRequest{Count: -1}, rx); err != nil {
		b.Fatal(err)
	}
	defer rx.Close()
	benchmarkEcho(b, c, nil)
}

func BenchmarkUnaryWithActiveWatch(b *testing.B) {
	c, _ := loopbackRPC(b, new(streamsFixture), nil)
	rx := new(stream.Receiver[string])
	if err := c.OpenStream("Test.Watch", nil, rpcctx.Background(), watchRequest{Count: math.MaxInt32, Size: streamPayload}, rx); err != nil {
		b.Fatal(err)
	}
	var events atomic.Int64
	if _, err := rx.Recv(); err != nil {
		b.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for {
			if _, err := rx.Recv(); err != nil {
				done <- err
				return
			}
			events.Add(1)
		}
	}()
	benchmarkEcho(b, c, &events)
	rx.Close()
	if err := <-done; !errors.Is(err, context.Canceled) {
		b.Fatal("watch inactive", events.Load(), err)
	}
}

func (*streamsFixture) Timestamps(_ *rpcctx.Context, out *stream.Sender[int64], count int) error {
	var clock benchClock
	for i := 0; i < count; i++ {
		now := clock.now()
		if err := out.Send(&now); err != nil {
			return err
		}
	}
	return nil
}

type creditFixture struct {
	full   chan struct{}
	waited chan time.Duration
}

func (f *creditFixture) Wait(_ *rpcctx.Context, out *stream.Sender[int], _ int) error {
	for i := 0; i < 16; i++ {
		if err := out.Send(&i); err != nil {
			return err
		}
	}
	var clock benchClock
	start := clock.now()
	f.full <- struct{}{}
	item := 16
	err := out.Send(&item)
	f.waited <- time.Duration(clock.now() - start)
	return err
}

func BenchmarkStreamCreditWait(b *testing.B) {
	f := &creditFixture{full: make(chan struct{}, 1), waited: make(chan time.Duration, 1)}
	c, _ := loopbackRPC(b, f, nil)
	var blocked, resumed time.Duration
	var clock benchClock
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rx := new(stream.Receiver[int])
		if err := c.OpenStream("Test.Wait", nil, rpcctx.Background(), 0, rx); err != nil {
			b.Fatal(err)
		}
		<-f.full
		time.Sleep(25 * time.Millisecond)
		start := clock.now()
		for j := 0; j < 8; j++ {
			if _, err := rx.Recv(); err != nil {
				b.Fatal(err)
			}
		}
		blocked += <-f.waited
		resumed += time.Duration(clock.now() - start)
		for j := 8; j < 17; j++ {
			if _, err := rx.Recv(); err != nil {
				b.Fatal(err)
			}
		}
		if _, err := rx.Recv(); err != io.EOF {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(blocked)/float64(b.N), "blocked-ns")
	b.ReportMetric(float64(resumed)/float64(b.N), "resume-ns")
}

// Includes time spent waiting for credit on a saturated stream.
func BenchmarkStreamDelivery(b *testing.B) {
	c, _ := loopbackRPC(b, new(streamsFixture), nil)
	rx := new(stream.Receiver[int64])
	latency := make([]int64, b.N)
	var clock benchClock
	b.ResetTimer()
	if err := c.OpenStream("Test.Timestamps", nil, rpcctx.Background(), b.N, rx); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < b.N; i++ {
		v, err := rx.Recv()
		if err != nil {
			b.Fatal(err)
		}
		latency[i] = clock.now() - *v
	}
	if _, err := rx.Recv(); err != io.EOF {
		b.Fatal(err)
	}
	b.StopTimer()
	sort.Slice(latency, func(i, j int) bool { return latency[i] < latency[j] })
	b.ReportMetric(float64(latency[b.N/2]), "p50-ns")
	b.ReportMetric(float64(latency[(99*b.N-1)/100]), "p99-ns")
}

type connectionCounter struct {
	plugin.AbstractServer
	live atomic.Int64
}

func (p *connectionCounter) Event4S(ev plugin.Event) bool {
	switch ev {
	case plugin.OnOpen:
		p.live.Add(1)
	case plugin.OnClose:
		p.live.Add(-1)
	}
	return true
}

// Run explicitly with -benchtime=1x. Both peers live in the same process.
func BenchmarkIdleWatchFootprint(b *testing.B) {
	counter := new(connectionCounter)
	c, _ := loopbackRPC(b, new(streamsFixture), []server.Option{server.WithPlugin(counter)})
	ctx := rpcctx.Background()
	var echo string
	if err := c.Post("Test.Echo", nil, ctx, "hi", &echo); err != nil {
		b.Fatal(err)
	}
	const n = 48
	var watches [n]*stream.Receiver[string]
	var before, during runtime.MemStats
	b.ResetTimer()
	for round := 0; round < b.N; round++ {
		runtime.GC()
		runtime.ReadMemStats(&before)
		start := runtime.NumGoroutine()
		for i := range watches {
			watches[i] = new(stream.Receiver[string])
			if err := c.OpenStream("Test.Watch", nil, ctx, watchRequest{Count: -1}, watches[i]); err != nil {
				b.Fatal(err)
			}
		}
		runtime.GC()
		runtime.ReadMemStats(&during)
		b.ReportMetric(float64(int64(during.HeapAlloc)-int64(before.HeapAlloc))/n, "heap-B/stream")
		b.ReportMetric(float64(runtime.NumGoroutine()-start)/n, "goroutines/stream")
		b.ReportMetric(float64(counter.live.Load()), "connections")
		for i, rx := range watches {
			rx.Close()
			watches[i] = nil
		}
		for until := time.Now().Add(time.Second); time.Now().Before(until) && runtime.NumGoroutine() > start; {
			time.Sleep(time.Millisecond)
		}
		b.ReportMetric(float64(runtime.NumGoroutine()-start), "goroutine-delta")
	}
}
