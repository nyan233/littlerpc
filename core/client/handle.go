package client

import (
	context2 "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/msgwriter"
	"github.com/nyan233/littlerpc/core/common/sharedpool"
	"github.com/nyan233/littlerpc/core/common/utils/debug"
	error2 "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/utils/convert"
	"math"
	"strconv"
	"sync/atomic"
)

func (c *Client) handleReturnError(msg *message.Message) error2.LErrorDesc {
	var errCode int
	var err error
	if errCodeStr := msg.MetaData.Load(message.ErrorCode); errCodeStr == "" {
		errCode = error2.Success
	} else {
		errCode, err = strconv.Atoi(errCodeStr)
		if err != nil {
			return error2.LWarpStdError(errorhandler.ErrClient, err.Error())
		}
	}
	// Success表示无错误
	if errCode == error2.Success {
		return nil
	}
	var errMessage string
	if errMessage = msg.MetaData.Load(message.ErrorMessage); errCode == errorhandler.Success.Code() && errMessage == "" {
		errMessage = errorhandler.Success.Message()
	}
	desc := c.eHandle.LNewErrorDesc(errCode, errMessage)
	moresBinStr := msg.MetaData.Load(message.ErrorMore)
	if moresBinStr != "" {
		err := desc.UnmarshalMores(convert.StringToBytes(moresBinStr))
		if err != nil {
			return c.eHandle.LWarpErrorDesc(errorhandler.ErrClient, err.Error())
		}
	}
	return desc
}

func (c *Client) processReqList(cc *callConfig, reqList []interface{}, msg *message.Message, ctxId *uint64) (*context2.Context, error2.LErrorDesc) {
	ctx := reqList[0].(*context2.Context)
	if ctx.Done() != nil {
		*ctxId = c.getContextId()
	}
	ctx.Header.Range(func(k string, v string) (next bool) {
		if k != message.ContextId {
			msg.MetaData.Store(k, v)
		}
		return true
	})
	for _, v := range reqList[1:] {
		bytes, err := cc.Codec.Marshal(v)
		if err != nil {
			return nil, c.eHandle.LWarpErrorDesc(errorhandler.ErrCodecMarshalError,
				"client error", err.Error())
		}
		msg.AppendPayloads(bytes)
	}
	return ctx, nil
}

func (c *Client) processRsp(cc *callConfig, msg *message.Message, rspList []interface{}) error2.LErrorDesc {
	// 没有参数布局则表示该过程之后一个error类型的返回值
	// 但error是不在返回值列表中处理的
	for iter := msg.PayloadsIterator(); iter.Next(); {
		if len(rspList) == 0 {
			return c.eHandle.LWarpErrorDesc(errorhandler.ErrClient, "unexpected RPC response value")
		}
		var (
			rspBytes = iter.Take()
			err      error
		)
		if len(rspBytes) == 0 {
			rspList = rspList[1:]
			continue
		}
		err = cc.Codec.Unmarshal(rspBytes, rspList[0])
		if err != nil {
			return c.eHandle.LWarpErrorDesc(errorhandler.ErrCodecUnMarshalError, "cc.Codec.Unmarshal failed", err.Error())
		}
		rspList = rspList[1:]
	}
	return c.handleReturnError(msg)
}

func (c *Client) processRawResponse(cc *callConfig, msg *message.Message) ([]interface{}, error2.LErrorDesc) {
	var replies []interface{}
	for iter := msg.PayloadsIterator(); iter.Next(); {
		var reply interface{}
		if data := iter.Take(); len(data) != 0 {
			if err := cc.Codec.Unmarshal(data, &reply); err != nil {
				return nil, c.eHandle.LWarpErrorDesc(errorhandler.ErrCodecUnMarshalError, "cc.Codec.Unmarshal failed", err.Error())
			}
		}
		replies = append(replies, reply)
	}
	return replies, c.handleReturnError(msg)
}

type callContextError struct {
	error2.LErrorDesc
	cause error
}

func (e *callContextError) Unwrap() error { return e.cause }

func (c *Client) contextError(cause error) error2.LErrorDesc {
	return &callContextError{c.eHandle.LNewErrorDesc(error2.ClientError, cause.Error()), cause}
}

