package main

import (
	"flag"
	"log"
	"time"

	"github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/metadata"
	"github.com/nyan233/littlerpc/core/server"
	pb "github.com/rpcxio/rpcx-benchmark/proto"
)

var delay = flag.Duration("delay", 10*time.Microsecond, "simulated processing time")

type Hello struct{}

func (*Hello) Say(_ *context.Context, req *pb.BenchmarkMessage) (*pb.BenchmarkMessage, error) {
	req.Field1, req.Field2 = "OK", 100
	time.Sleep(*delay)
	return req, nil
}

func main() {
	mode := flag.String("mode", "default", "default, sync or async")
	flag.Parse()
	var opt metadata.ProcessOption
	switch *mode {
	case "default":
	case "sync":
		opt.SyncCall = true
		opt.CompleteReUsage = true
	case "async":
		opt.UseRawGoroutine = true
		opt.CompleteReUsage = true
	default:
		log.Fatal("invalid dispatch mode")
	}
	s := server.New(server.WithAddressServer("127.0.0.1:8972"))
	if err := s.RegisterClass("Hello", new(Hello), map[string]metadata.ProcessOption{"Say": opt}); err != nil {
		log.Fatal(err)
	}
	if err := s.Service(); err != nil {
		log.Fatal(err)
	}
}
