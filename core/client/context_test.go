package client

import (
	"context"
	"sync"
	"testing"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/sharedpool"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

func TestConcurrentCallContextIDs(t *testing.T) {
	c, cs, opts := testCall()
	const n = 1000
	ids := make(chan string, n)
	c.cfg.Writer = testWriter(func(msg *message.Message) perror.LErrorDesc {
		ids <- msg.MetaData.Load(message.ContextId)
		ch, _ := cs.takeNotify(msg.GetMsgId(), nil)
		ch <- Complete{Message: sharedpool.GetMessage()}
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.Request2("test", opts, 1, rpcctx.NewContext(ctx)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	seen := make(map[string]bool, n)
	for len(ids) > 0 {
		id := <-ids
		if id == "" || id == "0" || seen[id] {
			t.Fatalf("missing or duplicate call ID %q", id)
		}
		seen[id] = true
	}
	if len(seen) != n {
		t.Fatalf("got %d context IDs, want %d", len(seen), n)
	}
	if err := c.Request2("test", opts, 1, rpcctx.Background()); err != nil {
		t.Fatal(err)
	}
	if id := <-ids; id != "" {
		t.Fatalf("non-cancellable call got ID %q", id)
	}
}
