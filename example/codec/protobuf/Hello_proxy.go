package main

/*
   @Generator   : pxtor
   @CreateTime  : 2026-12-24 16:08:03.1636473 +0800 CST m=+0.003616901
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
	SayHelloToProtoBuf(a0 *context.Context, a1 *Student, opts ...client.CallOption) (r0 *Student, r1 error)
	SayHelloToJson(a0 *context.Context, a1 *Student, opts ...client.CallOption) (r0 *Student, r1 error)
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

func (p helloImpl) SayHelloToProtoBuf(a0 *context.Context, a1 *Student, opts ...client.CallOption) (r0 *Student, r1 error) {
	r0 = new(Student)
	r1 = p.Request2("Hello.SayHelloToProtoBuf", opts, 2, a0, a1, r0)
	return
}

func (p helloImpl) SayHelloToJson(a0 *context.Context, a1 *Student, opts ...client.CallOption) (r0 *Student, r1 error) {
	r0 = new(Student)
	r1 = p.Request2("Hello.SayHelloToJson", opts, 2, a0, a1, r0)
	return
}
