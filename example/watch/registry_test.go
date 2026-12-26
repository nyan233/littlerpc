package main

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/nyan233/littlerpc/core/client"
	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/middle/ns"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/server"
)

func TestWatchRecovery(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	r := newRegistry()
	s := server.New(server.WithAddressServer(addr), server.WithOpenLogger(false))
	if err := s.RegisterClass("Registry", r, nil); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Service() }()
	ctx, cancel := rpcctx.WithTimeout(rpcctx.Background(), 5*time.Second)
	defer cancel()
	for {
		if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			conn.Close()
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case err := <-done:
			t.Fatalf("server: %v", err)
		case <-time.After(time.Millisecond):
		}
	}
	defer func() {
		_ = s.Stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	var last *Change
	// Simulate real reconnects by opening a new physical connection each time.
	run := func(want []uint64, onApply func(Change)) error {
		c, err := client.New(client.WithNsStorage(ns.NewFixedStorage([]string{addr})))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		attempt, stop := rpcctx.WithCancel(ctx)
		defer stop()
		n := 0
		err = follow(attempt, NewRegistry(c), &last, func(v Change) {
			if n >= len(want) || v.Revision != want[n] {
				t.Fatalf("unexpected revision %d at %d, want %v", v.Revision, n, want)
			}
			n++
			if onApply != nil {
				onApply(v)
			}
			if n == len(want) {
				stop()
			}
		})
		if n != len(want) {
			t.Fatalf("got %d/%d revisions, err %v", n, len(want), err)
		}
		return err
	}
	// Start with no history and write between List and Watch.
	if err := run([]uint64{0, 1}, func(v Change) {
		if v.Revision == 0 {
			r.put("one")
		}
	}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	r.put("two")
	r.put("three")
	if err := run([]uint64{2, 3}, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for i := 0; i <= historyLimit; i++ {
		r.put("new")
	}
	var desc perror.LErrorDesc
	if err := run(nil, nil); !errors.As(err, &desc) || desc.Code() != cursorExpired {
		t.Fatalf("want expiration: %v", err)
	}
	last = nil
	if err := run([]uint64{4 + historyLimit}, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
