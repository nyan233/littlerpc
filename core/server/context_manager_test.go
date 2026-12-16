package server

import (
	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/container"
	"github.com/nyan233/littlerpc/core/middle/plugin"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"reflect"
	"sync"
	"testing"

	"github.com/nyan233/littlerpc/core/protocol/message"
)

func TestReleaseSharedContext(t *testing.T) {
	manager := newContextManager()
	desc := &connSourceDesc{ctxManager: manager}
	makeCall := func() *messageOpt {
		msg := message.New()
		msg.MetaData.Store(message.ContextId, "17")
		return &messageOpt{Desc: desc, Message: msg}
	}
	a, b := makeCall(), makeCall()
	first, err := a.getContext()
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.getContext()
	if err != nil {
		t.Fatal(err)
	}
	a.releaseContext()
	a.releaseContext()
	if first.Err() == nil || second.Err() != nil || len(manager.ctxSet) != 1 {
		t.Fatal("first release affected another in-flight call")
	}
	b.releaseContext()
	if second.Err() == nil || len(manager.ctxSet) != 0 {
		t.Fatalf("finished calls retained %d context groups", len(manager.ctxSet))
	}
}

func TestContextCancelReuseAndClose(t *testing.T) {
	m := newContextManager()
	a, doneA, _ := m.Acquire(1)
	b, doneB, _ := m.Acquire(1)
	c, doneC, _ := m.Acquire(2)
	m.Cancel(1)
	m.Cancel(1)
	if a.Err() == nil || b.Err() == nil || c.Err() != nil {
		t.Fatal("cancel must affect exactly one group")
	}
	fresh, release, err := m.Acquire(1)
	if err != nil {
		t.Fatal(err)
	}
	doneA()
	doneB()
	if fresh.Err() != nil || len(m.ctxSet) != 2 {
		t.Fatal("stale release removed the new group")
	}
	m.Close()
	m.Close()
	if c.Err() == nil || fresh.Err() == nil || len(m.ctxSet) != 0 {
		t.Fatal("close left an active group")
	}
	doneC()
	release()
	if _, _, err := m.Acquire(2); err == nil {
		t.Fatal("acquired after close")
	}
}

func TestConcurrentContextRelease(t *testing.T) {
	m := newContextManager()
	var wg sync.WaitGroup
	for i := 0; i < 1000; i++ {
		_, release, err := m.Acquire(uint64(i % 7))
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(2)
		go func() { defer wg.Done(); release() }()
		go func(id uint64) { defer wg.Done(); m.Cancel(id); release() }(uint64(i % 5))
	}
	wg.Wait()
	if len(m.ctxSet) != 0 {
		t.Fatal("leaked context groups")
	}
}

type rejectCall struct{ plugin.AbstractServer }

func (*rejectCall) Call4S(_ *rpcctx.Context, _ []reflect.Value, _ perror.LErrorDesc) perror.LErrorDesc {
	return errorhandler.ErrPlugin
}

func TestContextDispatchCleanup(t *testing.T) {
	conn := new(transport.NilConn)
	s, err := newTestServer(conn)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterClass("test", new(testObject), nil); err != nil {
		t.Fatal(err)
	}
	m := conn.Source().(*connSourceDesc).ctxManager
	send := func(payload string) {
		t.Helper()
		msg := message.New()
		msg.SetMsgType(message.Call)
		msg.SetServiceName("test.SetUserId")
		msg.MetaData.Store(message.ContextId, "23")
		msg.AppendPayloads([]byte(payload))
		var frame container.Slice[byte]
		if err := message.Marshal(msg, &frame); err != nil {
			t.Fatal(err)
		}
		s.onMessage(conn, frame)
		if len(m.ctxSet) != 0 {
			t.Fatal("retained a completed call")
		}
	}
	send("1")
	send("invalid")
	s.pManager = newPluginManager([]plugin.ServerPlugin{new(rejectCall)})
	send("1")
	s.pManager = newPluginManager(nil)
	r := RpcServer{Prefix: "test", s: s}
	if err := r.HijackProcess("SetUserId", func(stub *Stub) { panic("test panic") }); err != nil {
		t.Fatal(err)
	}
	send("1")
	if err := s.taskPool.Stop(); err != nil {
		t.Fatal(err)
	}
	process, _ := s.services.LoadOk("test.SetUserId")
	process.Option.SyncCall = false
	process.Option.UseRawGoroutine = false
	send("1")
}
