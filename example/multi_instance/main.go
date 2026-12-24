package main

import (
	"fmt"

	"github.com/nyan233/littlerpc-example/internal/demo"
	"github.com/nyan233/littlerpc/core/client"
	"github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/middle/ns"
	"github.com/nyan233/littlerpc/core/server"
)

func main() {
	const addr = "127.0.0.1:1237"
	s := server.New(server.WithAddressServer(addr))
	if err := s.RegisterClass("", new(HelloServer1), nil); err != nil {
		panic(err)
	}
	if err := s.RegisterClass("", new(HelloServer2), nil); err != nil {
		panic(err)
	}
	demo.Start(s, addr)
	defer s.Stop()

	c, err := client.New(client.WithNsStorage(ns.NewFixedStorage([]string{addr})))
	if err != nil {
		panic(err)
	}
	defer c.Close()
	first, second := NewHelloServer1(c), NewHelloServer2(c)
	ctx := context.Background()
	name, err := first.Hello(ctx)
	if err != nil {
		panic(err)
	}
	fmt.Println(name)
	if err := second.Init(ctx, "my name is server 2"); err != nil {
		panic(err)
	}
	name, err = second.Hello(ctx)
	if err != nil {
		panic(err)
	}
	fmt.Println(name)
}
