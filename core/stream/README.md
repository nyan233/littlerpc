# LittleRPC 流式调用

一个 Watch 占用一个逻辑调用 ID。多个 Watch、上传、双向流和普通 RPC 可以共用一条连接。连接池只在开流时选一次节点，活跃流阻止空闲回收。

## 运行 Watch

在仓库根目录开两个终端，分别执行 `go -C example run ./watch -serve` 和 `go -C example run ./watch`。服务端每秒更新一次值，客户端先 List，再 Watch。运行 `go -C example test ./watch -run TestWatchRecovery -v` 可以复现断线补读和游标过期。

[示例](../../example/watch/registry.go)保留最近 32 个版本。读取历史和取得下一次更新的通知通道在同一把锁内完成，向网络发送时已释放锁。断线后[客户端](../../example/watch/main.go)拿最后处理完的版本重新订阅。历史不足时，业务返回错误码 410，客户端重新取快照。这个示例只在进程内保存版本，生产中需要持久化变更日志与版本，或用日志代际标识识别重启。业务落库应和消费游标一起提交。

## 接口

[registry.proto](../../cmd/protoc-gen-go-lrpc/test/registry.proto) 包含四种调用。所有方法首参都是 `*rpcctx.Context`，其中 `rpcctx` 是 `core/common/context` 的导入别名。下表省略客户端的可选 `...client.CallOption`。

| Protobuf | 服务端其余参数与返回值 | 客户端用法 |
| --- | --- | --- |
| `List(A) returns (B)` | `(*A) (*B, error)` | `List(ctx, req)` |
| `Watch(A) returns (stream B)` | `(*stream.Sender[B], *A) error` | `Watch(ctx, req)` 后反复 `Recv()` |
| `Publish(stream A) returns (B)` | `(*stream.Receiver[A]) (*B, error)` | `Publish(ctx)` 后零次或多次 `Send(*A)`，最后 `CloseAndRecv()` |
| `Subscribe(stream A) returns (stream B)` | `(*stream.BidiServer[A, B]) error` | `Subscribe(ctx)` 后独立收发，`CloseSend()` 后继续收 |

[protoc-gen-go-lrpc](../../cmd/protoc-gen-go-lrpc) 读取标准方法描述符的两个流标记。消息使用 protoc-gen-go 的类型。双方可在启动前注册 [Protobuf Codec](../../example/codec/protobuf/codec.go)，客户端指定 `client.WithCodec("protobuf")`。默认 Codec 是 JSON。原生传输使用 LittleRPC 帧，无法与 gRPC HTTP/2 端点直接互通。

手写客户端和生成代理共用 `OpenStream`。每次调用使用一个新端点。服务端第二个参数由框架注入。

```go
func consume(ctx *rpcctx.Context, c *client.Client, after uint64) error {
    rx := new(stream.Receiver[Change])
    err := c.OpenStream("Registry.Watch", nil, ctx, &WatchRequest{AfterRevision: after}, rx)
    if err != nil {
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
        fmt.Println(change.Revision, change.Value)
    }
}
```

- `OpenStream` 在鉴权、参数检查及 ACCEPT 完成后返回。需要知道业务订阅何时生效时，由处理函数发送带水位的第一条消息。
- 一个 goroutine 发送，同时另一个 goroutine 接收。每个方向内串行调用。支持并发 `Close`。双向大批量收发应并行进行，避免两边都在等发送额度。
- 服务端读到 `io.EOF` 表示客户端发送完毕，仍可继续响应。客户端收到成功终态后先读完已排队的响应，再得到 `io.EOF`。上传可能被服务端提前完成，随后仍可通过 `CloseAndRecv` 取回唯一结果。
- 业务错误沿用 LittleRPC 的 `code/message/bin`。本地取消或超时返回对应上下文错误。意外断线返回可由 `errors.Is(err, stream.ErrConnection)` 识别的错误，框架不会重试或重放。
- 消费方应读完或调用 `Close()`。服务端长时间等待业务事件时也要监听 `ctx.Done()`。流式方法在独立 goroutine 中运行，不参与普通 RPC 的同步执行、参数池和 Hijack。
- Go 服务可用 [pxtor](../../cmd/pxtor) 生成代理。示例命令为 `go run ./cmd/pxtor --dir=./example/watch --receive=main.Registry --out=registry_proxy.go`。

## 连接与线协议 v2

客户端的 `connSource` 和服务端的 `connSourceDesc` 各自托管一个 `stream.Session`，实现 `stream.Transport`，负责发送和归还消息。连接收到完整的 Message 后，先处理连接级错误，再用 `stream.IsFrame(msg_type)` 把流帧交给 Session。连接关闭时调用 `Session.Close`，唤醒等待中的收发。读回调只校验、入队和唤醒，业务方法、等待额度与写控制帧都在读回调外执行。

