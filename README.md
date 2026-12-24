# LittleRpc [![Go Report Card](https://goreportcard.com/badge/github.com/nyan233/littlerpc)](https://goreportcard.com/report/github.com/nyan233/littlerpc) [![Ci](https://github.com/nyan233/littlerpc/actions/workflows/ci.yml/badge.svg)](https://github.com/nyan233/littlerpc/actions/workflows/ci.yml) [![codecov](https://codecov.io/gh/nyan233/littlerpc/branch/main/graph/badge.svg?token=9S2QN667YY)](https://codecov.io/gh/nyan233/littlerpc) ![Go Version](https://img.shields.io/github/go-mod/go-version/nyan233/littlerpc) ![GitHub](https://img.shields.io/github/license/nyan233/littlerpc?color=fef&label=License&logo=fe&logoColor=blue)

LittleRpc 是一个基于 [ddio](https://github.com/nyan233/ddio) 的轻量级 Go RPC 框架。
客户端和服务端默认使用 `ddio_tcp`。同一台机器上的进程也可以通过 `ddio_uds` 使用 Unix 域套接字。

[快速开始](#快速开始) · [传输配置](#传输配置) · [客户端连接池](#客户端连接池) · [网关透传](#网关透传) · [RawCall](#多参数字节透传) · [从旧版本迁移](#从旧版本迁移) · [全部示例](./example/README.md) · [性能对比](#性能对比)

## 快速开始

需要 Go 1.19 或更高版本。在仓库根目录执行以下命令即可体验默认的 `ddio_tcp` 传输。

```sh
cd example
go run ./quick_start
```

[示例](./example/quick_start/main.go)在本机启动服务端和客户端。服务端收到请求后打印 `hello`，
客户端打印返回值 `1048576`，随后程序退出。

要在自己的 Go 模块中使用当前工作区的代码，可先用 `replace` 指向本地仓库。
下面假设仓库位于 `../littlerpc`。使用已发布的版本时，跳过第一条命令。

```sh
go mod edit -replace=github.com/nyan233/littlerpc=../littlerpc
go get github.com/nyan233/littlerpc/core/server github.com/nyan233/littlerpc/core/client
```

## 传输配置

LittleRpc 只内置以下两种传输，均不启用 TLS。使用 TCP 时可以省略两端的网络选项。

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

**默认每条连接连续空闲 1 分钟后自动关闭**，包括节点的最后一条连接。下次请求按需重建。
从最后一个调用结束开始计时，正在执行插件、编码或等待响应的调用都会阻止该连接被回收。
这个超时不限制单次 RPC 的执行时间。

在 `client.New` 中传入 `client.WithIdleConnTimeout(5 * time.Minute)` 可改为 5 分钟，
传入 `client.WithIdleConnTimeout(0)` 可关闭空闲回收。TCP 和 Unix 域套接字使用相同的规则。

所有连接共用一个 ddio 引擎，各自维护读缓冲、解析器和等待响应的请求。
连接断开时，只有该连接上未完成的调用会收到连接错误。客户端不会自动重放请求，
下次轮到该连接时才重新拨号。具体连接数可参考[内置连接池压测](./benchmark/pool.md)。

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

下面的 HTTP 网关复用上文的 `Hello.Echo` 服务。`body` 是网关已读出的 HTTP 请求体，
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

自定义传输默认通过 `OnMessage` 交付数据。若实现支持可读通知，可分别设置
`client.WithMessageParserOnRead()` 和 `server.WithMessageParserOnRead()`，由 LittleRpc 管理读缓冲区。

## 示例与工具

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

### 每个节点用几条连接

**2,000 并发时，从 1 条连接增至 2 条，吞吐量提高 25.7%，P99 增加 0.55 ms。**
在这组负载下，2、4、32 条连接的吞吐量相差不到 1%。如果优先考虑 P99，可以保留默认的单连接。
如果要提高吞吐量，可以先试 `client.WithMuxConnectionNumber(2)`。

| 每节点连接数 | LittleRpc · ddio RPC/s | ddio P99（ms） | LittleRpc · nbio RPC/s | gRPC RPC/s |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 388,719 | 8.64 | 215,775 | 173,132 |
| 2 | 488,725 | 9.19 | 250,587 | 233,174 |
| 4 | 485,132 | 10.90 | 405,505 | 283,963 |
| 8 | 448,629 | 12.28 | 453,672 | 297,660 |
| 10 | 453,796 | 11.83 | 443,978 | 293,724 |
| 16 | 449,910 | 12.25 | 462,797 | 309,727 |
| 32 | 485,116 | 12.08 | 456,004 | 290,043 |

上表固定 2,000 并发，每轮计时 100 万次，取三轮中位数，与下节的跨框架测试分开运行。
ddio v0.2.1 使用一个客户端的[内置连接池](#客户端连接池)。
迁移前的 nbio 版通过压测适配器在一个客户端中复用多条连接。gRPC 使用多个 `ClientConn`。
[四档并发、完整延迟和吞吐量范围](./benchmark/pool.md) · [长测逐轮数据](./benchmark/pool-long.csv)

### 十条连接的跨框架对照（ddio v0.2.1）

2026-12-24 使用 [rpcx-benchmark](https://github.com/rpcxio/rpcx-benchmark/tree/121eb691f5bb4dbee1631ca966d0ed72926c34d2)
复测 LittleRpc、arpc、gRPC、Kitex、net/rpc 和 rpcx。对比框架使用旧测试工程锁定的版本。
客户端和服务端在同一台 i7-14700KF 的 WSL2 环境中运行，分别绑定 8 个逻辑 CPU，使用 Go 1.24.6 和 TCP 回环连接。

每组共用 10 条连接，发送 581 字节的 Protobuf 请求，服务端用 `time.Sleep` 模拟 10 µs 业务处理。
ddio 版使用一个客户端的内置连接池，迁移前的 nbio 版沿用 10 个独立客户端。每轮先预热 1 万次，再计时 100 万次。
10 种配置、4 档并发各跑 3 轮，1.2 亿次计时调用全部通过响应校验。各组预热后和计时后的 TCP 连接数均为 10。
图中列出三轮的中位数，条形长度表示每秒成功调用数，P99 单位为毫秒。

![四档并发下各框架的吞吐量和 P99 延迟](./benchmark/comparison.svg)

2,000 并发时，ddio 版吞吐为 411,300 RPC/s，高于 gRPC 的 287,964，低于迁移前 nbio 版的 452,246。
三者 P99 分别为 12.64、20.20、15.29 ms。5,000 并发时，ddio 版三轮吞吐在 301,549–500,008 RPC/s 之间波动，
中位数为 427,346 RPC/s。

图中的 `sync` 和 `async` 是单独测试的服务端调度方式。连接管理和读事件处理也随版本变化，
这些结果反映整个 RPC 调用过程，不能把差异全部归因于网络库。

[完整延迟和吞吐量范围](./benchmark/results.md) · [逐轮数据](./benchmark/results.csv) · [版本与复现步骤](./benchmark/README.md)

### 历史对照

- [ddio 并发小包写入优化](./benchmark/ddio-write.md)记录了合并写入前后的单连接表现。
  2,000 并发下，吞吐从 74,915 提高到 419,606 RPC/s，P99 从 30.40 ms 降至 8.07 ms。
- [ddio v0.2.0 跨框架测试](./benchmark/ddio-v0.2.0/results.md)使用 10 个独立客户端。
  [读事件和任务池调优](./benchmark/README.md#ddio-迁移后的调优)后，5,000 并发下的吞吐从 14.4 万增至 40.3 万 RPC/s。
- 恢复内置连接池前的[连接数对照](./benchmark/connections.md)和[单客户端多连接对照](./benchmark/shared-connections.md)
  使用压测适配器构造多条连接。

2023 年的[历史测试](https://github.com/nyan233/littlerpc/blob/0c8d5c48abaf79c2036ebf362a9b795f79402d72/README.md#benchmark)
使用两台 AMD EPYC 7T83 机器。硬件、网络和计时方式均有差别，请使用本次同机复测的 nbio 行作为迁移前的对照。

## 致谢

以下项目为 LittleRpc 的设计提供了参考。

- [rpcx](https://github.com/smallnest/rpcx)
- [grpc-go](https://github.com/grpc/grpc-go)
- [net/rpc](https://github.com/golang/go/tree/master/src/net/rpc)

## 许可证

[MIT](./LICENSE)
