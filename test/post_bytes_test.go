package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/nyan233/littlerpc/core/client"
	context2 "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/msgparser"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/middle/codec"
	"github.com/nyan233/littlerpc/core/middle/plugin"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

type gatewayMessage struct {
	Name string `json:"name"`
}

func (*integrationMatrixService) Greet(ctx *context2.Context, req gatewayMessage) (gatewayMessage, error) {
	if req.Name == "fail" {
		return req, errors.New("greeting failed")
	}
	return gatewayMessage{Name: ctx.Header.Load("prefix") + req.Name}, nil
}

func (*integrationMatrixService) Pair(_ *context2.Context, value string) (string, string, error) {
	return value, value, nil
}

// Overwrite the reply immediately so the test doesn't depend on sync.Pool reuse.
type overwriteOnFreeParser struct{ msgparser.Parser }

func (p overwriteOnFreeParser) FreeMessage(msg *message.Message) {
	data := msg.Payloads()
	for i := range data {
		data[i] = 0
	}
	p.Parser.FreeMessage(msg)
}

func TestPostWithBytes(t *testing.T) {
	addr := integrationTCPAddress(t)
	startIntegrationServer(t, transport.DDIOTCP, addr)
	c := newIntegrationClient(t, transport.DDIOTCP, addr, client.WithMuxConnectionNumber(1), func(cfg *client.Config) {
		factory := cfg.ParserFactory
		cfg.ParserFactory = func(a msgparser.Allocator, size uint32) msgparser.Parser {
			return overwriteOnFreeParser{factory(a, size)}
		}
	})
	ctx, cancel := context2.WithTimeout(context2.Background(), integrationCallTimeout)
	defer cancel()
	ctx.Header.Store("prefix", "hello ")

	const method = integrationServiceName + ".Greet"
	first, err := c.PostWithBytes(method, nil, ctx, []byte(`{"name":"Alice"}`))
	if err != nil || string(first) != `{"name":"hello Alice"}` {
		t.Fatalf("Greet returned %q, %v", first, err)
	}
	opts := []client.CallOption{client.WithCallCodec("json"), client.WithCallPacker("gzip")}
	second, err := c.PostWithBytes(method, opts, ctx, []byte(`{"name":"Grace"}`))
	if err != nil || string(second) != `{"name":"hello Grace"}` {
		t.Fatalf("compressed Greet returned %q, %v", second, err)
	}
	empty, err := c.PostWithBytes(integrationServiceName+".Echo", nil, ctx, []byte(`""`))
	if err != nil || empty != nil {
		t.Fatalf("zero-value reply = %q, %v", empty, err)
	}

	// Ordinary Post must still let the JSON codec handle []byte.
	data := []byte("ordinary Post")
	var reply []byte
	if err := c.Post(integrationServiceName+".EchoBytes", nil, ctx, data, &reply); err != nil || !bytes.Equal(reply, data) {
		t.Fatalf("Post returned %q, %v", reply, err)
	}
}

// Only the server has string values. Applying this codec to []byte on the
// client would fail, as would falling back to JSON for a binary payload.
type gatewayStringCodec struct{}

func (gatewayStringCodec) Scheme() string { return "gateway-test-string" }

func (gatewayStringCodec) Marshal(v interface{}) ([]byte, error) {
	s, ok := v.(string)
	if !ok {
		return nil, errors.New("expected string")
	}
	return []byte(s), nil
}

func (gatewayStringCodec) Unmarshal(data []byte, v interface{}) error {
	dst, ok := v.(*string)
	if !ok {
		return errors.New("expected *string")
	}
	*dst = string(data)
	return nil
}

func init() { codec.Register(gatewayStringCodec{}) }

func TestPostWithBytesBinary(t *testing.T) {
	addr := integrationTCPAddress(t)
	startIntegrationServer(t, transport.DDIOTCP, addr)
	c := newIntegrationClient(t, transport.DDIOTCP, addr)
	ctx, cancel := context2.WithTimeout(context2.Background(), integrationCallTimeout)
	defer cancel()

	opts := []client.CallOption{client.WithCallCodec("gateway-test-string"), client.WithCallLRPCMuxWriter()}
	body := []byte{0xff, 0, 0x80, 0x42}
	reply, err := c.PostWithBytes(integrationServiceName+".Echo", opts, ctx, body)
	if err != nil || !bytes.Equal(reply, body) {
		t.Fatalf("binary response = %x, %v", reply, err)
	}
}

