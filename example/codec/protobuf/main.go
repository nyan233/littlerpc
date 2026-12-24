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

func (h *Hello) SayHelloToProtoBuf(_ *context.Context, pb *Student) (*Student, error) {
	fmt.Println(pb)
	return &Student{
		Name:   "Jenkins",
		Male:   false,
		Scores: []int32{2, 4, 8, 16, 32, 64, 128},
	}, nil
}

func (h *Hello) SayHelloToJson(_ *context.Context, jn *Student) (*Student, error) {
	fmt.Println(jn)
	return &Student{
		Name:   "Bob",
		Male:   true,
		Scores: []int32{2, 4, 356408, 67},
	}, nil
}

func main() {
	const addr = "127.0.0.1:1236"
	s := server.New(server.WithAddressServer(addr), server.WithStackTrace())
	if err := s.RegisterClass("", new(Hello), nil); err != nil {
		panic(err)
	}
	demo.Start(s, addr)
	defer s.Stop()

	c, err := client.New(
		client.WithNsStorage(ns.NewFixedStorage([]string{addr})),
		client.WithCodec("protobuf"),
		client.WithStackTrace(),
	)
	if err != nil {
		panic(err)
	}
	defer c.Close()
	student := &Student{
		Name:   "Tony",
		Male:   true,
		Scores: []int32{20, 10, 20},
	}
	p := NewHello(c)
	ctx := context.Background()
	reply, err := p.SayHelloToProtoBuf(ctx, student)
	if err != nil {
		panic(err)
	}
	fmt.Println(reply)
	student.Name = "Jeni"
	reply, err = p.SayHelloToJson(ctx, student, client.WithCallCodec("json"))
	if err != nil {
		panic(err)
	}
	fmt.Println(reply)
}
