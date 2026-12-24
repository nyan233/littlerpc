package main

/*
   @Generator   : pxtor
   @CreateTime  : 2026-12-24 16:08:02.2787133 +0800 CST m=+0.004769201
   @Author      : NoAuthor
   @Comment     : code is auto generate do not edit
*/

import (
	"github.com/nyan233/littlerpc/core/client"
	"github.com/nyan233/littlerpc/core/common/context"
)

var (
	_ caller     = new(client.Client)
	_ HelloProxy = new(helloImpl)
)

type caller interface {
	Request2(service string, opts []client.CallOption, reqCount int, args ...interface{}) error
}

type HelloProxy interface {
	Hello(a0 *context.Context, a1 string, a2 int64, opts ...client.CallOption) (r0 *UserJson, r1 error)
}

type helloImpl struct {
	caller
}

func NewHello(b caller) HelloProxy {
	proxy := new(helloImpl)
	c, ok := b.(caller)
	if !ok {
		panic("the argument is not implemented caller")
	}
	proxy.caller = c
	return proxy
}

func (p helloImpl) Hello(a0 *context.Context, a1 string, a2 int64, opts ...client.CallOption) (r0 *UserJson, r1 error) {
	r0 = new(UserJson)
	r1 = p.Request2("Hello.Hello", opts, 3, a0, a1, a2, r0)
	return
}
