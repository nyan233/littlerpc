package client

import (
	"io"
	"math"

	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/msgparser"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/middle/ns"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/stream"
)

func (c *Client) onRead(conn transport.ConnAdapter) {
	c.parseMessageAndHandle(conn, nil, false)
}

func (c *Client) onMessage(conn transport.ConnAdapter, bytes []byte) {
	c.parseMessageAndHandle(conn, bytes, true)
}

func (c *Client) parseMessageAndHandle(conn transport.ConnAdapter, data []byte, prepared bool) {
	desc, ok := conn.Source().(*connSource)
	if !ok {
		c.logger.Error("LRPC: OnMessage lookup conn failed")
		err := conn.Close()
		if err != nil {
			c.logger.Error("LRPC: close conn failed: %v", err)
		}
		return
	}
	var allMsg []msgparser.ParserMessage
	var err error
	if prepared {
		allMsg, err = desc.parser.Parse(data)
	} else {
		allMsg, err = desc.parser.ParseOnReader(desc.read)
	}
	if err != nil {
		c.logger.Error("LRPC: parse message failed: %v", err)
		desc.session.Close(err)
		err := conn.Close()
		if err != nil {
			c.logger.Error("LRPC: close conn failed: %v", err)
		}
		return
	}
	defer desc.parser.FreeContainer(allMsg)
	for i, pMsg := range allMsg {
		// 单个连接返回最大能分配的Message Id代表遇到了服务端解析器解析失败的错误
		// 这种情况下, 服务端没办法知道真正的Message Id, 如果不通知在这个连接上等待的回复调用者
		// 的话就会导致对应调用被永远阻塞, 要是直接关闭连接的话就会导致无法知道真正出现的问题, 所以通知完
		// 所有的调用者之后再关闭连接
		if pMsg.Message.GetMsgId() == math.MaxUint64 {
			defer func(rest []msgparser.ParserMessage) {
				for _, unused := range rest {
					desc.parser.FreeMessage(unused.Message)
				}
			}(allMsg[i:])
			oldNotify := desc.SwapNotifyChannel(nil)
			if oldNotify == nil {
				c.logger.Warn("LRPC: in onMessage time trigger onClose or parse error")
				return
			}
			pErr := c.handleReturnError(pMsg.Message)
			desc.session.Close(pErr)
			// 没有任何接收者则打印错误, 避免错误被忽略
			if len(oldNotify) == 0 {
				c.logger.Warn("LRPC: error not receiver : %v", pErr)
			}
			for _, channel := range oldNotify {
				if pErr == nil {
					pErr = c.eHandle.LWarpErrorDesc(errorhandler.ErrServer, "server parser error time return invalid response")
				}
				select {
				case channel <- Complete{Error: pErr}:
				default:
					c.logger.Warn("LRPC: server parser parse message failed, but client notifySet channel is block")
				}
			}
			_ = desc.ConnAdapter.Close()
			return
		}
		if stream.IsFrame(pMsg.Message.GetMsgType()) {
			desc.session.Handle(pMsg.Message)
			continue
		}
		switch pMsg.Message.GetMsgType() {
		case message.ContextCancel:
		// Acknowledgements reuse the call ID and never complete a call.
		case message.Return:
			ch, closeConn := desc.takeNotify(pMsg.Message.GetMsgId(), nil)
			if ch != nil {
				ch <- Complete{Message: pMsg.Message}
				if closeConn {
					_ = desc.ConnAdapter.Close()
				}
				continue
			}
			// A pre-stream peer rejects OPEN with a normal Return.
			c.rejectLegacyOpen(desc, pMsg.Message)
		case message.Pong:
			desc.receivePong(pMsg.Message.GetMsgId())
		default:
			c.logger.Warn("LRPC: unknown message type")
		}
		desc.parser.FreeMessage(pMsg.Message)
	}
}

func (c *Client) onOpen(conn transport.ConnAdapter) {
	// ddio 在 OnOpen 返回后即可派发读和关闭事件。
	if conn.Source() == nil {
		conn.SetSource(newConnSource(c.cfg.ParserFactory, conn, ns.Node{}))
	}
}

func (c *Client) onClose(conn transport.ConnAdapter, err error) {
	cs, ok := conn.Source().(*connSource)
	if !ok {
		c.logger.Error("LRPC: OnClose lookup conn failed")
		return
	}
	oldNotify := cs.SwapNotifyChannel(nil)
	c.detachConn(cs)
	cs.session.Close(err)
	if oldNotify == nil {
		c.logger.Warn("LRPC: onMessage click parse error")
	} else {
		for _, channel := range oldNotify {
			channel <- Complete{
				Error: c.eHandle.LWarpErrorDesc(errorhandler.ErrConnection, "client receive onClose"),
			}
		}
	}
	if err != nil && err != io.EOF {
		c.logger.Error("LRPC: OnClose err : %v", err)
	}
}