func TestPostWithBytesErrors(t *testing.T) {
	addr := integrationTCPAddress(t)
	startIntegrationServer(t, transport.DDIOTCP, addr)
	c := newIntegrationClient(t, transport.DDIOTCP, addr)
	ctx, cancel := context2.WithTimeout(context2.Background(), integrationCallTimeout)
	defer cancel()

	for _, tc := range []struct {
		method, body string
		code         int
	}{
		{"Greet", `{"name":"fail"}`, perror.Unknown},
		{"Greet", `not-json`, perror.CodecMarshalErr},
		{"Pair", `"two"`, perror.ClientError},
	} {
		reply, err := c.PostWithBytes(integrationServiceName+"."+tc.method, nil, ctx, []byte(tc.body))
		if desc, ok := err.(perror.LErrorDesc); !ok || desc.Code() != tc.code || reply != nil {
			t.Errorf("%s(%s) returned %q, %v, want nil and error code %d", tc.method, tc.body, reply, err, tc.code)
		}
	}
	for _, opt := range []client.CallOption{client.WithCallCodec("missing-codec"), client.WithCallPacker("missing-packer")} {
		if reply, err := c.PostWithBytes(integrationServiceName+".Greet", []client.CallOption{opt}, ctx, []byte(`{}`)); err == nil || reply != nil {
			t.Fatalf("unregistered codec or packer returned %q, %v", reply, err)
		}
	}
	cancel()
	reply, err := c.PostWithBytes(integrationServiceName+".Greet", nil, ctx, []byte(`{}`))
	if !errors.Is(err, context.Canceled) || reply != nil {
		t.Fatalf("cancelled call returned %q, %v", reply, err)
	}
}

type payloadPlugin struct {
	plugin.AbstractClient
	request, response any
}

func (p *payloadPlugin) Request4C(_ *context2.Context, req any, _ *message.Message) perror.LErrorDesc {
	p.request = req
	return nil
}

func (p *payloadPlugin) AfterReceive4C(_ *context2.Context, rsp any, _ perror.LErrorDesc) perror.LErrorDesc {
	p.response = rsp
	return nil
}

func TestClientPluginPayloads(t *testing.T) {
	addr := integrationTCPAddress(t)
	startIntegrationServer(t, transport.DDIOTCP, addr)
	p := new(payloadPlugin)
	c := newIntegrationClient(t, transport.DDIOTCP, addr, client.WithPlugin(p))
	ctx, cancel := context2.WithTimeout(context2.Background(), integrationCallTimeout)
	defer cancel()

	const method = integrationServiceName + ".Greet"
	req := &gatewayMessage{Name: "Alice"}
	var rsp gatewayMessage
	if err := c.Post(method, nil, ctx, req, &rsp); err != nil {
		t.Fatal(err)
	}
	if p.request != req || p.response != &rsp {
		t.Fatalf("Post plugin got %T, %T", p.request, p.response)
	}

	var decoded []byte
	if err := c.Post(integrationServiceName+".EchoBytes", nil, ctx, []byte("typed"), &decoded); err != nil {
		t.Fatal(err)
	}
	if input, ok := p.request.(*[]byte); !ok || string(*input) != "typed" || p.response != &decoded {
		t.Fatalf("Post with a byte slice got %T, %T", p.request, p.response)
	}

	body := []byte(`{"name":"Grace"}`)
	reply, err := c.PostWithBytes(method, nil, ctx, body)
	if err != nil {
		t.Fatal(err)
	}
	in, okIn := p.request.([]byte)
	out, okOut := p.response.([]byte)
	if !okIn || !okOut || !bytes.Equal(in, body) || !bytes.Equal(out, reply) {
		t.Fatalf("PostWithBytes plugin got %T %v, %T %v", p.request, p.request, p.response, p.response)
	}

	const add = integrationServiceName + ".Add"
	var sum int64
	if err := c.Request2(add, nil, 3, ctx, 2, 3, &sum); err != nil {
		t.Fatal(err)
	}
	args, okIn := p.request.([]any)
	results, okOut := p.response.([]any)
	if !okIn || len(args) != 3 || args[0] != ctx || args[1] != 2 || !okOut || len(results) != 1 || results[0] != &sum {
		t.Fatalf("Request2 plugin got %#v, %#v", p.request, p.response)
	}
	if _, err := c.RawCall(add, nil, ctx, 7, 8); err != nil {
		t.Fatal(err)
	}
	args, okIn = p.request.([]any)
	results, okOut = p.response.([]any)
	if !okIn || len(args) != 3 || args[1] != 7 || !okOut || len(results) != 1 || results[0] != float64(15) {
		t.Fatalf("RawCall plugin got %#v, %#v", p.request, p.response)
	}
}
