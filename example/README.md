# LittleRpc 示例

进入 `example` 目录后运行下面任一命令。每个程序都在本机启动服务端和客户端，
使用默认的 `ddio_tcp` 完成调用后退出。请使用 Go 1.19 或更高版本。

| 命令 | 演示内容 | 本机端口 |
| --- | --- | --- |
| `go run ./quick_start` | 用 `Request2` 接收指定类型的返回值 | 1234 |
| `go run ./hello_world` | 用 `RawCall` 透传两个 JSON 参数并读取响应字节，保留 `int64` 精度 | 1235 |
| `go run ./codec/protobuf` | 注册 Protobuf 编解码器，单次调用切换为 JSON | 1236 |
| `go run ./multi_instance` | 同一个客户端调用两个服务实例 | 1237 |
| `go run ./proxy` | 用生成的代理传输文件并核对内容 | 1238 |
| `go run ./balance` | 随机、哈希、一致性哈希和按请求轮询 | 1239–1241 |

客户端通过 `client.WithNsStorage(ns.NewFixedStorage(addresses))` 设置地址。
多地址场景可设置 `WithNsSchemeRandom`、`WithNsSchemeHash` 或
`WithNsSchemeConsistentHash`。轮询示例使用 `client.WithAddr` 逐次指定目标节点。

修改服务签名后，从仓库根目录运行 [pxtor](../cmd/pxtor/Readme.md) 重新生成对应的代理文件。
