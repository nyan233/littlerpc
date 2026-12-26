package client

import (
	"errors"
	"fmt"
	"strconv"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/msgwriter"
	"github.com/nyan233/littlerpc/core/common/sharedpool"
	"github.com/nyan233/littlerpc/core/middle/packer"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/stream"
)

var _ stream.Transport = (*connSource)(nil)

func (cs *connSource) WriteMessage(m *message.Message) error {
	err := msgwriter.NewLRPCNoMux().Write(msgwriter.Argument{
		Message: m, Conn: cs, Encoder: packer.Get(message.DefaultPacker), EHandle: errorhandler.DefaultErrHandler,
	}, message.MagicNumber)
	if err != nil && err.Code() == perror.ConnectionErr {
		_ = cs.Close()
	}
	return err
}

func (cs *connSource) ReleaseMessage(m *message.Message) { cs.parser.FreeMessage(m) }

// OpenStream selects a connection once, then waits for the server to accept
// the method. Pass one request for a Receiver, nil for ClientStream/BidiClient.
// Read to completion or Close the endpoint, even when the context never expires.
func (c *Client) OpenStream(service string, opts []CallOption, ctx *rpcctx.Context, req any, dst stream.Endpoint) error {
	if ctx == nil || ctx.OriginCtx == nil {
		return fmt.Errorf("stream requires a context")
	}
	rpc, err := c.newCall(ctx, service, opts)
	if err != nil {
		return err
	}
	observer := &streamCall{rpc: &rpc, id: rpc.request.GetMsgId()}
	if e := observer.open(ctx, req, dst); e != nil {
		if rpc.request == nil {
			// Sent ran, but the peer rejected the call or the handshake failed.
			observer.Finished(e)
		} else {
			rpc.release()
		}
		return e
	}
	// The session now owns the active-call reference, including silent watches.
	return nil
}

type streamCall struct {
	rpc *call
	id  uint64
}

func (sc *streamCall) open(ctx *rpcctx.Context, req any, dst stream.Endpoint) error {
	r := sc.rpc
	if r.conn.isHalfClosed() {
		return stream.ErrConnection
	}
	if r.cfg.Packer.Scheme() != message.DefaultPacker || !msgwriter.SupportsStream(r.cfg.Writer) {
		return fmt.Errorf("stream requires the native NoMux writer and text packer")
	}
	pm := r.client.pluginManager
	if err := pm.Request4C(r.pluginCtx, req, r.request); err != nil {
		return err
	}
	ctx.Header.Range(func(k, v string) bool {
		if !stream.IsReservedHeader(k) {
			r.request.MetaData.Store(k, v)
		}
		return true
	})
	if req != nil {
		if err := r.encodeValues([]any{req}); err != nil {
			_ = pm.Send4C(r.pluginCtx, r.request, err)
			return err
		}
	}
	if err := pm.Send4C(r.pluginCtx, r.request, nil); err != nil {
		return err
	}
	return r.conn.session.Open(ctx.OriginCtx, stream.OpenSpec{Request: r.request, Codec: r.cfg.Codec, Observer: sc}, dst)
}

func (sc *streamCall) desc(err error) perror.LErrorDesc {
	if err == nil {
		return nil
	}
	var d perror.LErrorDesc
	if errors.As(err, &d) {
		return d
	}
	return sc.rpc.client.eHandle.LNewErrorDesc(perror.ClientError, err.Error())
}

func (sc *streamCall) Sent(err error) error {
	r := sc.rpc
	defer func() { sharedpool.PutMessage(r.request); r.request = nil }()
	return r.client.pluginManager.AfterSend4C(r.pluginCtx, r.request, sc.desc(err))
}

func (sc *streamCall) Finished(err error) {
	r := sc.rpc
	defer r.release()
	if r.conn.isHalfClosed() && r.conn.HaveNWait() == 0 {
		_ = r.conn.Close()
	}
	if r.pluginCtx == nil {
		return
	}
	m := sharedpool.GetMessage()
	defer sharedpool.PutMessage(m)
	m.SetMsgType(message.Return)
	m.SetMsgId(sc.id)
	d := sc.desc(err)
	code := perror.Success
	if d != nil {
		code = d.Code()
		m.MetaData.Store(message.ErrorMessage, d.Message())
	}
	m.MetaData.Store(message.ErrorCode, strconv.Itoa(code))
	pm := r.client.pluginManager
	if pm.Receive4C(r.pluginCtx, m, nil) == nil {
		_ = pm.AfterReceive4C(r.pluginCtx, nil, d)
	}
}
