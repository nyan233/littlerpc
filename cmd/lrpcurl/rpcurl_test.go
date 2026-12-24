package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/nyan233/littlerpc/cmd/lrpcurl/mocks"
	"github.com/nyan233/littlerpc/cmd/lrpcurl/proxy"
	"github.com/nyan233/littlerpc/core/client"
	rpcctx "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/server"
)

func TestFeature(t *testing.T) {
	inter := newMockReflectionProxy(t)
	caller := new(echoCaller)
	for _, opt := range allSupportOption {
		*option = opt
		*source = "Hello"
		*service = "Hello.Hello"
		*call = `["hello-world",9007199254740993]`
		parserOption(context.Background(), inter, caller)
	}
	if len(caller.args) != 2 || string(caller.args[0]) != `"hello-world"` || string(caller.args[1]) != "9007199254740993" {
		t.Fatalf("unexpected call arguments %q", caller.args)
	}
}

func TestMockInterface(t *testing.T) {
	inter := newMockReflectionProxy(t)
	testOption := []struct {
		Format OutType
		Writer io.Writer
	}{
		{
			Format: FormatJson,
			Writer: new(bytes.Buffer),
		},
		{
			Format: Json,
			Writer: new(bytes.Buffer),
		},
		{
			Format: Text,
			Writer: new(bytes.Buffer),
		},
	}
	for k, option := range testOption {
		t.Run(fmt.Sprintf("TestOption[%d]", k), func(t *testing.T) {
			getAllSupportOption(option.Format, option.Writer)
			getAllInstance(context.Background(), inter, option.Format, option.Writer)
			getMethodTable(context.Background(), inter, "Hello", option.Format, option.Writer)
			getAllCodec(context.Background(), inter, option.Format, option.Writer)
			getAllPacker(context.Background(), inter, option.Format, option.Writer)
			getArgType(context.Background(), inter, "Hello.Hello", option.Format, option.Writer)
		})
	}
}

func newMockReflectionProxy(t *testing.T) proxy.LittleRpcReflectionProxy {
	reflectionMock := mocks.NewLittleRpcReflectionProxy(t)
	inter := (proxy.LittleRpcReflectionProxy)(reflectionMock)
	reflectionMock.On("AllCodec", context.Background()).Return(
		func(ctx context.Context, opts ...client.CallOption) []string {
			return []string{"json", "protobuf", "msgpack"}
		},
		func(ctx context.Context, opts ...client.CallOption) error { return nil },
	)
	reflectionMock.On("AllInstance", context.Background()).Return(
		func(ctx context.Context, opts ...client.CallOption) map[string]string {
			return map[string]string{
				"TestInstance":        "github.com/nyan233/littlerpc/1",
				"LittleRpcReflection": "github.com/nyan233/littlerpc/1/3",
				"TestInstance2":       "github.com/nyan233/littlerpc/1/2",
			}
		},
		func(ctx context.Context, opts ...client.CallOption) error {
			return nil
		},
	)
	reflectionMock.On("AllPacker", context.Background()).Return(
		func(ctx context.Context, opts ...client.CallOption) []string {
			return []string{"text", "gzip", "tar.gz"}
		},
		func(ctx context.Context, opts ...client.CallOption) error { return nil },
	)
	reflectionMock.On("MethodTable", context.Background(), "Hello").Return(func(ctx context.Context, sourceName string, opts ...client.CallOption) *server.MethodTable {
		return &server.MethodTable{
			SourceName: sourceName,
			Table:      []string{"Hello", "SayHelloToJson", "SayHelloToProtoBuf"},
		}
	}, func(ctx context.Context, sourceName string, opts ...client.CallOption) error {
		if sourceName == "" {
			return errors.New("method table not found")
		}
		return nil
	})
	reflectionMock.On("MethodArgumentType", context.Background(), "Hello.Hello").Return(
		func(ctx context.Context, serviceName string, opts ...client.CallOption) []server.ArgumentType {
			return []server.ArgumentType{
				{
					Kind: "string",
					Type: "string",
				},
				{
					Kind: "integer",
					Type: "int64",
				},
			}
		},
		func(ctx context.Context, serviceName string, opts ...client.CallOption) error {
			if serviceName == "" {
				return errors.New("service name not found")
			}
			return nil
		},
	)
	return inter
}

type echoCaller struct {
	args [][]byte
	err  error
}

func (c *echoCaller) RawCall(_ string, _ []client.CallOption, _ *rpcctx.Context, args [][]byte) ([][]byte, error) {
	c.args = args
	return args, c.err
}

func TestCallFunc(t *testing.T) {
	args := [][]byte{[]byte("9007199254740993"), []byte(`{"key":"value"}`), nil}
	for _, tc := range []struct {
		format OutType
		want   string
	}{
		{Json, `[9007199254740993,{"key":"value"},null,null]` + "\n"},
		{FormatJson, "[\n\t9007199254740993,\n\t{\n\t\t\"key\": \"value\"\n\t},\n\tnull,\n\tnull\n]\n"},
		{Text, "9007199254740993\n{\"key\":\"value\"}\nnull\nnull\n"},
	} {
		var out bytes.Buffer
		callFunc(context.Background(), new(echoCaller), "Test.Echo", args, tc.format, &out)
		if out.String() != tc.want {
			t.Errorf("%s output = %q, want %q", tc.format, out.String(), tc.want)
		}
	}
}

func TestCallFuncBusinessError(t *testing.T) {
	var out bytes.Buffer
	c := &echoCaller{err: errorhandler.ErrServer}
	callFunc(context.Background(), c, "Test.Echo", [][]byte{[]byte(`"partial"`)}, Json, &out)
	var values []json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &values); err != nil || len(values) != 2 ||
		string(values[0]) != `"partial"` || !bytes.Contains(values[1], []byte(c.err.Error())) {
		t.Fatalf("expected a result and an RPC error, got %s", out.Bytes())
	}
}
