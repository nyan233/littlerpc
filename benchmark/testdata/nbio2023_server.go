package main

import (
	"context"
	"flag"
	"log"
	"time"

	"github.com/nyan233/littlerpc/core/server"
	pb "github.com/rpcxio/rpcx-benchmark/proto"
)

var delay = flag.Duration("delay", 10*time.Microsecond, "simulated processing time")

type Hello struct{}

// With a leading context, this revision passes a nil pointer to the
// decoder for pointer arguments. Receive the same protobuf by value.
func (*Hello) Say(_ context.Context, req pb.BenchmarkMessage) (*pb.BenchmarkMessage, error) {
	req.Field1, req.Field2 = "OK", 100
	time.Sleep(*delay)
	return &req, nil
}

func main() {
	flag.Parse()
	s := server.New(server.WithAddressServer("127.0.0.1:8972"))
	if err := s.RegisterClass("Hello", new(Hello), nil); err != nil {
		log.Fatal(err)
	}
	if err := s.Service(); err != nil {
		log.Fatal(err)
	}
}
