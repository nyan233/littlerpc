# LittleRpc

[English (US)](./README.md) · **简体中文**

[![Go Report Card](https://goreportcard.com/badge/github.com/nyan233/littlerpc)](https://goreportcard.com/report/github.com/nyan233/littlerpc) [![CI](https://github.com/nyan233/littlerpc/actions/workflows/ci.yml/badge.svg)](https://github.com/nyan233/littlerpc/actions/workflows/ci.yml) [![codecov](https://codecov.io/gh/nyan233/littlerpc/branch/main/graph/badge.svg?token=9S2QN667YY)](https://codecov.io/gh/nyan233/littlerpc) ![Go Version](https://img.shields.io/github/go-mod/go-version/nyan233/littlerpc) ![License](https://img.shields.io/github/license/nyan233/littlerpc?color=fef&label=License&logo=fe&logoColor=blue)

LittleRpc 是一个基于 [ddio](https://github.com/nyan233/ddio) 的轻量级 Go RPC 框架。
客户端和服务端默认使用 TCP（`ddio_tcp`），同机进程也可以使用 Unix 域套接字（`ddio_uds`）。

用 `Post` 或 `Request2` 调用 Go 方法。网关和调试工具可以用 `PostWithBytes` 或 `RawCall`
直接转发已编码的参数，省去一次解码和重新编码。

通过[流式调用](#流式调用)实现 Watch、连续上传和双向收发。
可以用 Go 或 Protobuf 定义服务，也可以直接运行 [Watch 示例](./example/watch)。

[快速开始](#快速开始) · [流式调用](#流式调用) · [传输配置](#传输配置) · [客户端连接池](#客户端连接池) · [网关透传](#网关透传) · [RawCall](#多参数字节透传) · [从旧版本迁移](#从旧版本迁移) · [示例与工具](#示例与工具) · [性能对比](#性能对比)

## 快速开始

需要 Go 1.19 或更高版本。在自己的 Go 模块里安装客户端和服务端。

```sh
go get github.com/nyan233/littlerpc/core/client github.com/nyan233/littlerpc/core/server
```

如果已经克隆了仓库，可以直接在仓库根目录运行[快速开始示例](./example/quick_start/main.go)。

```sh
cd example
go run ./quick_start
```

示例在本机启动服务端和客户端。服务端收到请求后打印 `hello`，客户端打印返回值 `1048576`，随后程序退出。

要在其他模块中测试本地改动，可以在该模块中执行
`go mod edit -replace=github.com/nyan233/littlerpc=../littlerpc`，将路径换成本地仓库的实际位置。

## 流式调用

从 `v0.6.0` 起，多个流和普通 RPC 可以共用一条连接，Mux 和 NoMux 都支持流式调用。
例如，配置中心的客户端先用 `List` 取一次快照，再用 `Watch` 订阅该版本之后的变更。

### 运行 Watch

在仓库根目录打开两个终端。先在第一个终端启动[服务端](./example/watch/registry.go)，再在第二个终端启动[客户端](./example/watch/main.go)。

```sh
cd example
go run ./watch -serve
```

```sh
cd example
go run ./watch
```

客户端会先打印快照，之后每秒打印一条带版本号的更新。按 Ctrl+C 停止订阅。
在 `example` 目录运行 `go test ./watch -run TestWatchRecovery -v`，可以验证断线补读和游标过期后的快照恢复。

### 实现 Watch

**服务端**用 `s.RegisterClass("Registry", registry, nil)` 注册服务。框架在上下文之后注入
`*stream.Sender[Change]`。示例中的 `r.next` 先查历史记录，没有新版本时等待更新或 `ctx.Done()`。
这里的 `rpcctx` 和 `stream` 分别来自 `github.com/nyan233/littlerpc/core/common/context` 和
`github.com/nyan233/littlerpc/core/stream`。

```go
func (r *Registry) Watch(ctx *rpcctx.Context, out *stream.Sender[Change], req *WatchRequest) error {
	after := req.AfterRevision
	for {
		change, err := r.next(ctx, after)
		if err != nil {
			return err
		}
		if err := out.Send(&change); err != nil {
			return err
		}
		after = change.Revision
	}
}
```

**客户端**每次开流都创建一个新的 `Receiver`。正常结束时，`Recv()` 返回 `io.EOF`。
提前退出时，`defer rx.Close()` 会取消订阅并释放未读消息。

```go
func watch(ctx *rpcctx.Context, c *client.Client, after uint64, apply func(Change) error) error {
	req := &WatchRequest{AfterRevision: after}
	rx := new(stream.Receiver[Change])
	if err := c.OpenStream("Registry.Watch", nil, ctx, req, rx); err != nil {
		return err
	}
	defer rx.Close()

	for {
		change, err := rx.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := apply(*change); err != nil {
			return err
		}
	}
}
```

使用 [pxtor 生成的代理](./example/watch/registry_proxy.go)时，可用 `rx, err := NewRegistry(c).Watch(ctx, req)` 打开同一个流。

**断线续订**由应用负责。处理成功后再保存版本号，重连时把这个版本号传给 `AfterRevision`。
[完整示例](./example/watch/main.go)在内存中保留最近 32 个版本。游标过期时，客户端重新调用 `List` 取得快照，再订阅后续变更。

### 用 Protobuf 定义流

[protoc-gen-go-lrpc](./cmd/protoc-gen-go-lrpc) 根据标准 Protobuf 的 `stream` 标记生成客户端代理和服务端接口。
[registry.proto](./cmd/protoc-gen-go-lrpc/test/registry.proto) 展示了三种流式方法。

| 调用方式 | Protobuf 方法 | 客户端用法 |
| --- | --- | --- |
| 服务端流 | `rpc Watch(WatchRequest) returns (stream ChangeBatch)` | 调用 `Watch(ctx, req)`，循环 `Recv()` |
| 客户端流 | `rpc Publish(stream ChangeBatch) returns (PublishResult)` | 调用 `Publish(ctx)`，逐批 `Send(batch)`，最后用 `CloseAndRecv()` 取结果 |
| 双向流 | `rpc Subscribe(stream WatchCommand) returns (stream WatchReply)` | 调用 `Subscribe(ctx)`，并行收发，`CloseSend()` 后还能继续接收 |

在同版本仓库根目录运行 `go -C cmd/protoc-gen-go-lrpc install .` 安装插件（需要 Go 1.22 或更高版本）。
将 `protoc`、`protoc-gen-go` 和 `protoc-gen-go-lrpc` 加入 PATH 后，在 `cmd/protoc-gen-go-lrpc/test`
目录运行 `protoc --go_out=. --go-lrpc_out=. registry.proto` 即可生成示例代码。

生成的代码使用 LittleRpc 协议，不能直连 gRPC HTTP/2 服务。默认编码为 JSON。
切换到 Protobuf 编码时，双方先[注册编解码器](./example/codec/protobuf/codec.go)，客户端再指定 `client.WithCodec("protobuf")`。

更多细节见[流控与消息大小限制](./core/stream/README.md)、[单连接基准](./benchmark/stream.md)和 [Mux 大小消息混发测试](./benchmark/mux-fairness.md)。

## 传输配置

LittleRpc 内置两种传输，默认使用 TCP。两者均为明文连接。需要 TLS 时，请[注册自定义传输](#注册自定义传输)。

| 传输名 | Go 常量 | 地址示例 | 适用场景 |
| --- | --- | --- | --- |
| `ddio_tcp`（默认） | `transport.DDIOTCP` | `127.0.0.1:9090` 或 `tcp://127.0.0.1:9090` | 本机或跨主机通信 |
| `ddio_uds` | `transport.DDIOUDS` | `/tmp/littlerpc.sock` 或 `unix:///tmp/littlerpc.sock` | 同一台机器上的进程间通信 |

通过 `server.WithNetwork` 和 `client.WithNetWork` 选择传输，参数可用字符串或
[`transport` 包中的常量](./core/common/transport/engine_manager.go)。地址前缀 `tcp://` 或
`unix://` 可以省略，填写时必须与所选传输匹配。

当前使用的 [ddio v0.2.1](./go.mod) 暂不支持 Windows 上的 UDS。Windows 请使用 `ddio_tcp`。

### TCP

将下面两个文件放在同一 Go 模块的不同目录中。先运行 `go run ./server`，再在另一个终端运行
`go run ./client`，客户端会打印 `hello`。

**服务端** `server/main.go`

`RegisterClass` 的第一个参数留空时，服务名取自接收器类型。RPC 方法的第一个参数是
LittleRpc 的 `*context.Context`，最后一个返回值是 `error`。业务参数和业务返回值都可以省略。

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

**客户端** `client/main.go`

`Request2` 的第三个参数是请求参数个数。这里的 `2` 包含上下文和字符串，后面的 `&reply` 用来接收结果。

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

### Unix 域套接字

将上面两个文件中的 `addr` 都改为 `"/tmp/littlerpc.sock"`，并分别替换创建服务端和客户端的代码。
注册服务和调用方法的代码保持不变。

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

### 客户端连接池

同一个 `Client` 默认对每个节点地址复用 **1 条连接**。每条连接都能并发处理多个 RPC。
如果单个节点的并发量较大，可以用 `WithMuxConnectionNumber` 增加连接数，让不同连接并行收发和解析消息。

```go
c, err := client.New(
	client.WithNsStorage(ns.NewFixedStorage([]string{addr})),
	client.WithMuxConnectionNumber(2),
)
```

客户端先选节点，再在该地址内轮询。以上配置创建客户端时不会拨号，第一次请求建立第一条连接，
第二次请求建立第二条，后续交替复用。即使请求是串行的，也会按这个顺序建连。
`client.WithAddr(addr)` 与名称解析返回相同地址时共用连接池。连接数小于 1 时按 1 处理。

RPC 的取消和截止时间在拨号阶段也会生效。等待同一次拨号的调用可以独立取消。
如果发起拨号的调用取消了这次拨号，仍在等待的调用可以用自己的上下文重新拨号。
建连成功后，取消原调用不会关闭共享连接。

**默认每条连接连续空闲 1 分钟后自动关闭**，包括节点的最后一条连接。下次请求按需重建。
从最后一个调用结束开始计时，正在执行插件、编码或等待响应的调用都会阻止该连接被回收。
这个超时不限制单次 RPC 的执行时间。

在 `client.New` 中传入 `client.WithIdleConnTimeout(5 * time.Minute)` 可改为 5 分钟，
传入 `client.WithIdleConnTimeout(0)` 可关闭空闲回收。TCP 和 Unix 域套接字使用相同的规则。

所有连接共用一个 ddio 引擎，各自维护读缓冲、解析器和等待响应的请求。
连接断开时，只有该连接上未完成的调用会收到连接错误。客户端不会自动重放请求，
下次轮到该连接时才重新拨号。

### 读事件与缓冲区

两种内置传输都使用 ddio 的 `OnRead` 事件，无需设置 `WithMessageParserOnRead()`。
连接可读时，LittleRpc 的[消息解析器](./core/common/msgparser/lrpc_msgparser.go)通过
`ParseOnReader` 直接把数据读入该连接的缓冲区。解析器会保留未收完整的消息，并按需扩容。

默认解析器在客户端为每条连接分配 4 KiB 的初始读缓冲，在服务端分配 64 KiB。
服务端可用 `server.WithReadBufferSize(32 * 1024)` 将初始容量改为 32 KiB。
这个选项不限制单条消息的大小。

## 网关透传

如果网关拿到的请求体已经按 RPC 方法的入参类型编码，可以直接调用
[`Client.PostWithBytes`](./core/client/client.go)。客户端把 `req` 作为唯一的业务参数写入消息，
返回解压后的业务响应字节，省去网关侧的请求序列化和响应反序列化。服务端沿用原来的方法签名。

```go
func (c *Client) PostWithBytes(service string, opts []CallOption, ctx *context2.Context, req []byte) ([]byte, error)
```

下面的 HTTP 网关调用 [TCP 示例](#tcp)中的 `Hello.Echo` 方法。`body` 是网关已读出的 HTTP 请求体，
`context2.NewContext` 将 HTTP 请求的取消信号和截止时间传给 RPC 客户端。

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

默认编码是 JSON。`Hello.Echo` 接收字符串，传入 `"hello"` 时要保留双引号，
返回的字节也包含双引号。对于接收结构体的方法，可以直接传入 `{"id":42}` 这样的请求体。
普通 `Post` 仍会按 Codec 编码 `[]byte`，例如 JSON 会将它编码为 Base64 字符串。

- 两端注册其他 Codec 后，可用 `client.WithCallCodec` 指定编码。压缩、请求头和上下文取消与 `Post` 一致。
- 响应在消息回收前复制一次，调用方可直接写回 HTTP 客户端或保留这份数据。
- 没有业务返回值或服务端用空载荷表示零值时，返回 `nil, nil`。调用失败或业务返回值超过一个时，返回 `nil, err`。

### 多参数字节透传

调试工具或网关需要转发多个参数、接收多个返回值时，可以用 [`Client.RawCall`](./core/client/client.go)。
客户端只处理消息封装、压缩和解压，跳过业务参数的序列化和返回值的反序列化。

```go
func (c *Client) RawCall(service string, opts []CallOption, ctx *context2.Context, args [][]byte) ([][]byte, error)
```

每个 `args[i]` 对应一个已编码的业务参数，按服务端方法的参数顺序排列。无参数时传 `nil`。
例如 [hello_world](./example/hello_world/main.go) 的 `Hello.Hello` 接收一个字符串和一个 `int64`。
使用默认 JSON 编码时，分别传入字符串和整数的 JSON 表示，整数无需经过 `float64`。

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

返回的 `[][]byte` 由调用方持有。每个业务返回值占一个位置，服务端用空载荷表示的零值对应 `nil`。
没有业务返回值时，结果切片为 `nil`。服务端同时返回业务结果和错误时，`RawCall` 会一并返回两者。

## 从旧版本迁移

原来使用默认 TCP 的项目可以保留现有地址。ddio 已在核心包中注册，可以删除
`import _ "github.com/nyan233/littlerpc/plugins/ddio"`。显式指定过传输的项目需要同时检查客户端和服务端的配置。

| 旧配置 | 迁移方式 |
| --- | --- |
| `nbio_tcp`、`std_tcp` | 删除网络选项，或改用 `ddio_tcp` |
| `nbio_unix`、`std_unix` | 改用 `ddio_uds`，两端指向同一个套接字文件 |
| `nbio_ws`、`nbio_udp`、`std_udp` | 需要 WebSocket 或 UDP 时自行注册传输 |
| `server.WithTlsServer`、`client.WithTlsClient` | 这两个选项已移除。需要 TLS 的连接请使用支持 TLS 的自定义传输 |

旧传输名没有兼容别名。使用未注册的名称时，`client.New` 或 `s.Service()` 会返回错误。
如果服务端插件通过 `Event4S` 监听读事件，请处理 `plugin.OnRead`。一次读事件可能只收到部分消息，
也可能收到多条消息。按请求统计时可使用 `Receive4S` 并筛选 `message.Call`。

### RawCall 签名变更

旧的 `RawCall(service, opts, args ...any)` 已移除。迁移时将 LittleRpc 上下文单独作为第三个参数，
把已编码的业务参数组成 `[][]byte` 作为第四个参数，详见[多参数字节透传](#多参数字节透传)。
已有标准库上下文时，用 `context2.NewContext(ctx)` 转换。需要框架编解码 Go 值时使用 `Post` 或 `Request2`。

### 客户端插件

自定义客户端插件如果实现了 [`Request4C` 或 `AfterReceive4C`](./core/middle/plugin/plugin.go)，
请将第二个参数的类型从 `[]interface{}` 改为 `any`。插件可以用类型断言或类型开关处理业务数据。
服务端插件接口保持不变。

| 调用方式 | `Request4C` 的第二个参数 | `AfterReceive4C` 的第二个参数 |
| --- | --- | --- |
| `Post` | 原始请求，例如 `*GetRequest` | 调用方提供的响应指针，例如 `*GetReply` |
| `PostWithBytes` | 已编码的 `[]byte` | 解压后的 `[]byte` |
| `Request2` | `[]any`，首项为 RPC 上下文 | `[]any`，各项为响应指针 |
| `RawCall` | `[][]byte`，只含已编码的业务参数 | `[][]byte`，按顺序保留解压后的业务返回值 |

当 `Post` 的业务参数本身是 `[]byte` 时，`Request4C` 收到 `*[]byte`。因此插件可以用
`data, ok := req.([]byte)` 判断请求是否来自 `PostWithBytes`。

### 注册自定义传输

需要基于 Go 标准库的实现、TLS 或其他协议时，可实现[传输接口](./core/common/transport/transport.go)，
在创建客户端和启动服务端之前，分别通过 [`transport.Manager`](./core/common/transport/engine_manager.go)
的 `RegisterClientEngine` 和 `RegisterServerEngine` 注册，再用相同的传输名配置两端。

从 v0.5.1 起，自定义客户端传输需要实现
`NewConn(ctx *rpcctx.Context, config NetworkClientConfig) (ConnAdapter, error)`。
第一个参数是发起拨号的调用所用的 [LittleRpc 上下文](./core/common/context/context.go)。
将 `ctx.OriginCtx` 传给拨号函数，拨号结束后释放对上下文的引用。

自定义传输默认通过 `OnMessage` 交付数据。若实现支持可读通知，可分别设置
`client.WithMessageParserOnRead()` 和 `server.WithMessageParserOnRead()`，由 LittleRpc 管理读缓冲区。

## 示例与工具

[全部示例](./example/README.md)

- [多参数字节透传示例](./example/hello_world)演示 `RawCall`，[多服务示例](./example/multi_instance)演示如何复用客户端。
- [编解码器示例](./example/codec/protobuf)演示如何注册 Protobuf 并按请求切换到 JSON。压缩算法也可扩展，内置 [gzip](./core/middle/packer/packet_gzip.go)。
- [负载均衡示例](./example/balance)演示随机、哈希、一致性哈希，以及通过 `client.WithAddr` 按请求轮询。
- [Prometheus 插件](./plugins/metrics/prometheus/README.md)提供调用次数和收发字节数指标。
- [pxtor](./cmd/pxtor/Readme.md) 根据服务方法生成 Go 客户端代理，完整用法见[文件服务示例](./example/proxy)。
- [lrpcurl](./cmd/lrpcurl) 通过 TCP 调试服务。查询服务和方法列表时，需在服务端启用 `server.WithReflection()`。

在仓库根目录运行以下命令安装两个命令行工具。

```sh
go install ./cmd/pxtor ./cmd/lrpcurl
```

启动上文的 [TCP 服务端](#tcp) 后，可用 `lrpcurl` 调用 `Hello.Echo`。
`-c` 接收 JSON 数组，工具把每一项的原始 JSON 字节交给 `RawCall`。
输出数组的最后一项是调用错误，成功时为 `null`。

```sh
lrpcurl -a 127.0.0.1:9090 -o call_func -s Hello.Echo -c '["hello"]' -t json
# ["hello",null]
```

## 性能对比

> **待更新**　下图来自 2023 年 3 月的双机测试，当时 LittleRpc 尚未迁移到 ddio。
> 当前版本的结果将在双机复测后补充。

这次测试使用 [rpcx-benchmark](https://github.com/rpcxio/rpcx-benchmark) 模拟 10 µs 的业务处理时间。
客户端和服务端各用一台机器，每台配备 16 核 AMD EPYC 7T83、64 GB ECC 内存和 7.5 Gbit/s 网络。
图中的 `lrpc` 和 `lrpc-async` 代表 LittleRpc 的两种服务端调度方式。

![2023 年双机测试中各 RPC 框架在 100、500、2,000 和 5,000 并发下的吞吐量、P99、平均和最大延迟](https://raw.githubusercontent.com/zbh255/source/f09ac7ab0e4318c937b266cbd8b03f72f1dbb0aa/rpc-bench1.svg)

[原始数据与 Matplotlib 绘图脚本](https://github.com/nyan233/littlerpc/blob/0c8d5c48abaf79c2036ebf362a9b795f79402d72/gen_graph.py) · [当时的测试说明](https://github.com/nyan233/littlerpc/blob/0c8d5c48abaf79c2036ebf362a9b795f79402d72/README.md#benchmark)

## 致谢

以下项目为 LittleRpc 的设计提供了参考。

- [rpcx](https://github.com/smallnest/rpcx)
- [grpc-go](https://github.com/grpc/grpc-go)
- [net/rpc](https://github.com/golang/go/tree/master/src/net/rpc)

## 许可证

[MIT](./LICENSE)
