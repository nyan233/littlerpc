# Pxtor

`pxtor` 为 RPC 服务生成基于 `Request2` 的同步代理。服务方法使用指针接收器，
第一个参数是 LittleRpc 的 `*context.Context`，最后一个返回值是 `error`。
参数需要有名字，未使用的上下文可以命名为 `_`。

在仓库根目录执行下面的命令，可以为 [FileServer](../../example/proxy/main.go)
重新生成 [FileServer_proxy.go](../../example/proxy/FileServer_proxy.go)。

```sh
go run ./cmd/pxtor --dir ./example/proxy --receive main.FileServer
```

`--receive` 使用 `包名.接收器类型名` 的形式。服务端用自定义名称注册时，
用 `--source` 指定同一个名称。同一包中有多个代理时，给每条生成命令加上
`--gen_id`，避免内部接口重名。

```sh
go run ./cmd/pxtor --dir ./example/multi_instance --receive main.HelloServer1 --gen_id
go run ./cmd/pxtor --dir ./example/multi_instance --receive main.HelloServer2 --gen_id
```

将 `*client.Client` 传给生成的构造函数即可调用服务。下面的 `context` 来自
`github.com/nyan233/littlerpc/core/common/context`。

```go
proxy := NewFileServer(c)
data, ok, err := proxy.GetFile(context.Background(), "main.go")
```