| 标识 | 谁分配 | 作用范围 |
| --- | --- | --- |
| `payload[0]` 中的 `StreamId` | 客户端 Session 从 1 递增 | 每条连接独立。一次流式调用从 OPEN 到 END 或 RESET，两个方向共用同一个值 |
| Message 的 `MsgId` | 发送方连接对象 | 每条流消息重新分配，包括控制帧。客户端使用低 63 位，服务端设置最高位，并保留全 1 的连接错误哨兵 |
| `mux.Block.StreamId` | Mux 封包层 | 仅用于底层分片与组装。一个 Message 的所有分片共用这个 Message 的 `MsgId` |

Session 只用 `payload[0]` 查找流。这个参数固定为 8 字节、大端序的 `uint64`，不经过业务 Codec。带参数的消息使用 `(StreamId, arg)`，`payload[1]` 可以是零字节，例如空 Protobuf 消息。无参数时只有 `(StreamId)`。收发插件和业务处理函数只看到业务参数。

| msg_type | 帧 | `payload[1]` | 含义 |
| --- | --- | --- | --- |
| 0x40 | OPEN | 仅服务端流带请求 | 方法名、Codec、流模式、接收额度及业务头 |
| 0x41 | ACCEPT | 无 | 回显模式及 Codec，给出反向接收额度 |
| 0x42 | DATA | 编码后的业务消息 | 一次 Send 对应一条消息 |
| 0x43 | WINDOW | 两个大端 uint32 | 依次归还条数和字节额度 |
| 0x44 | HALF_CLOSE | 无 | 客户端停止发送请求，保留反向响应 |
| 0x4e | END | 仅成功的客户端流带结果 | 服务端通过元数据返回终态 |
| 0x4f | RESET | 无 | 取消或协议错误，立即终止，无确认帧 |

- 0x45 至 0x4d 保留。握手元数据 `stream-version` 固定为 2，`stream-mode` 的低两位分别表示请求流和响应流。`stream-count` 和 `stream-bytes` 为接收窗口的十进制数，未使用的方向填 0。此分支早期的 v1 流协议与 v2 不兼容，流调用双方需一起更新。只支持普通 RPC 的旧服务端用 Return 拒绝 OPEN 时，客户端按 OPEN 的 `MsgId` 匹配这条普通响应，握手结束即移除匹配记录。
- 原生 LRPC Mux 和 NoMux 均支持，使用 text Packer。可通过 `client.WithMuxWriter()` 或 `client.WithNoMuxWriter()` 设置默认封包，单次调用可用 `client.WithCallLRPCMuxWriter()` 或 `client.WithCallLRPCNoMuxWriter()` 覆盖。同一连接可以混用，服务端沿用对应 OPEN 的封包方式。
- Mux 以完整的 1,400 字节以内的块为单位批量写入。未排队时每批最多 23 块，排队后每批最多 8 块。连接上的短消息和大消息分别按到达顺序排队，两边都有等待者时交替写。大消息每写完一批就重新排队。调试和完成回调仍逐块执行，NoMux 消息必须一次写完。调度只影响尚未提交给传输层的数据，见[多流混跑实测](../../benchmark/mux-fairness.md)。
- 每个方向最多同时在途 16 条或 64 KiB。任一消费累计达到半窗口就归还额度。额度按完整的内层 DATA Message 计算，外层 Mux 分片不占用额度。DATA 上限 32 KiB，扣除 17 字节消息头、两个 4 字节参数长度和 8 字节流 ID，编码后业务参数最多 32,735 字节。更大的业务事件需要拆批。OPEN 和 END 最大 64 KiB，ACCEPT 和 RESET 最大 4 KiB。
- 每连接最多 64 个流端点，进程最多 4096 个。服务端被取消的处理函数在实际退出后释放名额。握手等待最长 10 秒，连续等待额度最长 30 秒。安静的 Watch 不受额度超时影响。流错误码 1090 至 1093 分别对应 `ErrLimit`、`ErrStalled`、`ErrTooLarge`、`ErrProtocol`。
- 每流独立窗口可隔离停止 Recv 的消费者。同连接仍共享网络、写缓冲和 CPU。高流量订阅可单独使用客户端，参考[实测结果](../../benchmark/stream.md)。
- 心跳默认关闭。原生连接使用 `client.WithKeepAlive(10*time.Second)` 每 5 秒发送一次 Ping，等不到匹配 Pong 时在超时检查中关闭该连接。服务端可用 `server.WithKeepAlive(true, 30*time.Second)`，应给心跳留足调度和网络余量。
