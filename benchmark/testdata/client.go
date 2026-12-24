// Build with exactly one framework adapter in the matching rpcx-benchmark module.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/rpcxio/rpcx-benchmark/proto"
)

const address = "127.0.0.1:8972"

var poolSize int
var clientSelectsConnection bool

// Each worker has at most one outstanding request. All workers share the pool.
type call func(index int) (bool, error)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func measure(invoke call, concurrency, count int) (int64, []int64) {
	if count < concurrency || concurrency < 1 || count%concurrency != 0 {
		panic("request count must be a positive multiple of concurrency")
	}
	samples := make([]int64, count)
	perWorker := count / concurrency
	var next uint64
	var ready, done sync.WaitGroup
	ready.Add(concurrency)
	done.Add(concurrency)
	start := make(chan struct{})
	for i := 0; i < count; i += perWorker {
		go func(latencies []int64) {
			defer done.Done()
			ready.Done()
			<-start
			for j := range latencies {
				begin := time.Now()
				idx := 0
				if !clientSelectsConnection {
					idx = int(atomic.AddUint64(&next, 1) % uint64(poolSize))
				}
				ok, err := invoke(idx)
				latencies[j] = time.Since(begin).Nanoseconds()
				check(err)
				if !ok {
					panic("invalid RPC reply")
				}
			}
		}(samples[i : i+perWorker])
	}
	ready.Wait()
	begin := time.Now()
	close(start)
	done.Wait()
	return time.Since(begin).Nanoseconds(), samples
}

// The Linux benchmark runs one client and one loopback server at a time.
// Compare the established outbound sockets outside the timed interval.
func sockets() string {
	data, err := os.ReadFile("/proc/net/tcp")
	check(err)
	var ports []string
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[2] == "0100007F:230C" && fields[3] == "01" { // 127.0.0.1:8972
			ports = append(ports, fields[1])
		}
	}
	if len(ports) != poolSize {
		panic(fmt.Sprintf("got %d established TCP connections, want %d", len(ports), poolSize))
	}
	sort.Strings(ports)
	return strings.Join(ports, ",")
}

func main() {
	c := flag.Int("c", 100, "concurrent workers")
	n := flag.Int("n", 200000, "measured calls")
	flag.IntVar(&poolSize, "connections", 10, "shared TCP connections")
	verify := flag.Bool("verify-connections", false, "check Linux loopback sockets before and after measurement")
	flag.Parse()
	if poolSize < 1 {
		panic("connections must be positive")
	}
	args := pb.PrepareArgs()
	if args.Size() != 581 {
		panic(fmt.Sprintf("unexpected message size: %d", args.Size()))
	}
	invoke := newPool(args)
	measure(invoke, *c, 10000)
	var before string
	if *verify {
		before = sockets()
	}
	elapsed, times := measure(invoke, *c, *n)
	if *verify && before != sockets() {
		panic("TCP connections changed during measurement")
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	var sum int64
	for _, d := range times {
		sum += d
	}
	// Nearest rank, rounded up. Only validated runs produce a row.
	pct := func(p int) int64 { return times[(p*len(times)+999)/1000-1] }
	check(json.NewEncoder(os.Stdout).Encode(map[string]int64{
		"ok": int64(len(times)), "elapsed_ns": elapsed, "sum_ns": sum,
		"p50_ns": pct(500), "p99_ns": pct(990), "p999_ns": pct(999), "max_ns": pct(1000),
	}))
}
