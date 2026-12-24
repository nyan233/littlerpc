package main

import (
	"context"

	service "github.com/rpcxio/rpcx-benchmark/grpc/pb"
	pb "github.com/rpcxio/rpcx-benchmark/proto"
	"google.golang.org/grpc"
)

func newPool(args *pb.BenchmarkMessage) call {
	b, err := args.Marshal()
	check(err)
	req := new(service.BenchmarkMessage)
	check(req.Unmarshal(b))
	pool := make([]service.HelloClient, poolSize)
	for i := range pool {
		conn, err := grpc.Dial(address, grpc.WithInsecure())
		check(err)
		pool[i] = service.NewHelloClient(conn)
	}
	return func(i int) (bool, error) {
		reply, err := pool[i].Say(context.Background(), req)
		return reply != nil && reply.Field1 == "OK" && reply.Field2 == 100 && reply.Field3 == 100000, err
	}
}
