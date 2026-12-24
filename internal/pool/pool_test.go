package pool

import (
	"sync"
	"testing"
	"time"
)

const (
	BenchmarkNTask = 100000
	UnitNTask      = 1000
	SleepTime      = time.Millisecond * 10
)

func TestTaskPool(t *testing.T) {
	t.Run("TestTaskPool", func(t *testing.T) {
		testPool(t, NewTaskPool[int64](256, 256, 1024, func(poolId int, err interface{}) {
			t.Fatal(poolId, err)
		}))
	})
	t.Run("TestFixedPool", func(t *testing.T) {
		testPool(t, NewFixedPool[int64](2048, 256, 1024, func(poolId int, err interface{}) {
			t.Fatal(poolId, err)
		}))
	})
}

func TestTaskPoolStopUnblocksPush(t *testing.T) {
	const workers, capacity, producers = 3, 1, 32
	p := NewTaskPool[int64](capacity, 1, workers, nil)
	resume := make(chan struct{})
	submitted := make(chan error, producers)
	for i := 0; i < producers; i++ {
		go func() { submitted <- p.Push(0, func() { <-resume }) }()
	}

	deadline := time.After(3 * time.Second)
	checkPush := func(want error) {
		t.Helper()
		select {
		case err := <-submitted:
			if err != want {
				t.Errorf("Push returned %v, want %v", err, want)
			}
		case <-deadline:
			close(resume)
			t.Fatal("timed out waiting for Push")
		}
	}
	// Hold every worker. Only one more task can fit in the queue.
	for i := 0; i < workers+capacity; i++ {
		checkPush(nil)
	}
	if p.LiveSize() != workers || p.BufSize() != capacity {
		t.Errorf("workers=%d queued=%d", p.LiveSize(), p.BufSize())
	}
	stopped := make(chan error, 1)
	go func() { stopped <- p.Stop() }()
	for i := workers + capacity; i < producers; i++ {
		checkPush(errPoolClosed)
	}
	close(resume)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
}

func testPool(t *testing.T, pool TaskPool[int64]) {
	t.Helper()
	t.Cleanup(func() {
		if err := pool.Stop(); err != nil {
			t.Error(err)
		}
	})
	var tasks sync.WaitGroup
	tasks.Add(UnitNTask)
	for i := 0; i < UnitNTask; i++ {
		if err := pool.Push(int64(i), func() {
			defer tasks.Done()
			time.Sleep(SleepTime)
		}); err != nil {
			t.Fatal(err)
		}
	}
	tasks.Wait()
}

func BenchmarkTaskPool(b *testing.B) {
	b.Run("DynamicTaskPool", func(b *testing.B) {
		pool := NewTaskPool[int64](2048, 256, MaxTaskPoolSize, func(poolId int, err interface{}) {
			return
		})
		b.ReportAllocs()
		var wg sync.WaitGroup
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			wg.Add(BenchmarkNTask)
			b.StartTimer()
			for j := 0; j < BenchmarkNTask; j++ {
				_ = pool.Push(int64(j), func() {
					time.Sleep(SleepTime)
					wg.Done()
				})
			}
			wg.Wait()
			b.StopTimer()
		}
	})
	b.Run("FixedPool", func(b *testing.B) {
		pool := NewFixedPool[int64](1024*1024, 1024, MaxTaskPoolSize, func(poolId int, err interface{}) {
			return
		})
		b.ReportAllocs()
		var wg sync.WaitGroup
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			wg.Add(BenchmarkNTask)
			b.StartTimer()
			for j := 0; j < BenchmarkNTask; j++ {
				_ = pool.Push(int64(j), func() {
					time.Sleep(SleepTime)
					wg.Done()
				})
			}
			wg.Wait()
			b.StopTimer()
		}
	})
	b.Run("NoTaskPool", func(b *testing.B) {
		b.ReportAllocs()
		var wg sync.WaitGroup
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			wg.Add(BenchmarkNTask)
			b.StartTimer()
			for j := 0; j < BenchmarkNTask; j++ {
				go func() {
					time.Sleep(SleepTime)
					wg.Done()
				}()
			}
			wg.Wait()
			b.StopTimer()
		}
	})
}
