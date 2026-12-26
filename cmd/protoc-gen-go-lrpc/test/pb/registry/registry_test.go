package registry

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/nyan233/littlerpc/core/client"
	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/middle/codec"
	"github.com/nyan233/littlerpc/core/middle/ns"
	"github.com/nyan233/littlerpc/core/server"
	"github.com/nyan233/littlerpc/core/stream"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

type protobuf struct{}

func (protobuf) Scheme() string                     { return "protobuf" }
func (protobuf) Marshal(v any) ([]byte, error)      { return proto.Marshal(v.(proto.Message)) }
func (protobuf) Unmarshal(data []byte, v any) error { return proto.Unmarshal(data, v.(proto.Message)) }

func init() { codec.Register(protobuf{}) }

type registry struct{}

type health struct{}

func (*health) Check(_ *rpcctx.Context, _ *emptypb.Empty) (*emptypb.Empty, error) {
	return &emptypb.Empty{}, nil
}

func (*registry) List(_ *rpcctx.Context, r *ListRequest) (*Snapshot, error) {
	return &Snapshot{Revision: 1, Entries: []*Entry{{Key: r.Prefix}}}, nil
}

func (*registry) Watch(_ *rpcctx.Context, out *stream.Sender[ChangeBatch], r *WatchRequest) error {
	for i := int64(0); i < 50; i++ {
		if err := out.Send(&ChangeBatch{Revision: r.AfterRevision + i}); err != nil {
			return err
		}
	}
	return nil
}

func (*registry) Publish(_ *rpcctx.Context, in *stream.Receiver[ChangeBatch]) (*PublishResult, error) {
	result := &PublishResult{}
	for {
		_, err := in.Recv()
		if err == io.EOF {
			return result, nil
		}
		if err != nil {
			return nil, err
		}
		result.AppliedBatches++
	}
}

func (*registry) Subscribe(_ *rpcctx.Context, ch *stream.BidiServer[WatchCommand, WatchReply]) error {
	for {
		cmd, err := ch.Recv()
		if err == io.EOF {
			return ch.Send(&WatchReply{WatchId: 99})
		}
		if err != nil {
			return err
		}
		if err := ch.Send(&WatchReply{WatchId: cmd.WatchId}); err != nil {
			return err
		}
	}
}

// A unary service in a mixed file must not require OpenStream.
type unaryOnly struct{}

func (unaryOnly) Request2(string, []client.CallOption, int, ...interface{}) error { return nil }

func TestGeneratedRegistry(t *testing.T) {
	t.Run("NoMux", func(t *testing.T) { testRegistry(t, client.WithNoMuxWriter()) })
	t.Run("Mux", func(t *testing.T) { testRegistry(t, client.WithMuxWriter()) })
}

func testRegistry(t *testing.T, writer client.Option) {
	_ = NewHealth(unaryOnly{})
	var _ RegistryServer = UnImplRegistryServer{}
	methods := RegistryServerDesc.ServiceMethods["Registry"]
	for i, want := range []stream.Mode{stream.Unary, stream.ServerStreaming, stream.ClientStreaming, stream.Bidirectional} {
		if len(methods) != 4 || methods[i].Stream != want {
			t.Fatalf("unexpected descriptor: %+v", methods)
		}
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	s := server.New(server.WithAddressServer(addr), server.WithOpenLogger(false))
	if err := RegisterRegistryServer(s, new(registry), nil); err != nil {
		t.Fatal(err)
	}
	if err := RegisterHealthServer(s, new(health), nil); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Service() }()
	ctx, cancel := rpcctx.WithTimeout(rpcctx.Background(), 5*time.Second)
	defer cancel()
	for {
		if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			conn.Close()
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case err := <-done:
			t.Fatalf("server: %v", err)
		case <-time.After(time.Millisecond):
		}
	}
	defer func() {
		_ = s.Stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	c, err := client.New(client.WithNsStorage(ns.NewFixedStorage([]string{addr})), client.WithCodec("protobuf"), writer)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	api := NewRegistry(c)
	if result, err := NewHealth(c).Check(ctx, &emptypb.Empty{}); err != nil || result == nil {
		t.Fatalf("empty unary: %v %v", result, err)
	}
	// An empty request and the first reply both encode to zero bytes.
	rx, err := api.Watch(ctx, &WatchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer rx.Close()
	snap, err := api.List(ctx, &ListRequest{Prefix: "/service"})
	if err != nil || len(snap.Entries) != 1 || snap.Entries[0].Key != "/service" {
		t.Fatalf("list %v %v", snap, err)
	}
	for i := int64(0); i < 50; i++ {
		ev, err := rx.Recv()
		if err != nil || ev.Revision != i {
			t.Fatalf("watch %d: %v %v", i, ev, err)
		}
	}
	if _, err := rx.Recv(); err != io.EOF {
		t.Fatalf("watch end: %v", err)
	}

	for _, count := range []uint64{0, 80} {
		tx, err := api.Publish(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for i := uint64(0); i < count; i++ {
			if err := tx.Send(&ChangeBatch{}); err != nil {
				t.Fatal(err)
			}
		}
		res, err := tx.CloseAndRecv()
		if err != nil || res.AppliedBatches != count {
			t.Fatalf("publish %d: %v %v", count, res, err)
		}
	}
	ch, err := api.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	for i := uint64(0); i < 25; i++ {
		if err := ch.Send(&WatchCommand{WatchId: i}); err != nil {
			t.Fatal(err)
		}
		res, err := ch.Recv()
		if err != nil || res.WatchId != i {
			t.Fatalf("subscribe %d: %v %v", i, res, err)
		}
	}
	if err := ch.CloseSend(); err != nil {
		t.Fatal(err)
	}
	res, err := ch.Recv()
	if err != nil || res.WatchId != 99 {
		t.Fatalf("after half close: %v %v", res, err)
	}
	if _, err := ch.Recv(); err != io.EOF {
		t.Fatal(err)
	}
}
