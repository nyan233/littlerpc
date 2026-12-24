package pool

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const (
	MaxTaskPoolSize = 1024 * 16
	// 一次 OnRead 可能连续投递多条消息。队列短暂满时优先复用已有工作协程。
	growDelay = 100 * time.Microsecond
	// 慢任务持续积压时分批扩容，避免每增加一个工作协程都阻塞一次读回调。
	maxGrowBatch = 32
)

var errPoolClosed = errors.New("pool already closed")

type RecoverFunc func(poolId int, err interface{})

// DynamicTaskPool
// v0.10 -> v0.36 实现了简单的任务池
// v0.38 -> now 实现了可自动扩容的Goroutine池和可拓展的接口
type DynamicTaskPool[Key Hash] struct {
	// buf chan
	tasks     chan func()
	recoverFn RecoverFunc
	// 用于取消所有goroutine
	ctx      context.Context
	cancelFn context.CancelFunc
	// 统计关闭的goroutine数量
	wg *sync.WaitGroup
	// 现在活跃的goroutine数量
	liveSize int32
	// 池的大小，也即活跃的goroutine数量
	minSize int32
	// 最大的池大小
	maxSize    int32
	idleTicker *time.Ticker
	growMu     sync.Mutex // 避免扩容时的 wg.Add 与 Stop 的 wg.Wait 并发
	// 关闭的标志
	closed int32
	// 执行成功的统计
	_           [128 - 88]byte
	execSuccess uint64
	_           [128 - 8]byte
	// 执行失败的统计
	execFailed uint64
}

func NewTaskPool[Key Hash](bufSize, minSize, maxSize int32, rf RecoverFunc) TaskPool[Key] {
	pool := new(DynamicTaskPool[Key])
	if bufSize > MaxTaskPoolSize {
		bufSize = MaxTaskPoolSize
	}
	pool.tasks = make(chan func(), bufSize)
	pool.recoverFn = rf
	pool.minSize = minSize
	pool.maxSize = maxSize
	pool.idleTicker = time.NewTicker(time.Second * 90)
	pool.wg = &sync.WaitGroup{}
	pool.wg.Add(int(minSize))
	pool.ctx, pool.cancelFn = context.WithCancel(context.Background())
	pool.start()
	return pool
}

func (p *DynamicTaskPool[Key]) start() {
	for i := 0; i < int(p.minSize); i++ {
		gIndex := atomic.AddInt32(&p.liveSize, 1)
		go func() {
			exec[struct{}, any, Key](p, gIndex, p.ctx.Done(), nil)
		}()
	}
}

func exec[T any, T2 any, Key Hash](p *DynamicTaskPool[Key], gIndex int32, done <-chan T, done2 <-chan T2) {
	defer p.wg.Done()
	defer atomic.AddInt32(&p.liveSize, -1)
	iFunc := func(fn func()) {
		defer func() {
			if err := recover(); err != nil {
				atomic.AddUint64(&p.execFailed, 1)
				p.recoverFn(int(gIndex), err)
			} else {
				atomic.AddUint64(&p.execSuccess, 1)
			}
		}()
		fn()
	}
	for {
		select {
		case fn := <-p.tasks:
			iFunc(fn)
		case <-done:
			return
		case <-done2:
			// select一个为nil的chan将始终阻塞, 所以done2在start()函数调用时必须是 == nil
			return
		}
	}
}

func (p *DynamicTaskPool[Key]) Push(key Key, fn func()) error {
	if atomic.LoadInt32(&p.closed) == 1 {
		return errPoolClosed
	}
	select {
	case p.tasks <- fn:
		return nil
	default:
	}
	done := p.ctx.Done()
	live := atomic.LoadInt32(&p.liveSize)
	if live < p.maxSize {
		if live > 0 && cap(p.tasks) > 0 {
			timer := time.NewTimer(growDelay)
			select {
			case p.tasks <- fn:
				timer.Stop()
				return nil
			case <-done:
				timer.Stop()
				return errPoolClosed
			case <-timer.C:
			}
		}
		p.grow()
	}
	select {
	case p.tasks <- fn:
		return nil
	case <-done:
		return errPoolClosed
	}
}

func (p *DynamicTaskPool[Key]) grow() {
	p.growMu.Lock()
	defer p.growMu.Unlock()
	remaining := p.maxSize - atomic.LoadInt32(&p.liveSize)
	queued := len(p.tasks)
	if atomic.LoadInt32(&p.closed) != 0 || remaining <= 0 || queued < cap(p.tasks) {
		return
	}
	n := int32(queued)
	if n == 0 { // 无缓冲队列只需接收当前投递
		n = 1
	}
	if n > maxGrowBatch {
		n = maxGrowBatch
	}
	if n > remaining {
		n = remaining
	}
	last := atomic.AddInt32(&p.liveSize, n)
	p.wg.Add(int(n))
	p.idleTicker.Reset(90 * time.Second)
	for i := int32(0); i < n; i++ {
		go exec[time.Time, struct{}](p, last-i, p.idleTicker.C, p.ctx.Done())
	}
}

func (p *DynamicTaskPool[Key]) Stop() error {
	p.growMu.Lock()
	if !atomic.CompareAndSwapInt32(&p.closed, 0, 1) {
		p.growMu.Unlock()
		return errPoolClosed
	}
	p.idleTicker.Stop()
	p.cancelFn()
	p.growMu.Unlock()
	p.wg.Wait()
	return nil
}

func (p *DynamicTaskPool[Key]) LiveSize() int {
	return int(atomic.LoadInt32(&p.liveSize))
}

func (p *DynamicTaskPool[Key]) BufSize() int {
	return len(p.tasks)
}

func (p *DynamicTaskPool[Key]) ExecuteSuccess() int {
	return int(atomic.LoadUint64(&p.execSuccess))
}

func (p *DynamicTaskPool[Key]) ExecuteError() int {
	return int(atomic.LoadUint64(&p.execFailed))
}
