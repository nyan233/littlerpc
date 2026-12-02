package logger

import (
	"bytes"
	"net"
	"testing"

	lContext "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/logger"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/protocol/message/gen"
	"github.com/stretchr/testify/assert"
)

func TestPluginLogger(t *testing.T) {
	for _, tc := range []struct {
		msgType uint8
		label   string
	}{
		{message.Call, "Call"},
		{message.ContextCancel, "Context-Cancel"},
		{message.Ping, "Keep-Alive"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			var out bytes.Buffer
			l := New(&out)
			l.Setup(logger.DefaultLogger, nil)
			ctx := lContext.Background()
			ctx.ServiceName = "test/api/v1.Hello"
			ctx.RemoteAddr = &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 52372}
			msg := gen.NoMux(gen.Big)
			msg.SetMsgType(tc.msgType)

			assert.Nil(t, l.Receive4S(ctx, msg))
			assert.Nil(t, l.AfterSend4S(ctx, msg, nil))
			assert.Nil(t, l.AfterSend4S(ctx, msg, errorhandler.ContextNotFound))
			assert.Contains(t, out.String(), tc.label)
			assert.Contains(t, out.String(), ctx.ServiceName)
		})
	}
}