func (c *Client) sendMessage(cs *connSource, cc *callConfig, pCtx *context2.Context, cctx *context2.Context, ctxId uint64, req *message.Message, callback func(rsp *message.Message)) (err error2.LErrorDesc) {
	if cause := cctx.Err(); cause != nil {
		// Request4C has already run. Report this terminal result even though
		// cancellation happened before the call was sent.
		err = c.contextError(cause)
		if pErr := c.pluginManager.Receive4C(pCtx, nil, err); pErr != nil {
			return c.eHandle.LWarpErrorDesc(errorhandler.ErrPlugin, pErr)
		}
		return err
	}
	if err := c.pluginManager.Send4C(pCtx, req, nil); err != nil {
		return err
	}
	id := req.GetMsgId()
	notify := make(chan Complete, 1)
	if !cs.BindNotifyChannel(id, notify) {
		return c.eHandle.LWarpErrorDesc(errorhandler.ErrConnection, "connection closed")
	}
	// On a write or plugin failure, either withdraw our waiter or drain the
	// completion already claimed by a reply or connection shutdown.
	pending := true
	defer func() {
		if !pending {
			return
		}
		ch, closeConn := cs.takeNotify(id, notify)
		if ch == nil {
			if msg := (<-notify).Message; msg != nil {
				cs.parser.FreeMessage(msg)
			}
		} else if closeConn {
			_ = cs.ConnAdapter.Close()
		}
	}()
	if err = c.writeMessage(cs, cc, pCtx, req); err != nil {
		return err
	}

	var rsp *message.Message
	defer func() {
		if rsp != nil {
			defer cs.parser.FreeMessage(rsp)
		}
		if pErr := c.pluginManager.Receive4C(pCtx, rsp, err); pErr != nil {
			err = c.eHandle.LWarpErrorDesc(errorhandler.ErrPlugin, pErr)
		}
	}()
	var result Complete
	select {
	case result = <-notify:
	case <-cctx.Done():
		if ch, closeConn := cs.takeNotify(id, notify); ch != nil {
			pending = false
			if closeConn {
				defer cs.ConnAdapter.Close()
			}
			c.sendCancel(cs, cc, pCtx, id, ctxId)
			return c.contextError(cctx.Err())
		}
		// A reply or close claimed the call before cancellation.
		result = <-notify
	}
	pending = false
	if result.Error != nil {
		return result.Error
	}
	rsp = result.Message
	if packer := rsp.MetaData.Load(message.PackerScheme); packer != "" && packer != message.DefaultPacker {
		packet, err := cc.Packer.UnPacket(rsp.Payloads())
		if err != nil {
			return c.eHandle.LNewErrorDesc(error2.ClientError, "UnPacket failed", err)
		}
		rsp.ReWritePayload(packet)
	}
	callback(rsp)
	return nil
}

// Cancellation is best effort. It reuses the call's IDs but has no waiter.
func (c *Client) sendCancel(cs *connSource, cc *callConfig, pCtx *context2.Context, id, ctxId uint64) {
	msg := sharedpool.GetMessage()
	defer sharedpool.PutMessage(msg)
	msg.Reset()
	msg.SetMsgType(message.ContextCancel)
	msg.SetMsgId(id)
	msg.MetaData.Store(message.ContextId, strconv.FormatUint(ctxId, 10))
	if err := c.pluginManager.Send4C(pCtx, msg, nil); err == nil {
		_ = c.writeMessage(cs, cc, pCtx, msg)
	}
}

func (c *Client) writeMessage(cs *connSource, cc *callConfig, pCtx *context2.Context, req *message.Message) (err error2.LErrorDesc) {
	writeErr := cc.Writer.Write(msgwriter.Argument{
		Message: req,
		Conn:    cs,
		Encoder: cc.Packer,
		OnDebug: debug.MessageDebug(c.logger, false),
		EHandle: c.eHandle,
	}, math.MaxUint8)
	if err = c.pluginManager.AfterSend4C(pCtx, req, writeErr); err != nil {
		return
	}
	if writeErr != nil {
		switch writeErr.Code() {
		case error2.UnsafeOption, error2.MessageEncodingFailed:
			_ = cs.ConnAdapter.Close()
		default:
			c.logger.Warn("LRPC: sendMessage Writer.Write return error: %v", writeErr)
		}
		return c.eHandle.LWarpErrorDesc(writeErr, "sendMessage usage Writer.Write failed")
	}
	return nil
}

func (c *Client) getContextId() uint64 {
	return atomic.AddUint64(&c.contextInitId, 1)
}
