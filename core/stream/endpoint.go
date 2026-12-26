package stream

import (
	"errors"
	"fmt"
	"io"
	"reflect"
	"sync/atomic"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
)

// Endpoint is the destination of Client.OpenStream. Use a fresh pointer per
// call. One goroutine may send while one receives. Close may run concurrently.
type Endpoint interface {
	clientMode() Mode
	streamBinding() *binding
}

type binding struct{ ptr atomic.Pointer[state] }

// Close cancels an unfinished call and releases any unread messages.
func (b *binding) Close() error {
	if st := b.ptr.Load(); st != nil {
		st.close()
	}
	return nil
}

func (e *binding) streamBinding() *binding { return e }

// Receiver receives a Watch response stream or a client upload on the server.
type Receiver[T any] struct{ binding }

func (*Receiver[T]) clientMode() Mode    { return ServerStreaming }
func (*Receiver[T]) serverMode() Mode    { return ClientStreaming }
func (r *Receiver[T]) Recv() (*T, error) { return receive[T](r.ptr.Load()) }

// Sender is injected into a server method returning a stream.
type Sender[T any] struct{ binding }

func (*Sender[T]) serverMode() Mode  { return ServerStreaming }
func (s *Sender[T]) Send(v *T) error { return send(s.ptr.Load(), v) }

// ClientStream uploads requests and receives exactly one result.
type ClientStream[Req, Res any] struct{ binding }

func (*ClientStream[Req, Res]) clientMode() Mode    { return ClientStreaming }
func (c *ClientStream[Req, Res]) Send(v *Req) error { return send(c.ptr.Load(), v) }
func (c *ClientStream[Req, Res]) CloseAndRecv() (*Res, error) {
	st := c.ptr.Load()
	if st == nil {
		return nil, ErrEndpoint
	}
	if !st.resultTaken.CompareAndSwap(false, true) {
		return nil, ErrClosed
	}
	// The server may have already returned before the final Send.
	if err := st.halfClose(); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	<-st.done
	if st.err != nil {
		return nil, st.err
	}
	out := new(Res)
	if err := st.codec.Unmarshal(st.result, out); err != nil {
		return nil, err
	}
	return out, nil
}

// BidiClient can continue receiving after CloseSend.
type BidiClient[Req, Res any] struct{ binding }

func (*BidiClient[Req, Res]) clientMode() Mode      { return Bidirectional }
func (b *BidiClient[Req, Res]) Send(v *Req) error   { return send(b.ptr.Load(), v) }
func (b *BidiClient[Req, Res]) Recv() (*Res, error) { return receive[Res](b.ptr.Load()) }
func (b *BidiClient[Req, Res]) CloseSend() error {
	if st := b.ptr.Load(); st != nil {
		return st.halfClose()
	}
	return ErrEndpoint
}

// BidiServer uses the same type parameter order as BidiClient.
type BidiServer[Req, Res any] struct{ binding }

func (*BidiServer[Req, Res]) serverMode() Mode      { return Bidirectional }
func (b *BidiServer[Req, Res]) Recv() (*Req, error) { return receive[Req](b.ptr.Load()) }
func (b *BidiServer[Req, Res]) Send(v *Res) error   { return send(b.ptr.Load(), v) }

func receive[T any](s *state) (*T, error) {
	if s == nil {
		return nil, ErrEndpoint
	}
	v := new(T)
	if err := s.recv(v); err != nil {
		return nil, err
	}
	return v, nil
}
func send[T any](s *state, v *T) error {
	if s == nil || v == nil {
		return ErrEndpoint
	}
	return s.send(v)
}

type serverEndpoint interface {
	serverMode() Mode
	streamBinding() *binding
}

// Describe validates a bound method and identifies its injected parameter.
func Describe(t reflect.Type) (Mode, error) {
	var mode Mode
	serverType := reflect.TypeOf((*serverEndpoint)(nil)).Elem()
	clientType := reflect.TypeOf((*Endpoint)(nil)).Elem()
	for i := 1; i < t.NumIn(); i++ {
		typ := t.In(i)
		if typ.Kind() == reflect.Struct && (reflect.PointerTo(typ).Implements(serverType) || reflect.PointerTo(typ).Implements(clientType)) {
			return Unary, ErrEndpoint
		}
		if !typ.Implements(serverType) && !typ.Implements(clientType) {
			continue
		}
		if i != 1 || typ.Kind() != reflect.Pointer {
			return Unary, ErrEndpoint
		}
		ep, ok := reflect.New(typ.Elem()).Interface().(serverEndpoint)
		if !ok {
			return Unary, ErrEndpoint
		}
		mode = ep.serverMode()
	}
	if mode == Unary {
		return mode, nil
	}
	inputs, outputs := 2, 1
	if mode == ServerStreaming {
		inputs++
	}
	if mode == ClientStreaming {
		outputs++
	}
	if t.NumIn() != inputs || t.NumOut() != outputs || t.IsVariadic() ||
		t.In(0) != reflect.TypeOf((*rpcctx.Context)(nil)) || t.Out(outputs-1) != reflect.TypeOf((*error)(nil)).Elem() {
		return Unary, fmt.Errorf("invalid streaming signature %v", t)
	}
	return mode, nil
}

// Arguments constructs the typed stream and decodes the single Watch request,
// including zero-length Protobuf messages. Check the registered mode first.
func (in *Incoming) Arguments(ctx *rpcctx.Context, t reflect.Type) ([]reflect.Value, error) {
	ep := reflect.New(t.In(1).Elem())
	ep.Interface().(serverEndpoint).streamBinding().ptr.Store(in.st)
	args := []reflect.Value{reflect.ValueOf(ctx), ep}
	if in.Mode == ServerStreaming {
		reqType := t.In(2)
		ptr := reqType.Kind() == reflect.Pointer
		if ptr {
			reqType = reqType.Elem()
		}
		req := reflect.New(reqType)
		if err := in.st.codec.Unmarshal(in.Request.Payloads(), req.Interface()); err != nil {
			return nil, err
		}
		if !ptr {
			req = req.Elem()
		}
		args = append(args, req)
	}
	return args, nil
}
