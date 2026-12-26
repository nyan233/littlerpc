package client

import (
	"errors"
	"testing"
	"time"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/container"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/stream"
)

type legacyPeer struct {
	transport.ConnAdapter
	client *Client
}

func (p legacyPeer) Write(raw []byte) (int, error) {
	m := message.New()
	if err := message.Unmarshal(raw, m); err != nil {
		return 0, err
	}
	if !stream.IsFrame(m.GetMsgType()) {
		return 0, errors.New("expected OPEN")
	}
	ret := message.New()
	ret.SetMsgType(message.Return)
	ret.SetMsgId(m.GetMsgId())
	ret.MetaData.Store(message.ErrorCode, "690")
	ret.MetaData.Store(message.ErrorMessage, "unsupported")
	var response container.Slice[byte]
	if err := message.Marshal(ret, &response); err != nil {
		return 0, err
	}
	p.client.onMessage(p, response)
	return len(raw), nil
}

func TestOldPeerRejectsOnlyPendingOpen(t *testing.T) {
	c, cs, opts := testCall()
	cs.ConnAdapter = legacyPeer{cs.ConnAdapter, c}
	ctx, cancel := rpcctx.WithTimeout(rpcctx.Background(), time.Second)
	defer cancel()
	err := c.OpenStream("Registry.Watch", opts, ctx, 1, new(stream.Receiver[int]))
	var desc perror.LErrorDesc
	if !errors.As(err, &desc) || desc.Code() != 690 || desc.Message() != "unsupported" {
		t.Fatal(err)
	}
	if cs.HaveNWait() != 0 || len(cs.openRejections) != 0 {
		t.Fatal("pending open leaked")
	}
}
