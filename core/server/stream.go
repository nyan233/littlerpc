package server

import (
	"errors"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/msgparser"
	"github.com/nyan233/littlerpc/core/common/msgwriter"
	"github.com/nyan233/littlerpc/core/middle/packer"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/stream"
)

var _ stream.Transport = (*connSourceDesc)(nil)

func (d *connSourceDesc) WriteMessage(m *message.Message) error {
	err := d.Writer.Write(msgwriter.Argument{Message: m, Conn: d.conn, Encoder: packer.Get(message.DefaultPacker), EHandle: errorhandler.DefaultErrHandler}, message.MagicNumber)
	if err != nil && err.Code() == perror.ConnectionErr {
		_ = d.conn.Close()
	}
	return err
}
func (d *connSourceDesc) ReleaseMessage(m *message.Message) { d.Parser.FreeMessage(m) }

type streamAcceptor struct {
	server *Server
	desc   *connSourceDesc
}

// Accept runs once per stream on a dedicated, admission-limited goroutine.
// Existing authorization plugins see a logical Call, before ACCEPT is sent.
func (a streamAcceptor) Accept(in *stream.Incoming) error {
	s, d := a.server, a.desc
	opt := newConnDesc(s, msgparser.ParserMessage{Header: message.MagicNumber, Message: in.Request}, d.conn, d)
	if opt.PCtx != nil {
		in.Reply = streamReply{opt}
	}
	if err := s.pManager.Receive4S(opt.PCtx, in.Request); err != nil {
		return err
	}
	if err := opt.checkService(); err != nil {
		return err
	}
	if opt.Service.Stream != in.Mode || opt.Hijack() {
		return stream.ErrProtocol
	}
	ctx := rpcctx.NewContext(in.Context)
	ctx.LocalAddr, ctx.RemoteAddr, ctx.ServiceName = d.localAddr, d.remoteAddr, in.Request.GetServiceName()
	in.Request.MetaData.Range(func(k, v string) bool { ctx.Header.Store(k, v); return true })
	args, err := in.Arguments(ctx, opt.Service.Value.Type())
	var decodeErr perror.LErrorDesc
	if err != nil {
		decodeErr = s.eHandle.LWarpErrorDesc(errorhandler.ErrCodecUnMarshalError, err.Error())
	}
	if e := s.pManager.Call4S(opt.PCtx, args, decodeErr); e != nil {
		return e
	}
	if decodeErr != nil {
		return decodeErr
	}
	opt.Message = nil
	if err := in.Start(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	results, callErr := s.handleCall(opt.Service, args)
	if err := s.pManager.AfterCall4S(opt.PCtx, args, results, callErr); err != nil {
		return err
	}
	if callErr != nil {
		return callErr
	}
	if e := results[len(results)-1].Interface(); e != nil {
		return e.(error)
	}
	if in.Mode == stream.ClientStreaming {
		in.Result = results[0].Interface()
	}
	return nil
}

type streamReply struct{ opt *messageOpt }

func (r streamReply) BeforeReply(m *message.Message) error {
	return r.opt.Server.pManager.Send4S(r.opt.PCtx, m, nil)
}
func (r streamReply) AfterReply(m *message.Message, err error) {
	var d perror.LErrorDesc
	if err != nil && !errors.As(err, &d) {
		d = errorhandler.ErrConnection
	}
	_ = r.opt.Server.pManager.AfterSend4S(r.opt.PCtx, m, d)
}
func (r streamReply) Release() { r.opt.FreePluginCtx() }
