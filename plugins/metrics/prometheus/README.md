# Prometheus 服务端插件

用 `Listen` 启动指标服务，将返回的插件注册到 LittleRpc 服务端。

```go
import (
    "github.com/nyan233/littlerpc/core/server"
    metrics "github.com/nyan233/littlerpc/plugins/metrics/prometheus"
)

func serve() error {
    exp, err := metrics.Listen("127.0.0.1:9091")
    if err != nil {
        return err
    }
    defer exp.Close()
    s := server.New(server.WithAddressServer("127.0.0.1:9090"), server.WithPlugin(exp))
    // 在这里用 s.RegisterClass 注册业务服务。
    return s.Service()
}
```

从 `http://127.0.0.1:9091/metrics` 抓取指标。每个插件实例使用独立的注册表。
使用端口 `0` 时，`exp.Addr()` 返回实际监听地址。原有的 `NewServer(addr)` 入口仍可用，
监听失败时会触发 panic。

两个指标均带有 `addr`、`service` 和 `type` 标签。`addr` 是接收 RPC 请求的本地地址，
`service` 是调用的服务方法名。

| 指标 | `type` | 含义 |
| --- | --- | --- |
| `counter` | `call_all` | 收到的调用次数 |
| `counter` | `call_complete` | 成功发送正常结果的次数 |
| `counter` | `call_failed` | 插件回调报告的失败及业务错误响应次数 |
| `traffic` | `recv`、`send` | 收到的请求和发出的响应的消息字节数 |

心跳和取消通知不计入 RPC 调用次数。服务端直接处理、未经过插件回调的错误不会出现在失败计数中。
