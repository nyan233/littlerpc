package proxy

import (
	"context"

	"github.com/nyan233/littlerpc/core/client"
	lrpcContext "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/server"
)

var (
	_ caller                   = new(client.Client)
	_ LittleRpcReflectionProxy = new(littleRpcReflectionImpl)
)

type caller interface {
	Request2(service string, opts []client.CallOption, reqCount int, args ...interface{}) error
}

type LittleRpcReflectionProxy interface {
	MethodTable(ctx context.Context, sourceName string, opts ...client.CallOption) (*server.MethodTable, error)
	AllInstance(ctx context.Context, opts ...client.CallOption) (map[string]string, error)
	AllCodec(ctx context.Context, opts ...client.CallOption) ([]string, error)
	AllPacker(ctx context.Context, opts ...client.CallOption) ([]string, error)
	MethodArgumentType(ctx context.Context, serviceName string, opts ...client.CallOption) ([]server.ArgumentType, error)
}

type littleRpcReflectionImpl struct {
	caller
}

func NewLittleRpcReflection(c caller) LittleRpcReflectionProxy {
	return &littleRpcReflectionImpl{caller: c}
}

func (p littleRpcReflectionImpl) MethodTable(ctx context.Context, sourceName string, opts ...client.CallOption) (*server.MethodTable, error) {
	var table *server.MethodTable
	err := p.Request2(server.ReflectionSource+".MethodTable", opts, 2, lrpcContext.NewContext(ctx), sourceName, &table)
	return table, err
}

func (p littleRpcReflectionImpl) AllInstance(ctx context.Context, opts ...client.CallOption) (map[string]string, error) {
	var instances map[string]string
	err := p.Request2(server.ReflectionSource+".AllInstance", opts, 1, lrpcContext.NewContext(ctx), &instances)
	return instances, err
}

func (p littleRpcReflectionImpl) AllCodec(ctx context.Context, opts ...client.CallOption) ([]string, error) {
	var codecs []string
	err := p.Request2(server.ReflectionSource+".AllCodec", opts, 1, lrpcContext.NewContext(ctx), &codecs)
	return codecs, err
}

func (p littleRpcReflectionImpl) AllPacker(ctx context.Context, opts ...client.CallOption) ([]string, error) {
	var packers []string
	err := p.Request2(server.ReflectionSource+".AllPacker", opts, 1, lrpcContext.NewContext(ctx), &packers)
	return packers, err
}

func (p littleRpcReflectionImpl) MethodArgumentType(ctx context.Context, serviceName string, opts ...client.CallOption) ([]server.ArgumentType, error) {
	var arguments []server.ArgumentType
	err := p.Request2(server.ReflectionSource+".MethodArgumentType", opts, 2, lrpcContext.NewContext(ctx), serviceName, &arguments)
	return arguments, err
}
