// Run go run ./watch -serve in one terminal and go run ./watch in another.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"time"

	"github.com/nyan233/littlerpc/core/client"
	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/middle/ns"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/server"
)

func main() {
	serve := flag.Bool("serve", false, "start the registry")
	addr := flag.String("addr", "127.0.0.1:9099", "registry address")
	flag.Parse()
	if *serve {
		registry := newRegistry()
		s := server.New(server.WithAddressServer(*addr))
		if err := s.RegisterClass("Registry", registry, nil); err != nil {
			log.Fatal(err)
		}
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for now := range ticker.C {
				registry.put(now.Format(time.RFC3339))
			}
		}()
		log.Fatal(s.Service())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	c, err := client.New(client.WithNsStorage(ns.NewFixedStorage([]string{*addr})), client.WithKeepAlive(10*time.Second))
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()
	api := NewRegistry(c)
	rpc := rpcctx.NewContext(ctx)
	var last *Change
	for ctx.Err() == nil {
		err = follow(rpc, api, &last, func(change Change) {
			fmt.Printf("revision %d  %s\n", change.Revision, change.Value)
		})
		var desc perror.LErrorDesc
		if errors.As(err, &desc) && desc.Code() == cursorExpired {
			last = nil // the next attempt takes a new snapshot
			continue
		}
		if ctx.Err() != nil {
			return
		}
		log.Printf("watch ended (%v), retrying in one second", err)
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
		}
	}
}

// A reconnect uses the last applied revision, even if the old connection
// received more frames. For durable consumers commit the state and cursor
// together before returning from apply.
func follow(ctx *rpcctx.Context, api RegistryProxy, last **Change, apply func(Change)) error {
	if *last == nil {
		snap, err := api.List(ctx)
		if err != nil {
			return err
		}
		apply(*snap)
		*last = snap
	}
	rx, err := api.Watch(ctx, &WatchRequest{AfterRevision: (*last).Revision})
	if err != nil {
		return err
	}
	defer rx.Close()
	for {
		change, err := rx.Recv()
		if err != nil {
			return err
		}
		apply(*change)
		*last = change
	}
}
