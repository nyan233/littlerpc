package main

import (
	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/transport"
)

func (s *sameEndpoint) NewConn(ctx *rpcctx.Context, cfg transport.NetworkClientConfig) (transport.ConnAdapter, error) {
	cfg.ServerAddr = address
	return s.ClientEngine.NewConn(ctx, cfg)
}
