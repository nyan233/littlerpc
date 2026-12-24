package main

import (
	"context"

	"github.com/cloudwego/kitex/client"
	service "github.com/rpcxio/rpcx-benchmark/kitex/pb"
	"github.com/rpcxio/rpcx-benchmark/kitex/pb/hello"
	pb "github.com/rpcxio/rpcx-benchmark/proto"
	"google.golang.org/protobuf/proto"
)

func newPool(args *pb.BenchmarkMessage) call {
	b, err := args.Marshal()
	check(err)
	req := new(service.BenchmarkMessage)
	check(proto.Unmarshal(b, req))
	c := hello.MustNewClient("echo", client.WithHostPorts(address), client.WithMuxConnection(poolSize))
	clientSelectsConnection = true
	return func(_ int) (bool, error) {
		reply, err := c.Say(context.Background(), req)
		return reply != nil && reply.GetField1() == "OK" && reply.GetField2() == 100 && reply.GetField3() == 100000, err
	}
}
