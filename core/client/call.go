package client

import (
	"strconv"
	"sync/atomic"

	context2 "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/sharedpool"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

// 一次调用独占一对消息，连接可同时承载其他调用。
type call struct {
	client            *Client
	cfg               *callConfig
	conn              *connSource
	request, response *message.Message
	ctx, pluginCtx    *context2.Context
	ctxID             uint64
}

func (c *Client) newCall(ctx *context2.Context, service string, opts []CallOption) (call, perror.LErrorDesc) {
	cfg := c.newCallConfig(opts)
	if cfg.Codec == nil {
		return call{}, c.eHandle.LNewErrorDesc(perror.ClientError, "unregistered codec")
	}
	if cfg.Packer == nil {
		return call{}, c.eHandle.LNewErrorDesc(perror.ClientError, "unregistered packer")
	}
	conn, err := c.acquireConn(ctx, service, cfg.Addr)
	if err != nil {
		return call{}, err
	}
	req := sharedpool.GetMessage()
	req.SetServiceName(service)
	req.SetMsgType(message.Call)
	req.SetMsgId(conn.GetMsgId())
	if scheme := cfg.Codec.Scheme(); scheme != message.DefaultCodec {
		req.MetaData.Store(message.CodecScheme, scheme)
	}
	if scheme := cfg.Packer.Scheme(); scheme != message.DefaultPacker {
		req.MetaData.Store(message.PackerScheme, scheme)
	}
	rpc := call{client: c, cfg: cfg, conn: conn, request: req}
	if c.pluginManager.Size() > 0 {
		rpc.pluginCtx = c.pluginManager.GetContext()
	}
	return rpc, nil
}

func (rpc *call) release() {
	if rpc.response != nil {
		rpc.conn.parser.FreeMessage(rpc.response)
	}
	if rpc.pluginCtx != nil {
		rpc.client.pluginManager.FreeContext(rpc.pluginCtx)
	}
	sharedpool.PutMessage(rpc.request)
	if rpc.client.cfg.IdleConnTimeout > 0 {
		rpc.client.endCall(rpc.conn)
	}
}

func (rpc *call) setContext(ctx *context2.Context) {
	rpc.ctx = ctx
	ctx.Header.Range(func(k, v string) bool {
		if k != message.ContextId {
			rpc.request.MetaData.Store(k, v)
		}
		return true
	})
	if ctx.Done() != nil {
		rpc.ctxID = atomic.AddUint64(&rpc.client.contextInitId, 1)
		rpc.request.MetaData.Store(message.ContextId, strconv.FormatUint(rpc.ctxID, 10))
	}
}

func (rpc *call) exchangeArgs(args []any) perror.LErrorDesc {
	if rpc.pluginCtx != nil {
		if err := rpc.client.pluginManager.Request4C(rpc.pluginCtx, args, rpc.request); err != nil {
			return err
		}
	}
	return rpc.exchangeValues(args[0].(*context2.Context), args[1:]...)
}

func (rpc *call) exchangeValues(ctx *context2.Context, args ...any) perror.LErrorDesc {
	rpc.setContext(ctx)
	if err := rpc.encodeValues(args); err != nil {
		_ = rpc.client.pluginManager.Send4C(rpc.pluginCtx, rpc.request, err)
		return err
	}
	return rpc.exchange()
}

func (rpc *call) exchangeBytes(ctx *context2.Context, args ...[]byte) perror.LErrorDesc {
	rpc.setContext(ctx)
	for _, arg := range args {
		rpc.request.AppendPayloads(arg)
	}
	return rpc.exchange()
}

func (rpc *call) encodeValues(args []any) perror.LErrorDesc {
	for _, arg := range args {
		data, err := rpc.cfg.Codec.Marshal(arg)
		if err != nil {
			return rpc.client.eHandle.LWarpErrorDesc(errorhandler.ErrCodecMarshalError, "client error", err.Error())
		}
		rpc.request.AppendPayloads(data)
	}
	return nil
}

func (rpc *call) decodeValues(results ...any) perror.LErrorDesc {
	for iter := rpc.response.PayloadsIterator(); iter.Next(); {
		if len(results) == 0 {
			return rpc.client.eHandle.LWarpErrorDesc(errorhandler.ErrClient, "unexpected RPC response value")
		}
		if err := rpc.decodeValue(iter.Take(), results[0]); err != nil {
			return err
		}
		results = results[1:]
	}
	return rpc.client.handleReturnError(rpc.response)
}

func (rpc *call) readPayloads() [][]byte {
	iter := rpc.response.PayloadsIterator()
	if iter.Tail() == 0 {
		return nil
	}
	results := make([][]byte, iter.Tail())
	for i := range results {
		// 响应会交还解析器，空载荷保留其返回值位置。
		results[i] = append([]byte(nil), iter.Take()...)
	}
	return results
}

func (rpc *call) decodeValue(data []byte, dst any) perror.LErrorDesc {
	if len(data) == 0 {
		return nil
	}
	if err := rpc.cfg.Codec.Unmarshal(data, dst); err != nil {
		return rpc.client.eHandle.LWarpErrorDesc(errorhandler.ErrCodecUnMarshalError, "cc.Codec.Unmarshal failed", err.Error())
	}
	return nil
}

func (rpc *call) readBytes() ([]byte, perror.LErrorDesc) {
	iter := rpc.response.PayloadsIterator()
	var data []byte
	var err perror.LErrorDesc
	if iter.Tail() > 1 {
		err = rpc.client.eHandle.LWarpErrorDesc(errorhandler.ErrClient, "unexpected RPC response value")
	} else {
		err = rpc.client.handleReturnError(rpc.response)
		if iter.Next() && (err == nil || rpc.pluginCtx != nil) {
			// 解析器会回收响应消息，调用方需要独立的字节切片。
			data = append([]byte(nil), iter.Take()...)
		}
	}
	if rpc.pluginCtx != nil {
		err = rpc.afterReceive(data, err)
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Receive4C 接收传输和解压错误，解码及业务错误交给 AfterReceive4C。
func (rpc *call) receive(err perror.LErrorDesc) perror.LErrorDesc {
	if pErr := rpc.client.pluginManager.Receive4C(rpc.pluginCtx, rpc.response, err); pErr != nil {
		return rpc.client.eHandle.LWarpErrorDesc(errorhandler.ErrPlugin, pErr)
	}
	return err
}

func (rpc *call) afterReceive(results any, err perror.LErrorDesc) perror.LErrorDesc {
	if pErr := rpc.receive(nil); pErr != nil {
		return pErr
	}
	if pErr := rpc.client.pluginManager.AfterReceive4C(rpc.pluginCtx, results, err); pErr != nil {
		return pErr
	}
	return err
}
