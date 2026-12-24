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
	Name string
	Id   int64
}

func (h *Hello) Hello(_ *context.Context, name string, id int64) (*UserJson, error) {
	return &UserJson{
		Name: name,
		Id:   id,
	}, nil
}

func main() {
	const addr = "127.0.0.1:1235"
	s := server.New(server.WithAddressServer(addr), server.WithStackTrace())
	if err := s.RegisterClass("", &Hello{}, nil); err != nil {
		panic(err)
	}
	demo.Start(s, addr)
	defer s.Stop()

	c, err := client.New(client.WithNsStorage(ns.NewFixedStorage([]string{addr})), client.WithStackTrace())
	if err != nil {
		panic(err)
	}
	defer c.Close()
	// 每个元素都是一个独立的 JSON 值，字符串需要保留双引号。
	args := [][]byte{[]byte(`"Tony"`), []byte("9007199254740993")}
	replies, err := c.RawCall("Hello.Hello", nil, context.Background(), args)
	if err != nil {
		panic(err)
	}
	for _, reply := range replies {
		fmt.Println(string(reply))
	}
}
