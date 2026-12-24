package main

import (
	"fmt"

	"github.com/nyan233/littlerpc-example/internal/demo"
	"github.com/nyan233/littlerpc/core/client"
	"github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/middle/ns"
	"github.com/nyan233/littlerpc/core/server"
)

type Hello struct{}

func (*Hello) Hello(_ *context.Context, s string) (int, error) {
	fmt.Println(s)
	return 1 << 20, nil
}

func main() {
	const addr = "127.0.0.1:1234"
	s := server.New(server.WithAddressServer(addr))
	if err := s.RegisterClass("", new(Hello), nil); err != nil {
		panic(err)
	}
	demo.Start(s, addr)
	defer s.Stop()

	c, err := client.New(client.WithNsStorage(ns.NewFixedStorage([]string{addr})))
	if err != nil {
		panic(err)
	}
	defer c.Close()

	var rep int
	// 请求参数数量包括上下文，后面是用于接收返回值的指针。
	if err := c.Request2("Hello.Hello", nil, 2, context.Background(), "hello", &rep); err != nil {
		panic(err)
	}
	fmt.Println(rep)
}
