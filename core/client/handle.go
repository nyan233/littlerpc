package client

import (
	"math"
	"strconv"

	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/msgwriter"
	"github.com/nyan233/littlerpc/core/common/sharedpool"
	"github.com/nyan233/littlerpc/core/common/utils/debug"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/utils/convert"
)

type callContextError struct {
	perror.LErrorDesc
	cause error
}

func (e *callContextError) Unwrap() error { return e.cause }

func (c *Client) contextError(cause error) perror.LErrorDesc {
	return &callContextError{c.eHandle.LNewErrorDesc(perror.ClientError, cause.Error()), cause}
}

func (rpc *call) exchange() perror.LErrorDesc {
	if cause := rpc.ctx.Err(); cause != nil {
		return rpc.receive(rpc.client.contextError(cause))
	}
	if err := rpc.client.pluginManager.Send4C(rpc.pluginCtx, rpc.request, nil); err != nil {
		return err
	}
	id := rpc.request.GetMsgId()
	notify, err := rpc.send(id)
	if err != nil {
		return err
	}
	result := rpc.wait(id, notify)
	if result.Error != nil {
		return rpc.receive(result.Error)
	}
	rpc.response = result.Message
	if err := rpc.unpack(); err != nil {
		return rpc.receive(err)
	}
	return nil
}

func (rpc *call) send(id uint64) (waiter chan Complete, err perror.LErrorDesc) {
	notify := make(chan Complete, 1)
	if !rpc.conn.BindNotifyChannel(id, notify) {
		return nil, rpc.client.eHandle.LWarpErrorDesc(errorhandler.ErrConnection, "connection closed")
	}
	// 写入或 AfterSend4C 失败时，响应或断连通知可能已经取得了这个等待者。
	defer func() {
		if waiter == nil {
			rpc.conn.discardReply(id, notify)
		}
	}()
	if err := rpc.write(rpc.request); err != nil {
		return nil, err
	}
	return notify, nil
}

func (cs *connSource) discardReply(id uint64, notify chan Complete) {
	ch, closeConn := cs.takeNotify(id, notify)
	if ch == nil {
		if msg := (<-notify).Message; msg != nil {
			cs.parser.FreeMessage(msg)
		}
	} else if closeConn {
		_ = cs.Close()
	}
}

func (rpc *call) wait(id uint64, notify chan Complete) Complete {
	select {
	case result := <-notify:
		return result
	case <-rpc.ctx.Done():
		ch, closeConn := rpc.conn.takeNotify(id, notify)
		if ch == nil {
			// 回复或断连先取得了等待者，优先返回已有结果。
			return <-notify
		}
		if closeConn {
			defer rpc.conn.Close()
		}
		rpc.sendCancel(id)
		return Complete{Error: rpc.client.contextError(rpc.ctx.Err())}
	}
}

func (rpc *call) unpack() perror.LErrorDesc {
	rsp := rpc.response
	if scheme := rsp.MetaData.Load(message.PackerScheme); scheme == "" || scheme == message.DefaultPacker {
		return nil
	}
	data, err := rpc.cfg.Packer.UnPacket(rsp.Payloads())
	if err != nil {
		return rpc.client.eHandle.LNewErrorDesc(perror.ClientError, "UnPacket failed", err)
	}
	rsp.ReWritePayload(data)
	return nil
}

// 取消消息复用原调用的 ID，无需再注册等待者。
func (rpc *call) sendCancel(id uint64) {
	msg := sharedpool.GetMessage()
	defer sharedpool.PutMessage(msg)
	msg.SetMsgType(message.ContextCancel)
	msg.SetMsgId(id)
	msg.MetaData.Store(message.ContextId, strconv.FormatUint(rpc.ctxID, 10))
	if err := rpc.client.pluginManager.Send4C(rpc.pluginCtx, msg, nil); err == nil {
		_ = rpc.write(msg)
	}
}

func (rpc *call) write(msg *message.Message) perror.LErrorDesc {
	c := rpc.client
	writeErr := rpc.cfg.Writer.Write(msgwriter.Argument{
		Message: msg,
		Conn:    rpc.conn,
		Encoder: rpc.cfg.Packer,
		OnDebug: debug.MessageDebug(c.logger, false),
		EHandle: c.eHandle,
	}, math.MaxUint8)
	if err := c.pluginManager.AfterSend4C(rpc.pluginCtx, msg, writeErr); err != nil {
		return err
	}
	if writeErr == nil {
		return nil
	}
	switch writeErr.Code() {
	case perror.UnsafeOption, perror.MessageEncodingFailed:
		_ = rpc.conn.Close()
	default:
		c.logger.Warn("LRPC: sendMessage Writer.Write return error: %v", writeErr)
	}
	return c.eHandle.LWarpErrorDesc(writeErr, "sendMessage usage Writer.Write failed")
}

func (c *Client) handleReturnError(msg *message.Message) perror.LErrorDesc {
	code := msg.MetaData.Load(message.ErrorCode)
	if code == "" {
		return nil
	}
	errCode, err := strconv.Atoi(code)
	if err != nil {
		return perror.LWarpStdError(errorhandler.ErrClient, err.Error())
	}
	if errCode == perror.Success {
		return nil
	}
	desc := c.eHandle.LNewErrorDesc(errCode, msg.MetaData.Load(message.ErrorMessage))
	if more := msg.MetaData.Load(message.ErrorMore); more != "" {
		if err := desc.UnmarshalMores(convert.StringToBytes(more)); err != nil {
			return c.eHandle.LWarpErrorDesc(errorhandler.ErrClient, err.Error())
		}
	}
	return desc
}
