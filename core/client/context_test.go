package client

import (
	"context"
	"sync"
	"testing"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

func TestConcurrentCallContextIDs(t *testing.T) {
	c := &Client{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const n = 1000
	ids := make([]uint64, n)
	var wg sync.WaitGroup
	wg.Add(n)
	for i := range ids {
		go func(i int) {
			defer wg.Done()
			_, err := c.processReqList(nil, []interface{}{rpcctx.NewContext(ctx)}, message.New(), &ids[i])
			if err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	seen := make(map[uint64]bool, n)
	for _, id := range ids {
		if id == 0 || seen[id] {
			t.Fatalf("missing or duplicate call ID %d", id)
		}
		seen[id] = true
	}
	var id uint64
	_, err := c.processReqList(nil, []interface{}{rpcctx.Background()}, message.New(), &id)
	if err != nil || id != 0 {
		t.Fatal("non-cancellable call should not allocate an ID")
	}
}
