# protoc-gen-go-lrpc

The plugin reads standard Protobuf RPC declarations and generates a typed proxy,
a server interface, an unimplemented stub, method descriptors and registration helpers.
Use protoc, protoc-gen-go and the plugin from the same LittleRPC checkout as the runtime.

## Install the local plugin

From the repository root, with the Go binary directory on your PATH, run

```shell
go -C cmd/protoc-gen-go-lrpc install .
```

## Generate and test the example

```shell
cd cmd/protoc-gen-go-lrpc/test
protoc --go_out=. --go-lrpc_out=. registry.proto
go test ./...
```

| Method in [registry.proto](test/registry.proto) | Proxy result | Server API |
| --- | --- | --- |
| List | `*Snapshot` | return a snapshot |
| Watch | `*stream.Receiver[ChangeBatch]` | call `out.Send(batch)` |
| Publish | `*stream.ClientStream[ChangeBatch, PublishResult]` | read until EOF and return one result |
| Subscribe | `*stream.BidiClient[WatchCommand, WatchReply]` | use `*stream.BidiServer[WatchCommand, WatchReply]` |

Unary-only services require only `Request2` on their caller. Stream methods use
`OpenStream` and return an error if the remote peer rejects the call. See the
[integration test](test/pb/registry/registry_test.go) for server registration,
Protobuf codec setup, zero-length messages and half-close behavior.
These stubs use the native LittleRPC transport. Direct gRPC HTTP/2 interoperability
requires a separate transport implementation.
