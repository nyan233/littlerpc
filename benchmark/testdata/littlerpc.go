package main

import (
	"flag"
	"strconv"

	"github.com/nyan233/littlerpc/core/client"
	"github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/middle/ns"
	pb "github.com/rpcxio/rpcx-benchmark/proto"
)

var singleClient = flag.Bool("single-client", false, "share one client and its default transport engine across all connections")
var builtinPool = flag.Bool("builtin-pool", false, "use the client's own per-node connection pool")

// Give one Client distinct cache keys, but dial the same TCP endpoint for
// every key. Only dialing is intercepted. The original transport handles I/O.
type sameEndpoint struct {
	transport.ClientBuilder
	transport.ClientEngine
}

func (s *sameEndpoint) Client() transport.ClientEngine { return s }
func (s *sameEndpoint) NewConn(cfg transport.NetworkClientConfig) (transport.ConnAdapter, error) {
	cfg.ServerAddr = address
	return s.ClientEngine.NewConn(cfg)
}

func newPool(args *pb.BenchmarkMessage) call {
	if *builtinPool {
		c, err := client.New(client.WithCodec("protobuf"),
			client.WithNsStorage(ns.NewFixedStorage([]string{address})),
			client.WithMuxConnectionNumber(poolSize))
		check(err)
		clientSelectsConnection = true
		return func(_ int) (bool, error) {
			return say(c, nil, args)
		}
	}
	if *singleClient {
		// This driver is compiled against both the nbio and ddio revisions.
		var cfg client.Config
		client.WithDefault()(&cfg)
		newEngine := transport.Manager.GetClientEngine(cfg.NetWork)
		transport.Manager.RegisterClientEngine("benchmark", func() transport.ClientBuilder {
			b := newEngine()
			return &sameEndpoint{b, b.Client()}
		})
	}
	pool := make([]*client.Client, poolSize)
	calls := make([][]client.CallOption, poolSize)
	for i := range pool {
		opts := []client.Option{client.WithCodec("protobuf"), client.WithNsStorage(ns.NewFixedStorage([]string{address}))}
		if *singleClient {
			calls[i] = []client.CallOption{client.WithAddr(strconv.Itoa(i))}
			if i > 0 {
				pool[i] = pool[0]
				continue
			}
			opts = append(opts, client.WithNetWork("benchmark"))
		}
		c, err := client.New(opts...)
		check(err)
		pool[i] = c
	}
	return func(i int) (bool, error) {
		return say(pool[i], calls[i], args)
	}
}

func say(c *client.Client, opts []client.CallOption, args *pb.BenchmarkMessage) (bool, error) {
	var reply pb.BenchmarkMessage
	err := c.Request2("Hello.Say", opts, 2, context.Background(), args, &reply)
	return reply.Field1 == "OK" && reply.Field2 == 100 && reply.Field3 == 100000, err
}
