# LittleRpc

**English (US)** · [简体中文](./README.zh-CN.md)

[![Go Report Card](https://goreportcard.com/badge/github.com/nyan233/littlerpc)](https://goreportcard.com/report/github.com/nyan233/littlerpc) [![CI](https://github.com/nyan233/littlerpc/actions/workflows/ci.yml/badge.svg)](https://github.com/nyan233/littlerpc/actions/workflows/ci.yml) [![codecov](https://codecov.io/gh/nyan233/littlerpc/branch/main/graph/badge.svg?token=9S2QN667YY)](https://codecov.io/gh/nyan233/littlerpc) ![Go Version](https://img.shields.io/github/go-mod/go-version/nyan233/littlerpc) ![License](https://img.shields.io/github/license/nyan233/littlerpc?color=fef&label=License&logo=fe&logoColor=blue)

LittleRpc is a lightweight Go RPC framework built on [ddio](https://github.com/nyan233/ddio).
Clients and servers use TCP (`ddio_tcp`) by default. Processes on the same host can also use Unix domain sockets (`ddio_uds`).

Use `Post` or `Request2` to call Go methods with typed arguments. Gateways and debugging tools can
forward encoded arguments with `PostWithBytes` or `RawCall` without decoding and re-encoding them.

[Streaming RPCs](./core/stream/README.md) support watches, uploads and bidirectional conversations
on the same connection as unary calls. Use [protoc-gen-go-lrpc](./cmd/protoc-gen-go-lrpc) with
standard Protobuf service declarations, or run the [Watch example](./example/watch) to try cursor
recovery. See the [single-connection benchmarks](./benchmark/stream.md).

[Quick start](#quick-start) · [Transports](#transports) · [Connection pooling](#connection-pooling) · [Gateway forwarding](#gateway-forwarding) · [RawCall](#multiple-arguments-and-results) · [Migration](#migration) · [Examples and tools](#examples-and-tools) · [Benchmark](#benchmark)

## Quick start

LittleRpc requires Go 1.19 or later. Install the client and server packages in your Go module.

```sh
go get github.com/nyan233/littlerpc/core/client github.com/nyan233/littlerpc/core/server
```

If you've cloned the repository, run the [quick start example](./example/quick_start/main.go) from the repository root.

```sh
cd example
go run ./quick_start
```

The example starts a local server and client. The server prints `hello` when it receives the request.
The client prints the return value, `1048576`, and the program exits.

To test local changes from another module, run
`go mod edit -replace=github.com/nyan233/littlerpc=../littlerpc` in that module.
Adjust the path to point to your checkout.

## Transports

LittleRpc includes two transports. Both use unencrypted connections. For TLS, [register a custom transport](#custom-transports).

| Transport | Go constant | Example addresses | Use case |
| --- | --- | --- | --- |
| `ddio_tcp` (default) | `transport.DDIOTCP` | `127.0.0.1:9090` or `tcp://127.0.0.1:9090` | Local or remote calls |
| `ddio_uds` | `transport.DDIOUDS` | `/tmp/littlerpc.sock` or `unix:///tmp/littlerpc.sock` | Processes on the same host |

Select a transport with `server.WithNetwork` and `client.WithNetWork`. Both accept a string or a
[transport constant](./core/common/transport/engine_manager.go). The `tcp://` and `unix://` prefixes
are optional. If you supply one, it must match the selected transport.

On Windows, use `ddio_tcp`. [ddio v0.2.1](./go.mod) does not support Unix domain sockets on Windows.

### TCP

Save the following files in separate directories under the same Go module.
Run `go run ./server` in one terminal, then `go run ./client` in another. The client prints `hello`.

**Server** · `server/main.go`

When the first argument to `RegisterClass` is empty, the receiver type supplies the service name.
An RPC method takes a LittleRpc `*context.Context` first and returns an `error` last.
Additional arguments and return values are optional.

```go
package main

import (
	"log"

	"github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/server"
)

type Hello struct{}

func (*Hello) Echo(_ *context.Context, text string) (string, error) {
	return text, nil
}

func main() {
	const addr = "127.0.0.1:9090"
	s := server.New(server.WithAddressServer(addr))
	if err := s.RegisterClass("", &Hello{}, nil); err != nil {
		log.Fatal(err)
	}
	if err := s.Service(); err != nil {
		log.Fatal(err)
	}
}
```

**Client** · `client/main.go`

The third argument to `Request2` counts the request arguments, including the context.
Here, `2` counts the context and the string. The next argument, `&reply`, receives the result.

```go
package main

import (
	"fmt"
	"log"

	"github.com/nyan233/littlerpc/core/client"
	"github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/middle/ns"
)

func main() {
	const addr = "127.0.0.1:9090"
	c, err := client.New(client.WithNsStorage(ns.NewFixedStorage([]string{addr})))
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()

	var reply string
	if err := c.Request2("Hello.Echo", nil, 2, context.Background(), "hello", &reply); err != nil {
		log.Print(err)
		return
	}
	fmt.Println(reply)
}
```

### Unix domain sockets

Set `addr` to `"/tmp/littlerpc.sock"` in both files and replace the server and client constructors
as shown below. Service registration and method calls stay the same.

```go
// server/main.go
s := server.New(server.WithNetwork("ddio_uds"), server.WithAddressServer(addr))
```

```go
// client/main.go
c, err := client.New(
	client.WithNetWork("ddio_uds"),
	client.WithNsStorage(ns.NewFixedStorage([]string{addr})),
)
```

### Connection pooling

A `Client` shares **one connection per node address** by default. Each connection supports multiple
in-flight RPCs. For a busy node, use `WithMuxConnectionNumber` to let several connections read,
parse, and write messages in parallel.

```go
c, err := client.New(
	client.WithNsStorage(ns.NewFixedStorage([]string{addr})),
	client.WithMuxConnectionNumber(2),
)
```

The client selects a node, then cycles through that node's connections in round-robin order.
In the example above, creating the client opens no connections. The first two calls to a node
each open one connection. Later calls alternate between the two, even when calls are sequential.
An explicit `client.WithAddr(addr)` and a resolver that returns the same address share a pool.
`WithMuxConnectionNumber` treats values below 1 as 1.

The RPC's deadline and cancellation also apply while opening a connection. Calls waiting for
the same connection can cancel independently. If the initiating call cancels the dial, a
remaining caller can dial again with its own context. Cancellation after a successful dial
leaves the shared connection open.

**Idle connections close after one minute by default**, including the last connection to a node.
The timer starts when the last call finishes. A call running a plugin, encoding a request, or
waiting for a reply keeps the connection active. The idle timeout places no deadline on an RPC.

Pass `client.WithIdleConnTimeout(5 * time.Minute)` to `client.New` to change the timeout to five
minutes, or `client.WithIdleConnTimeout(0)` to disable idle cleanup. The same settings apply to TCP
and Unix domain sockets.

All connections on a client share a ddio engine. Each connection has its own read buffer, parser,
and set of pending calls. If a connection drops, only its pending calls fail. The client does
not replay them. It reconnects the next time it selects that connection.

### Read events and buffers

Both built-in transports use ddio's `OnRead` event automatically. You can omit `WithMessageParserOnRead()`.
When a connection becomes readable,
LittleRpc's [message parser](./core/common/msgparser/lrpc_msgparser.go) calls `ParseOnReader` to read
directly into that connection's buffer. The parser retains partial messages and grows the buffer as needed.

The default parser starts with 4 KiB per client connection and 64 KiB per server connection.
Set `server.WithReadBufferSize(32 * 1024)` to start with 32 KiB on the server.
This setting controls the initial capacity. Larger messages can still be read.

## Gateway forwarding

If a gateway already has a request body encoded for the target method, use
[`Client.PostWithBytes`](./core/client/client.go). It sends `req` as the only argument after the
context and returns the decompressed reply bytes. The gateway can forward both payloads directly.
The server keeps its existing method signature.

```go
func (c *Client) PostWithBytes(service string, opts []CallOption, ctx *context2.Context, req []byte) ([]byte, error)
```

This HTTP gateway calls the `Hello.Echo` method from the [TCP example](#tcp).
The gateway has already read the request body into `body`. Wrapping `r.Context()` gives the RPC client
the HTTP request's deadline and cancellation signal.

```go
import (
	"net/http"

	"github.com/nyan233/littlerpc/core/client"
	context2 "github.com/nyan233/littlerpc/core/common/context"
)

func forwardEcho(c *client.Client, r *http.Request, body []byte) ([]byte, error) {
	ctx := context2.NewContext(r.Context())
	return c.PostWithBytes("Hello.Echo", nil, ctx, body)
}
```

The default codec is JSON. Since `Hello.Echo` takes a string, the body must include the quotes
in `"hello"`. The reply includes them too. For a method that accepts a struct, you can pass a
body such as `{"id":42}` directly. A regular `Post` applies the codec to a `[]byte` argument,
so JSON encodes it as a Base64 string.

- To use a different codec, register it on both ends and select it with `client.WithCallCodec`.
  Compression, headers, and cancellation work the same way as with `Post`.
- LittleRpc copies the reply once before recycling the message. The caller can keep the bytes or write them to the HTTP response.
- On success, `PostWithBytes` returns `nil, nil` if the method has no result or sends an empty payload for a zero value.
  A failed call or a reply with more than one result yields `nil, err`.

### Multiple arguments and results

Use [`Client.RawCall`](./core/client/client.go) to forward multiple encoded arguments or receive
multiple results. LittleRpc handles framing, compression, and decompression. It skips argument
serialization and result deserialization.

```go
func (c *Client) RawCall(service string, opts []CallOption, ctx *context2.Context, args [][]byte) ([][]byte, error)
```

Each `args[i]` holds one encoded argument in method signature order. Pass `nil` if the method
takes only a context. In the [hello_world example](./example/hello_world/main.go), `Hello.Hello`
takes a string and an `int64`. Sending the two JSON values separately preserves the integer's
precision because it never passes through a `float64`.

```go
args := [][]byte{[]byte(`"Tony"`), []byte("9007199254740993")}
replies, err := c.RawCall("Hello.Hello", nil, context2.Background(), args)
if err != nil {
	log.Print(err)
	return
}
for _, reply := range replies {
	fmt.Println(string(reply))
}
// {"Name":"Tony","Id":9007199254740993}
```

The caller owns the returned `[][]byte`. Each result keeps its position, with `nil` for a zero value
sent as an empty payload. If the method has no results beyond its error, the slice is `nil`.
If the server returns both results and an error, `RawCall` returns both.

## Migration

If you used the default TCP transport, keep your existing addresses. LittleRpc now registers ddio
in the core package, so you can remove `import _ "github.com/nyan233/littlerpc/plugins/ddio"`.
If you selected a transport explicitly, check the configuration on both ends.

| Previous setting | Migration |
| --- | --- |
| `nbio_tcp`, `std_tcp` | Remove the network option or set it to `ddio_tcp`. |
| `nbio_unix`, `std_unix` | Use `ddio_uds` and point both ends at the same socket file. |
| `nbio_ws`, `nbio_udp`, `std_udp` | Register a custom transport for WebSocket or UDP. |
| `server.WithTlsServer`, `client.WithTlsClient` | These options were removed. Register a transport that supports TLS. |

The old transport names have no aliases. An unregistered name causes `client.New` or `s.Service()`
to return an error. Server plugins that monitor reads through `Event4S` should handle `plugin.OnRead`.
One read can contain a partial message or several messages. To count RPC requests, use `Receive4S`
and filter for `message.Call`.

### RawCall signature change

The variadic `RawCall(service, opts, args ...any)` signature has been removed. Pass the LittleRpc
context as the third argument and a `[][]byte` of encoded arguments as the fourth.
See [Multiple arguments and results](#multiple-arguments-and-results).
Wrap a standard Go context with `context2.NewContext(ctx)`. Use `Post` or `Request2` when you want
LittleRpc to encode and decode Go values.

### Client plugins

If your plugin implements [`Request4C` or `AfterReceive4C`](./core/middle/plugin/plugin.go),
change the second parameter from `[]interface{}` to `any`. Use a type assertion or type switch
to inspect the payload. Server plugin interfaces are unchanged.

| Method | Second argument to `Request4C` | Second argument to `AfterReceive4C` |
| --- | --- | --- |
| `Post` | Original request, e.g. `*GetRequest` | Caller-provided result pointer, e.g. `*GetReply` |
| `PostWithBytes` | Encoded `[]byte` | Decompressed `[]byte` |
| `Request2` | `[]any` with the RPC context first | `[]any` of result pointers |
| `RawCall` | `[][]byte` of encoded arguments, excluding the context | `[][]byte` of decompressed results in return order |

When `Post` takes a `[]byte` argument, `Request4C` receives a `*[]byte`. Plugins can therefore use
`data, ok := req.([]byte)` to identify requests from `PostWithBytes`.

### Custom transports

To use Go's standard networking library, TLS, or another protocol, implement the
[transport interfaces](./core/common/transport/transport.go). Before creating the client or starting
the server, register the two builders with `RegisterClientEngine` and `RegisterServerEngine` on
[`transport.Manager`](./core/common/transport/engine_manager.go). Configure the same transport name
on both ends.

Starting in v0.5.1, custom client transports must implement
`NewConn(ctx *rpcctx.Context, config NetworkClientConfig) (ConnAdapter, error)`.
The first parameter is the [LittleRpc context](./core/common/context/context.go) of the call
that starts the dial. Pass `ctx.OriginCtx` to your dialer and release the reference when dialing ends.

Custom transports deliver data through `OnMessage` by default. If the transport supports read
notifications, set `client.WithMessageParserOnRead()` and `server.WithMessageParserOnRead()`
to let LittleRpc manage the read buffers.

## Examples and tools

[All examples](./example/README.md)

- [hello_world](./example/hello_world) forwards encoded arguments with `RawCall`. [multi_instance](./example/multi_instance) shares one client across services.
- The [codec example](./example/codec/protobuf) shows how to register Protobuf and select JSON per call. You can also add compression algorithms or use the built-in [gzip packer](./core/middle/packer/packet_gzip.go).
- [Load balancing](./example/balance) covers random selection, hashing, consistent hashing, and round-robin selection with `client.WithAddr`.
- The [Prometheus plugin](./plugins/metrics/prometheus/README.md) tracks calls and bytes sent and received.
- [pxtor](./cmd/pxtor/Readme.md) generates Go client proxies from service methods. See the [file service example](./example/proxy).
- [lrpcurl](./cmd/lrpcurl) calls services over TCP. To list services and methods, enable `server.WithReflection()` on the server.

Install both command-line tools from the repository root.

```sh
go install ./cmd/pxtor ./cmd/lrpcurl
```

With the [TCP server](#tcp) running, use `lrpcurl` to call `Hello.Echo`. The `-c` flag takes a JSON
array. The tool passes each element's original JSON bytes to `RawCall`. The last element of the
output array holds the call error, which is `null` on success.

```sh
lrpcurl -a 127.0.0.1:9090 -o call_func -s Hello.Echo -c '["hello"]' -t json
# ["hello",null]
```

## Benchmark

> **Update pending.** These results are from March 2023, before LittleRpc switched to ddio.
> Results for the current version will follow a new run on separate client and server hosts.

The [rpcx-benchmark](https://github.com/rpcxio/rpcx-benchmark) workload simulated 10 µs of processing per request.
The client and server ran on separate machines, each with a 16-core AMD EPYC 7T83, 64 GB of ECC memory,
and a 7.5 Gbit/s network link. The chart labels `lrpc` and `lrpc-async` refer to two LittleRpc server scheduling modes.

![Throughput, P99, mean, and maximum latency across RPC frameworks at 100, 500, 2,000, and 5,000 concurrent clients in 2023](https://raw.githubusercontent.com/zbh255/source/f09ac7ab0e4318c937b266cbd8b03f72f1dbb0aa/rpc-bench1.svg)

[Original data and Matplotlib script](https://github.com/nyan233/littlerpc/blob/0c8d5c48abaf79c2036ebf362a9b795f79402d72/gen_graph.py) · [Original benchmark setup](https://github.com/nyan233/littlerpc/blob/0c8d5c48abaf79c2036ebf362a9b795f79402d72/README.md#benchmark)

## Acknowledgments

LittleRpc draws on the designs of [rpcx](https://github.com/smallnest/rpcx),
[grpc-go](https://github.com/grpc/grpc-go), and [net/rpc](https://github.com/golang/go/tree/master/src/net/rpc).

## License

[MIT](./LICENSE)
