// Package demo starts the server and client in the same process for the examples.
package demo

import (
	"fmt"
	"net"
	"time"

	"github.com/nyan233/littlerpc/core/server"
)

// Start waits for a listener so the first RPC cannot race server startup.
func Start(s *server.Server, addr string) {
	done := make(chan error, 1)
	go func() { done <- s.Service() }()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	retry := time.NewTicker(10 * time.Millisecond)
	defer retry.Stop()
	for {
		select {
		case err := <-done:
			panic(fmt.Sprintf("server stopped during startup: %v", err))
		case <-deadline.C:
			panic("server did not start on " + addr)
		case <-retry.C:
			if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
				_ = conn.Close()
				return
			}
		}
	}
}
