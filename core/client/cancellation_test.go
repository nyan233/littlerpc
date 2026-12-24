package client

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/logger"
	"github.com/nyan233/littlerpc/core/common/msgparser"
	"github.com/nyan233/littlerpc/core/common/msgwriter"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/container"
	"github.com/nyan233/littlerpc/core/middle/ns"
	"github.com/nyan233/littlerpc/core/middle/plugin"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

type testWriter func(*message.Message) perror.LErrorDesc

func (w testWriter) Write(arg msgwriter.Argument, _ byte) perror.LErrorDesc { return w(arg.Message) }
func (w testWriter) Reset()                                                 {}

func testCall() (*Client, *connSource, []CallOption) {
	cfg := new(Config)
	WithDefault()(cfg)
	cfg.IdleConnTimeout = 0
	c := &Client{cfg: cfg, logger: logger.NilLogger{}, eHandle: errorhandler.New(), pluginManager: newPluginManager(nil)}
	conn := new(transport.NilConn)
	cs := newConnSource(msgparser.NewLRPCTrait, conn, ns.Node{})
	conn.SetSource(cs)
	pool := &nodeConns{slots: make([]connSlot, 1)}
	pool.slots[0].conn.Store(cs)
	c.connCache.Store("test", pool)
	return c, cs, []CallOption{WithAddr("test")}
}

func TestCancelWithoutReply(t *testing.T) {
	c, cs, opts := testCall()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var id uint64
	var cid string
	var cancels int
	c.cfg.Writer = testWriter(func(msg *message.Message) perror.LErrorDesc {
		switch msg.GetMsgType() {
		case message.Call:
			id, cid = msg.GetMsgId(), msg.MetaData.Load(message.ContextId)
			cancel()
		case message.ContextCancel:
			cancels++
			if id != msg.GetMsgId() || cid == "" || cid != msg.MetaData.Load(message.ContextId) {
				t.Error("cancel did not match call")
			}
		}
		return nil
	})
	done := make(chan error, 1)
	go func() {
		_, err := c.PostWithBytes("wait", opts, rpcctx.NewContext(ctx), []byte(`{}`))
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || cancels != 1 || cs.HaveNWait() != 0 {
			t.Fatalf("cancel: %v, frames: %d, pending: %d", err, cancels, cs.HaveNWait())
		}
	case <-time.After(time.Second):
		for _, ch := range cs.SwapNotifyChannel(nil) {
			ch <- Complete{Error: errorhandler.ErrConnection}
		}
		t.Fatal("stuck waiting for a reply after cancellation")
	}
}

func TestWriteFailureRemovesWaiter(t *testing.T) {
	c, cs, opts := testCall()
	c.cfg.Writer = testWriter(func(*message.Message) perror.LErrorDesc { return errorhandler.ErrConnection })
	err := c.Request2("fail", opts, 1, rpcctx.Background())
	if err == nil || cs.HaveNWait() != 0 {
		t.Fatalf("write failed: %v, pending: %d", err, cs.HaveNWait())
	}
}

type countingParser struct {
	msgparser.Parser
	freed int
}

func (p *countingParser) FreeMessage(m *message.Message) { p.freed++; p.Parser.FreeMessage(m) }

func deliver(t *testing.T, c *Client, cs *connSource, id uint64, kind byte) {
	t.Helper()
	msg := message.New()
	msg.SetMsgType(kind)
	msg.SetMsgId(id)
	var frame container.Slice[byte]
	if err := message.Marshal(msg, &frame); err != nil {
		t.Fatal(err)
	}
	c.onMessage(cs.ConnAdapter, frame)
}

