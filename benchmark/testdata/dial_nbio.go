package main

import "github.com/nyan233/littlerpc/core/common/transport"

// The pinned nbio baseline predates per-call dial contexts.
func (s *sameEndpoint) NewConn(cfg transport.NetworkClientConfig) (transport.ConnAdapter, error) {
	cfg.ServerAddr = address
	return s.ClientEngine.NewConn(cfg)
}
