package main

import (
	"bytes"
	"embed"
	"fmt"
	"sync"

	"github.com/nyan233/littlerpc-example/internal/demo"
	"github.com/nyan233/littlerpc/core/client"
	"github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/middle/ns"
	"github.com/nyan233/littlerpc/core/server"
)

//go:embed main.go
var files embed.FS

type FileServer struct {
	mu      sync.RWMutex
	fileMap map[string][]byte
}

func New() *FileServer {
	return &FileServer{fileMap: make(map[string][]byte)}
}

func (fs *FileServer) SendFile(_ *context.Context, path string, data []byte) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.fileMap[path] = data
	return nil
}

func (fs *FileServer) GetFile(_ *context.Context, path string) ([]byte, bool, error) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	data, ok := fs.fileMap[path]
	return data, ok, nil
}

func (fs *FileServer) OpenSysFile(_ *context.Context, path string) ([]byte, error) {
	return files.ReadFile(path)
}

func main() {
	const addr = "127.0.0.1:1238"
	s := server.New(server.WithAddressServer(addr))
	if err := s.RegisterClass("", New(), nil); err != nil {
		panic(err)
	}
	demo.Start(s, addr)
	defer s.Stop()

	c, err := client.New(client.WithNsStorage(ns.NewFixedStorage([]string{addr})))
	if err != nil {
		panic(err)
	}
	defer c.Close()
	proxy := NewFileServer(c)
	ctx := context.Background()
	fileBytes, err := proxy.OpenSysFile(ctx, "main.go")
	if err != nil {
		panic(err)
	}
	if err := proxy.SendFile(ctx, "main.go", fileBytes); err != nil {
		panic(err)
	}
	data, ok, err := proxy.GetFile(ctx, "main.go")
	if err != nil {
		panic(err)
	}
	if !ok || !bytes.Equal(data, fileBytes) {
		panic("file round trip failed")
	}
	fmt.Printf("main.go: %d bytes\n", len(data))
}
