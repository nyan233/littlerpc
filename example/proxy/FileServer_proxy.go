package main

/*
   @Generator   : pxtor
   @CreateTime  : 2026-12-24 16:08:04.0181957 +0800 CST m=+0.003067301
   @Author      : NoAuthor
   @Comment     : code is auto generate do not edit
*/

import (
	"github.com/nyan233/littlerpc/core/client"
	"github.com/nyan233/littlerpc/core/common/context"
)

var (
	_ caller          = new(client.Client)
	_ FileServerProxy = new(fileServerImpl)
)

type caller interface {
	Request2(service string, opts []client.CallOption, reqCount int, args ...interface{}) error
}

type FileServerProxy interface {
	SendFile(a0 *context.Context, a1 string, a2 []byte, opts ...client.CallOption) (r0 error)
	GetFile(a0 *context.Context, a1 string, opts ...client.CallOption) (r0 []byte, r1 bool, r2 error)
	OpenSysFile(a0 *context.Context, a1 string, opts ...client.CallOption) (r0 []byte, r1 error)
}

type fileServerImpl struct {
	caller
}

func NewFileServer(b caller) FileServerProxy {
	proxy := new(fileServerImpl)
	c, ok := b.(caller)
	if !ok {
		panic("the argument is not implemented caller")
	}
	proxy.caller = c
	return proxy
}

func (p fileServerImpl) SendFile(a0 *context.Context, a1 string, a2 []byte, opts ...client.CallOption) (r0 error) {
	r0 = p.Request2("FileServer.SendFile", opts, 3, a0, a1, a2)
	return
}

func (p fileServerImpl) GetFile(a0 *context.Context, a1 string, opts ...client.CallOption) (r0 []byte, r1 bool, r2 error) {
	r2 = p.Request2("FileServer.GetFile", opts, 2, a0, a1, &r0, &r1)
	return
}

func (p fileServerImpl) OpenSysFile(a0 *context.Context, a1 string, opts ...client.CallOption) (r0 []byte, r1 error) {
	r1 = p.Request2("FileServer.OpenSysFile", opts, 2, a0, a1, &r0)
	return
}
