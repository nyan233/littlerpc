package main

import (
	"context"
	"net"

	"github.com/lesismal/arpc"
	"github.com/rpcxio/rpcx-benchmark/arpc/codec"
	pb "github.com/rpcxio/rpcx-benchmark/proto"
)

func newPool(args *pb.BenchmarkMessage) call {
	pool := make([]*arpc.Client, poolSize)
	for i := range pool {
		c, err := arpc.NewClient(func() (net.Conn, error) { return net.Dial("tcp", address) })
		check(err)
		c.Codec = &codec.ProtoBuffer{}
		pool[i] = c
	}
	return func(i int) (bool, error) {
		var reply pb.BenchmarkMessage
		err := pool[i].CallWith(context.Background(), "Hello.Say", args, &reply)
		return reply.Field1 == "OK" && reply.Field2 == 100 && reply.Field3 == 100000, err
	}
}
