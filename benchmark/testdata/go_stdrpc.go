package main

import (
	"net"
	"net/rpc"

	"github.com/mars9/codec"
	pb "github.com/rpcxio/rpcx-benchmark/proto"
)

func newPool(args *pb.BenchmarkMessage) call {
	pool := make([]*rpc.Client, poolSize)
	for i := range pool {
		conn, err := net.Dial("tcp", address)
		check(err)
		pool[i] = rpc.NewClientWithCodec(codec.NewClientCodec(conn))
	}
	return func(i int) (bool, error) {
		var reply pb.BenchmarkMessage
		err := pool[i].Call("Hello.Say", args, &reply)
		return reply.Field1 == "OK" && reply.Field2 == 100 && reply.Field3 == 100000, err
	}
}
