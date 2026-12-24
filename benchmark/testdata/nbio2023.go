package main

import (
	"context"

	"github.com/nyan233/littlerpc/core/client"
	pb "github.com/rpcxio/rpcx-benchmark/proto"
)

// The 2023 client selects a connection internally, after resolving the node.
func newPool(args *pb.BenchmarkMessage) call {
	c, err := client.New(client.WithAddress(address), client.WithCodec("protobuf"),
		client.WithMuxConnectionNumber(poolSize))
	check(err)
	clientSelectsConnection = true
	return func(_ int) (bool, error) {
		var reply pb.BenchmarkMessage
		err := c.Request("Hello.Say", context.Background(), args, &reply)
		return reply.Field1 == "OK" && reply.Field2 == 100 && reply.Field3 == 100000, err
	}
}
