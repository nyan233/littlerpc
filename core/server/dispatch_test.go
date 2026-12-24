package server

import (
	"context"
	"reflect"
	"strconv"
	"testing"
	"time"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/metadata"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/container"
	"github.com/nyan233/littlerpc/core/middle/plugin"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/stretchr/testify/require"
)

type dispatchService struct{}

func (*dispatchService) Check(ctx *rpcctx.Context, n int) (bool, error) {
	return n == 42 && ctx.Err() == context.Canceled, nil
}

func TestReadReactors(t *testing.T) {
	for _, network := range []string{transport.DDIOTCP, transport.DDIOUDS} {
		t.Run(network, func(t *testing.T) {
			s := New(WithNetwork(network), WithExecPoolArgument(1, 1, 8))
			defer s.taskPool.Stop()
			require.NoError(t, s.RegisterClass("pooled", new(dispatchService), nil))
			require.Equal(t, 1, s.readReactors(1))
			require.Equal(t, 2, s.readReactors(8))
			require.Equal(t, 3, s.readReactors(9))

			// One inline method can block the read loop for all other methods.
			require.NoError(t, s.RegisterClass("inline", new(dispatchService), map[string]metadata.ProcessOption{
				"Check": {SyncCall: true},
			}))
			require.Zero(t, s.readReactors(8))
		})
	}
	for _, opt := range []Option{WithNetwork("custom"), WithDefaultProcessOption(metadata.ProcessOption{SyncCall: true})} {
		s := New(opt, WithExecPoolArgument(1, 1, 8))
		defer s.taskPool.Stop()
		require.Zero(t, s.readReactors(8))
	}
}

type replyConn struct {
	transport.NilConn
	replies chan []byte
}

func (c *replyConn) Write(p []byte) (int, error) {
	c.replies <- append([]byte(nil), p...)
	return len(p), nil
}

func (c *replyConn) next(t *testing.T) *message.Message {
	t.Helper()
	select {
	case data := <-c.replies:
		msg := message.New()
		require.NoError(t, message.Unmarshal(data, msg))
		return msg
	case <-time.After(3 * time.Second):
		t.Fatal("missing reply")
		return nil
	}
}

func dispatchFrame(t *testing.T, id uint64, typ byte, payload string) []byte {
	t.Helper()
	msg := message.New()
	msg.SetMsgId(id)
	msg.SetMsgType(typ)
	msg.SetServiceName("test.Check")
	msg.MetaData.Store(message.ContextId, strconv.FormatUint(id, 10))
	if typ == message.Call {
		msg.AppendPayloads([]byte(payload))
	}
	var wire container.Slice[byte]
	require.NoError(t, message.Marshal(msg, &wire))
	return wire
}

func TestQueuedCallDecodesAfterCancellation(t *testing.T) {
	s := New(WithOpenLogger(false), WithExecPoolArgument(1, 1, 8))
	defer s.taskPool.Stop()
	require.NoError(t, s.RegisterClass("test", new(dispatchService), nil))
	conn := &replyConn{replies: make(chan []byte, 3)}
	s.onOpen(conn)
	batch := dispatchFrame(t, 1, message.Call, "42")
	batch = append(batch, dispatchFrame(t, 2, message.Call, "invalid")...)
	batch = append(batch, dispatchFrame(t, 1, message.ContextCancel, "")...)

	// Hold the only worker. Cancellation must still reach the first call,
	// and even an invalid argument must wait for the worker to decode it.
	resume := make(chan struct{})
	require.NoError(t, s.taskPool.Push("test.Check", func() { <-resume }))
	s.onMessage(conn, batch)
	close(resume)

	ack := conn.next(t)
	require.Equal(t, message.ContextCancel, ack.GetMsgType())
	require.Equal(t, uint64(1), ack.GetMsgId())
	result := conn.next(t)
	require.Equal(t, uint64(1), result.GetMsgId())
	require.Equal(t, "true", string(result.Payloads()))
	failure := conn.next(t)
	require.Equal(t, uint64(2), failure.GetMsgId())
	require.Equal(t, strconv.Itoa(perror.CodecMarshalErr), failure.MetaData.Load(message.ErrorCode))
}

func TestCallPluginSeesInvalidContext(t *testing.T) {
	s := New(WithOpenLogger(false), WithExecPoolArgument(1, 1, 8), WithPlugin(new(rejectCall)))
	defer s.taskPool.Stop()
	require.NoError(t, s.RegisterClass("test", new(dispatchService), nil))
	conn := &replyConn{replies: make(chan []byte, 1)}
	s.onOpen(conn)
	msg := message.New()
	msg.SetMsgType(message.Call)
	msg.SetServiceName("test.Check")
	msg.MetaData.Store(message.ContextId, "invalid")
	msg.AppendPayloads([]byte("42"))
	var wire container.Slice[byte]
	require.NoError(t, message.Marshal(msg, &wire))
	s.onMessage(conn, wire)
	require.Equal(t, strconv.Itoa(errorhandler.ErrPlugin.Code()), conn.next(t).MetaData.Load(message.ErrorCode))
}

type reusableInput struct {
	Value int
	reset chan struct{}
}

func (in *reusableInput) Reset() {
	if in.reset != nil {
		close(in.reset)
	}
	*in = reusableInput{}
}

type reusableService struct{}

func (*reusableService) Check(_ *rpcctx.Context, in *reusableInput) error { return nil }

type panicOnFirstArgument struct {
	plugin.AbstractServer
	reset chan struct{}
}

func (p *panicOnFirstArgument) Call4S(_ *rpcctx.Context, args []reflect.Value, err perror.LErrorDesc) perror.LErrorDesc {
	if err == nil && args[1].Interface().(*reusableInput).Value == 1 {
		args[1].Interface().(*reusableInput).reset = p.reset
		panic("plugin failed")
	}
	return nil
}

func TestQueuedCallPluginPanicRepliesToOnlyThatCall(t *testing.T) {
	p := &panicOnFirstArgument{reset: make(chan struct{})}
	s := New(WithOpenLogger(false), WithExecPoolArgument(1, 1, 8), WithPlugin(p))
	defer s.taskPool.Stop()
	require.NoError(t, s.RegisterClass("test", new(reusableService), map[string]metadata.ProcessOption{
		"Check": {CompleteReUsage: true},
	}))
	conn := &replyConn{replies: make(chan []byte, 2)}
	s.onOpen(conn)
	batch := dispatchFrame(t, 1, message.Call, `{"Value":1}`)
	batch = append(batch, dispatchFrame(t, 2, message.Call, `{"Value":2}`)...)
	s.onMessage(conn, batch)

	failure := conn.next(t)
	require.Equal(t, uint64(1), failure.GetMsgId())
	require.NotEqual(t, strconv.Itoa(perror.Success), failure.MetaData.Load(message.ErrorCode))
	result := conn.next(t)
	require.Equal(t, uint64(2), result.GetMsgId())
	require.Equal(t, strconv.Itoa(perror.Success), result.MetaData.Load(message.ErrorCode))
	select {
	case <-p.reset:
	default:
		t.Fatal("reusable argument was not reset after plugin panic")
	}
}
