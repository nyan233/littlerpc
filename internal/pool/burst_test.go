//go:build go1.25

package pool

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestTaskPoolSlowBacklog(t *testing.T) {
	t.Setenv("GODEBUG", "asynctimerchan=0")
	synctest.Test(t, func(t *testing.T) {
		p := NewTaskPool[int64](8, 1, 4, nil)
		defer p.Stop()
		resume := make(chan struct{})
		defer close(resume)
		// One running and eight queued calls. A single further submission
		// should be enough to start several slow calls in parallel.
		for i := 0; i < 10; i++ {
			if err := p.Push(0, func() { <-resume }); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if p.LiveSize() != 4 {
			t.Errorf("slow backlog has %d workers, want 4", p.LiveSize())
		}
	})
}

// With the sole worker occupied and a full queue, a transient burst should
// reuse that worker, but a sustained backlog must still be able to grow.
func TestTaskPoolBurst(t *testing.T) {
	// The module still targets Go 1.19. synctest requires synchronous timers.
	t.Setenv("GODEBUG", "asynctimerchan=0")
	for _, persistent := range []bool{false, true} {
		name := "transient"
		if persistent {
			name = "sustained"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := NewTaskPool[int64](1, 1, 2, nil)
				defer p.Stop()
				resume := make(chan struct{})
				if err := p.Push(1, func() { <-resume }); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if err := p.Push(2, func() {}); err != nil {
					t.Fatal(err)
				}
				submitted := make(chan error, 1)
				go func() { submitted <- p.Push(3, func() {}) }()
				synctest.Wait()
				if p.LiveSize() != 1 {
					t.Errorf("a full queue caused immediate growth to %d workers", p.LiveSize())
				}
				if persistent {
					time.Sleep(time.Millisecond)
					synctest.Wait()
					if p.LiveSize() != 2 {
						t.Errorf("pool did not grow while the worker was blocked")
					}
				}
				close(resume)
				if err := <-submitted; err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if p.ExecuteSuccess() != 3 {
					t.Errorf("completed %d tasks, want 3", p.ExecuteSuccess())
				}
			})
		})
	}
}
