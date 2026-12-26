package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nyan233/littlerpc/core/client"
	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/server"
	"github.com/nyan233/littlerpc/core/stream"
)

func TestMuxConcurrentStreams(t *testing.T) {
	counter := new(connectionCounter)
	c, _ := loopbackRPC(t, new(streamsFixture), []server.Option{server.WithPlugin(counter)}, client.WithMuxWriter())
	ctx, cancel := rpcctx.WithTimeout(rpcctx.Background(), 20*time.Second)
	defer cancel()
	// Distinct payloads verify routing, ordering and reassembly on both peers.
	var flows [5]stream.BidiClient[string, string]
	for i := range flows {
		if err := c.OpenStream("Test.BidiEcho", nil, ctx, nil, &flows[i]); err != nil {
			t.Fatal(err)
		}
		defer flows[i].Close()
	}
	start := make(chan struct{})
	done := make(chan error, len(flows)+1)
	for i := range flows {
		go func(i int) {
			<-start
			size, count := 30000, 40
			if i == 0 {
				size, count = 128, 160
			}
			pad := strings.Repeat(string(rune('a'+i)), size-8)
			ch := &flows[i]
			for j := 0; j < count; j++ {
				data := fmt.Sprintf("%08d", j) + pad
				if err := ch.Send(&data); err != nil {
					done <- err
					return
				}
				if got, err := ch.Recv(); err != nil || *got != data {
					done <- fmt.Errorf("stream %d echo %d: %v", i, j, err)
					return
				}
			}
			if err := ch.CloseSend(); err != nil {
				done <- err
				return
			}
			if _, err := ch.Recv(); err != io.EOF {
				done <- fmt.Errorf("stream %d EOF: %v", i, err)
				return
			}
			done <- nil
		}(i)
	}
	go func() {
		<-start
		// Larger than several turns. A single RPC must remain intact while
		// stream DATA and WINDOW updates interleave with its fragments.
		data := strings.Repeat("abcdef", 32768)
		for j := 0; j < 8; j++ {
			var reply string
			if err := c.Post("Test.Echo", nil, ctx, data, &reply); err != nil || reply != data {
				done <- fmt.Errorf("large unary %d: %v", j, err)
				return
			}
		}
		done <- nil
	}()
	close(start)
	for i := 0; i < len(flows)+1; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("mixed writers stopped making progress")
		}
	}
	if n := counter.live.Load(); n != 1 {
		t.Fatalf("want one shared connection, got %d", n)
	}
}

// Each timed operation is one 128-byte request/response on the same socket
// as one or four continuously consumed 30,000-byte Mux Watch streams.
func BenchmarkMuxMixed(b *testing.B) {
	b.Run("OneWatch", func(b *testing.B) { benchmarkMuxMixed(b, 1, false, false) })
	b.Run("FourWatches", func(b *testing.B) { benchmarkMuxMixed(b, 4, false, false) })
	b.Run("FourWatchesNoMuxRPC", func(b *testing.B) { benchmarkMuxMixed(b, 4, true, false) })
	b.Run("PacedWatches", func(b *testing.B) { benchmarkMuxMixed(b, 4, false, true) })
}

type pacedWatches struct{ streamsFixture }

// Pace by elapsed time so timer granularity does not set the offered load.
// Four producers target a combined 1,600 events/s in periodic bursts.
func (*pacedWatches) Watch(ctx *rpcctx.Context, out *stream.Sender[string], r *watchRequest) error {
	data := strings.Repeat("X", r.Size)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	start := time.Now()
	for sent := 0; ; {
		due := 1 + int(time.Since(start)/(time.Second/400))
		for sent < due {
			if err := out.Send(&data); err != nil {
				return err
			}
			sent++
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func benchmarkMuxMixed(b *testing.B, n int, unary, paced bool) {
	var service any = new(streamsFixture)
	if paced {
		service = new(pacedWatches)
	}
	c, _ := loopbackRPC(b, service, nil, client.WithMuxWriter())
	ctx := rpcctx.Background()
	ch := new(stream.BidiClient[string, string])
	if !unary {
		if err := c.OpenStream("Test.BidiEcho", nil, ctx, nil, ch); err != nil {
			b.Fatal(err)
		}
		defer ch.Close()
	}
	req := strings.Repeat("x", 128)
	plain := []client.CallOption{client.WithCallLRPCNoMuxWriter()}
	probe := func() {
		if unary {
			var v string
			if err := c.Post("Test.Echo", plain, ctx, req, &v); err != nil || v != req {
				b.Fatal("unary", err)
			}
			return
		}
		if err := ch.Send(&req); err != nil {
			b.Fatal(err)
		}
		if v, err := ch.Recv(); err != nil || *v != req {
			b.Fatal("probe", err)
		}
	}
	watches := make([]stream.Receiver[string], n)
	counts := make([]atomic.Int64, n)
	done := make(chan error, n)
	for i := range watches {
		rx := &watches[i]
		if err := c.OpenStream("Test.Watch", nil, ctx, watchRequest{Count: math.MaxInt32, Size: 30000}, rx); err != nil {
			b.Fatal(err)
		}
		defer rx.Close()
		if _, err := rx.Recv(); err != nil {
			b.Fatal(err)
		}
		go func(i int) {
			for {
				v, err := watches[i].Recv()
				if err != nil {
					done <- err
					return
				}
				if len(*v) != 30000 {
					done <- fmt.Errorf("short Watch event")
					return
				}
				counts[i].Add(1)
			}
		}(i)
	}
	lat := make([]int64, b.N)
	var clock benchClock
	probe()
	for i := range counts {
		counts[i].Store(0)
	}
	b.ReportAllocs()
	b.ResetTimer()
	start := clock.now()
	for i := range lat {
		t := clock.now()
		probe()
		lat[i] = clock.now() - t
	}
	elapsed := clock.now() - start
	b.StopTimer()
	var total int64
	minCount := int64(math.MaxInt64)
	for i := range counts {
		v := counts[i].Load()
		total += v
		if v < minCount {
			minCount = v
		}
	}
	for i := range watches {
		watches[i].Close()
	}
	for range watches {
		if err := <-done; !errors.Is(err, context.Canceled) {
			b.Fatal(err)
		}
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	b.ReportMetric(float64(lat[b.N/2]), "p50-ns")
	b.ReportMetric(float64(lat[(b.N*99-1)/100]), "p99-ns")
	b.ReportMetric(float64(lat[b.N-1]), "max-ns")
	if elapsed > 0 {
		b.ReportMetric(float64(total)*1e9/float64(elapsed), "events/s")
	}
	if total > 0 {
		b.ReportMetric(float64(minCount)*float64(n)/float64(total), "min/mean")
	}
}
