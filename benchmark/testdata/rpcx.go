package main

import (
	"context"

	pb "github.com/rpcxio/rpcx-benchmark/proto"
	"github.com/smallnest/rpcx/client"
	"github.com/smallnest/rpcx/protocol"
)

func newPool(args *pb.BenchmarkMessage) call {
	pool := make([]client.XClient, poolSize)
	discovery, err := client.NewMultipleServersDiscovery([]*client.KVPair{{Key: address}})
	check(err)
	opt := client.DefaultOption
	opt.SerializeType = protocol.ProtoBuffer
	for i := range pool {
		pool[i] = client.NewXClient("Hello", client.Failfast, client.RoundRobin, discovery, opt)
	}
	invoke := func(i int) (bool, error) {
		var reply pb.BenchmarkMessage
		err := pool[i].Call(context.Background(), "Say", args, &reply)
		return reply.Field1 == "OK" && reply.Field2 == 100 && reply.Field3 == 100000, err
	}
	// This revision can dial multiple sockets per cold XClient when the
	// first calls race. Open each once before the concurrent warmup.
	measure(invoke, 1, poolSize)
	return invoke
}
