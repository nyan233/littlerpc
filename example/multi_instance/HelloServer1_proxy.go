package main

/*
   @Generator   : pxtor
   @CreateTime  : 2026-12-24 16:08:04.8952833 +0800 CST m=+0.005158101
   @Author      : NoAuthor
   @Comment     : code is auto generate do not edit
*/

import (
	"github.com/nyan233/littlerpc/core/client"
	"github.com/nyan233/littlerpc/core/common/context"
)

var (
	_ caller18f42222fcecd864884d1adb9c9812ba = new(client.Client)
	_ HelloServer1Proxy                      = new(helloServer1Impl)
)

type caller18f42222fcecd864884d1adb9c9812ba interface {
	Request2(service string, opts []client.CallOption, reqCount int, args ...interface{}) error
}

type HelloServer1Proxy interface {
	Hello(a0 *context.Context, opts ...client.CallOption) (r0 string, r1 error)
}

type helloServer1Impl struct {
	caller18f42222fcecd864884d1adb9c9812ba
}

func NewHelloServer1(b caller18f42222fcecd864884d1adb9c9812ba) HelloServer1Proxy {
	proxy := new(helloServer1Impl)
	c, ok := b.(caller18f42222fcecd864884d1adb9c9812ba)
	if !ok {
		panic("the argument is not implemented caller")
	}
	proxy.caller18f42222fcecd864884d1adb9c9812ba = c
	return proxy
}

func (p helloServer1Impl) Hello(a0 *context.Context, opts ...client.CallOption) (r0 string, r1 error) {
	r1 = p.Request2("HelloServer1.Hello", opts, 1, a0, &r0)
	return
}