func TestCancelLateReplyAndReuse(t *testing.T) {
	c, cs, opts := testCall()
	parser := &countingParser{Parser: cs.parser}
	cs.parser = parser
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var id uint64
	c.cfg.Writer = testWriter(func(msg *message.Message) perror.LErrorDesc {
		if msg.GetMsgType() == message.Call {
			id = msg.GetMsgId()
			cancel()
		}
		return nil
	})
	err := c.Request2("wait", opts, 1, rpcctx.NewContext(ctx))
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	deliver(t, c, cs, id, message.ContextCancel)
	deliver(t, c, cs, id, message.Return)
	if parser.freed != 2 {
		t.Fatal("late frames not released")
	}
	c.cfg.Writer = testWriter(func(msg *message.Message) perror.LErrorDesc {
		deliver(t, c, cs, msg.GetMsgId(), message.Return)
		return nil
	})
	if err := c.Request2("next", opts, 1, rpcctx.Background()); err != nil || parser.freed != 3 {
		t.Fatal("connection reuse failed", err)
	}
}

type rejectAfterSend struct{ plugin.AbstractClient }

func (*rejectAfterSend) AfterSend4C(_ *rpcctx.Context, _ *message.Message, _ perror.LErrorDesc) perror.LErrorDesc {
	return errorhandler.ErrPlugin
}

func TestCancelAfterReplyClaim(t *testing.T) {
	for _, reject := range []bool{false, true} {
		c, cs, opts := testCall()
		if reject {
			c.pluginManager = newPluginManager([]plugin.ClientPlugin{new(rejectAfterSend)})
		}
		parser := &countingParser{Parser: cs.parser}
		cs.parser = parser
		ctx, cancel := context.WithCancel(context.Background())
		c.cfg.Writer = testWriter(func(msg *message.Message) perror.LErrorDesc {
			if msg.GetMsgType() != message.Call {
				t.Fatal("cancel after reply")
			}
			deliver(t, c, cs, msg.GetMsgId(), message.Return)
			cancel()
			return nil
		})
		err := c.Request2("wait", opts, 1, rpcctx.NewContext(ctx))
		cancel()
		if (err != nil) != reject || parser.freed != 1 || cs.HaveNWait() != 0 {
			t.Fatalf("reject=%v err=%v freed=%d", reject, err, parser.freed)
		}
	}
}

func TestCancelReplyCloseRace(t *testing.T) {
	for i := 0; i < 1000; i++ {
		cs := &connSource{notifySet: make(map[uint64]chan Complete)}
		notify := make(chan Complete, 1)
		cs.BindNotifyChannel(1, notify)
		var wg sync.WaitGroup
		wg.Add(3)
		claimed := make(chan chan Complete, 3)
		go func() { defer wg.Done(); ch, _ := cs.takeNotify(1, nil); claimed <- ch }()
		go func() { defer wg.Done(); ch, _ := cs.takeNotify(1, notify); claimed <- ch }()
		go func() { defer wg.Done(); claimed <- cs.SwapNotifyChannel(nil)[1] }()
		wg.Wait()
		close(claimed)
		winners := 0
		for ch := range claimed {
			if ch == notify {
				winners++
			}
		}
		if winners != 1 || cs.HaveNWait() != 0 {
			t.Fatal("expected exactly one owner")
		}
	}
}

type cancellationObserver struct {
	plugin.AbstractClient
	err error
}

func (o *cancellationObserver) Receive4C(_ *rpcctx.Context, _ *message.Message, err perror.LErrorDesc) perror.LErrorDesc {
	o.err = err
	return nil
}

func TestCancelledBeforeSend(t *testing.T) {
	c, cs, opts := testCall()
	observer := new(cancellationObserver)
	c.pluginManager = newPluginManager([]plugin.ClientPlugin{observer})
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	c.cfg.Writer = testWriter(func(*message.Message) perror.LErrorDesc { t.Fatal("sent expired call"); return nil })
	err := c.Request2("wait", opts, 1, rpcctx.NewContext(ctx))
	if !errors.Is(err, context.DeadlineExceeded) || observer.err != err || cs.HaveNWait() != 0 {
		t.Fatalf("got %v, plugin got %v", err, observer.err)
	}
}
