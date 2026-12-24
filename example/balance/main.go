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

type UserJson struct {
	Name   string
	Id     int64
	Server string
}

func (h *Hello) Hello(ctx *context.Context, name string, id int64) (*UserJson, error) {
	return &UserJson{Name: name, Id: id, Server: ctx.LocalAddr.String()}, nil
}

var addresses = []string{"127.0.0.1:1239", "127.0.0.1:1240", "127.0.0.1:1241"}

func main() {
	s := server.New(server.WithAddressServer(addresses...))
	if err := s.RegisterClass("", &Hello{}, nil); err != nil {
		panic(err)
	}
	demo.Start(s, addresses[0])
	defer s.Stop()

	run("random", client.WithNsSchemeRandom())
	run("hash", client.WithNsSchemeHash())
	run("consistent-hash", client.WithNsSchemeConsistentHash())
	run("round-robin", nil)
}

func run(name string, scheme client.Option) {
	opts := []client.Option{client.WithNsStorage(ns.NewFixedStorage(addresses))}
	if scheme != nil {
		opts = append(opts, scheme)
	}
	c, err := client.New(opts...)
	if err != nil {
		panic(err)
	}
	defer c.Close()
	p := NewHello(c)
	ctx := context.Background()
	var targets []string
	for i := 0; i < 6; i++ {
		var callOpts []client.CallOption
		if scheme == nil {
			// 按请求显式选择地址，演示客户端轮询。
			callOpts = append(callOpts, client.WithAddr(addresses[i%len(addresses)]))
		}
		user, err := p.Hello(ctx, "Tony", 1<<20, callOpts...)
		if err != nil {
			panic(err)
		}
		if user == nil || user.Name != "Tony" || user.Id != 1<<20 {
			panic("unexpected user")
		}
		targets = append(targets, user.Server)
	}
	fmt.Println(name, targets)
}
