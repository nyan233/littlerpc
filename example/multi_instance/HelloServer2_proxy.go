package main

/*
   @Generator   : pxtor
   @CreateTime  : 2026-12-24 16:08:05.7527697 +0800 CST m=+0.003634201
   @Author      : NoAuthor
   @Comment     : code is auto generate do not edit
*/

import (
	"github.com/nyan233/littlerpc/core/client"
	"github.com/nyan233/littlerpc/core/common/context"
)

var (
	_ caller18f4222330090ca47f03cb9579ec3dbd = new(client.Client)
	_ HelloServer2Proxy                      = new(helloServer2Impl)
)

type caller18f4222330090ca47f03cb9579ec3dbd interface {
	Request2(service string, opts []client.CallOption, reqCount int, args ...interface{}) error
}

type HelloServer2Proxy interface {
	Init(a0 *context.Context, a1 string, opts ...client.CallOption) (r0 error)
	Hello(a0 *context.Context, opts ...client.CallOption) (r0 string, r1 error)
}

type helloServer2Impl struct {
	caller18f4222330090ca47f03cb9579ec3dbd
}

func NewHelloServer2(b caller18f4222330090ca47f03cb9579ec3dbd) HelloServer2Proxy {
	proxy := new(helloServer2Impl)
	c, ok := b.(caller18f4222330090ca47f03cb9579ec3dbd)
	if !ok {
		panic("the argument is not implemented caller")
	}
	proxy.caller18f4222330090ca47f03cb9579ec3dbd = c
	return proxy
}

func (p helloServer2Impl) Init(a0 *context.Context, a1 string, opts ...client.CallOption) (r0 error) {
	r0 = p.Request2("HelloServer2.Init", opts, 2, a0, a1)
	return
}

func (p helloServer2Impl) Hello(a0 *context.Context, opts ...client.CallOption) (r0 string, r1 error) {
	r1 = p.Request2("HelloServer2.Hello", opts, 1, a0, &r0)
	return
}
