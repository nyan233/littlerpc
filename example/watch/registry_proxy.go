package main

/*
   @Generator   : pxtor
   @CreateTime  : 2026-12-26 15:49:36.1064895 +0800 CST m=+0.004741501
   @Author      : NoAuthor
   @Comment     : code is auto generate do not edit
*/

import (
	"github.com/nyan233/littlerpc/core/client"
	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/stream"
)

var (
	_ caller        = new(client.Client)
	_ RegistryProxy = new(registryImpl)
)

type caller interface {
	Request2(service string, opts []client.CallOption, reqCount int, args ...interface{}) error
	OpenStream(service string, opts []client.CallOption, ctx *rpcctx.Context, req interface{}, dst stream.Endpoint) error
}

type RegistryProxy interface {
	List(a0 *rpcctx.Context, opts ...client.CallOption) (r0 *Change, r1 error)
	Watch(ctx *rpcctx.Context, req *WatchRequest, opts ...client.CallOption) (*stream.Receiver[Change], error)
}

type registryImpl struct {
	caller
}

func NewRegistry(b caller) RegistryProxy {
	proxy := new(registryImpl)
	c, ok := b.(caller)
	if !ok {
		panic("the argument is not implemented caller")
	}
	proxy.caller = c
	return proxy
}

func (p registryImpl) List(a0 *rpcctx.Context, opts ...client.CallOption) (r0 *Change, r1 error) {
	r0 = new(Change)
	r1 = p.Request2("Registry.List", opts, 1, a0, r0)
	return
}

func (p registryImpl) Watch(ctx *rpcctx.Context, req *WatchRequest, opts ...client.CallOption) (*stream.Receiver[Change], error) {
	out := new(stream.Receiver[Change])
	if err := p.OpenStream("Registry.Watch", opts, ctx, req, out); err != nil {
		return nil, err
	}
	return out, nil
}
