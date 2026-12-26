# RPC 框架对比测试

[流式调用基准](./stream.md)涵盖 Watch、上传、双向 Echo，以及同一连接中普通 RPC 的 P99 和分配。

[内置连接池压测](./pool.md) · [对比图](./comparison.svg) · [完整结果](./results.md) · [逐轮数据](./results.csv) · [优化前的逐轮数据](./before-optimization.csv) · [连接数对照](./connections.md)

本次测试使用 [rpcx-benchmark 的固定版本](https://github.com/rpcxio/rpcx-benchmark/tree/121eb691f5bb4dbee1631ca966d0ed72926c34d2)
中的 Protobuf 消息、参数生成函数和五个对比框架的服务端。所有客户端通过同一套[计时和校验代码](./testdata/client.go)
发起请求。对比框架沿用当年测试工程锁定的版本，结果仅代表下表中的配置。

## 测试环境

2026-12-24 在 Intel Core i7-14700KF 上运行。WSL2 提供 16 个逻辑 CPU 和约 15.5 GiB 内存。
客户端与服务端是同一 Linux 容器中的独立进程，使用 Go 1.24.6、linux/amd64 和 TCP 回环地址
`127.0.0.1:8972`。服务端绑定 CPU 0–7，客户端绑定 CPU 8–15，两端均设置 `GOMAXPROCS=8`。

| 配置 | 版本和运行方式 |
| --- | --- |
| LittleRpc · ddio | [ddio v0.2.1](./ddio-write.md)，默认 `ddio_tcp`、`OnRead` 和服务端任务池。一个客户端使用 `WithMuxConnectionNumber(10)` |
| LittleRpc · nbio | [迁移前的 b4ab6ab](https://github.com/nyan233/littlerpc/commit/b4ab6abb0cefb50ada0aa842206d14f75194b81a)，nbio v1.7.2，默认 `nbio_tcp`、`OnMessage` 和服务端任务池 |
| arpc | v1.1.9，启用对象池，同步执行处理函数 |
| gRPC | grpc-go v1.39.0，使用一元调用 |
| Kitex | v0.0.3，使用内置多路复用连接池 |
| net/rpc | Go 1.24.6 标准库，使用 mars9/codec 的 Protobuf 编解码器 |
| rpcx | v1.6.6-0.20210802133958-9255e02aaa3f，Protobuf，调用失败直接返回 |

另外复测了旧图中的三种服务端调度配置。LittleRpc 的 `sync` 在读事件中执行方法，`async`
通过 `UseRawGoroutine` 为调用创建 goroutine，两者都使用 ddio 并开启旧测试的 `CompleteReUsage`。
arpc 的 `async` 对应上游服务端的 `-a`。三组客户端仍然逐次等待响应。

## ddio 迁移后的调优

[优化前](./before-optimization.csv)和[优化后](./ddio-v0.2.0/results.csv)都使用 ddio v0.2.0、同一套压测代码和相同的 CPU 分配。
这两组[历史测试](./ddio-v0.2.0/results.md)都用 10 个独立客户端。比较默认任务池时，取两份文件中 `case=LittleRpc` 的行。
迁移前的对照取优化后文件中的 `LittleRpc-nbio` 行。

为区分读事件与任务池的影响，另用同一客户端做了四组对照。每组预热 1 万次、计时 30 万次，
按随机顺序跑三轮。下表报告各项的中位数，和上面每轮 100 万次的完整测试分开统计。

| 服务端配置 | 2,000 并发 RPC/s | P99（ms） | 5,000 并发 RPC/s | P99（ms） |
| --- | ---: | ---: | ---: | ---: |
| ddio 优化前 | 182,446 | 24.33 | 170,292 | 103.26 |
| 只调整读事件并行度 | 299,370 | 17.62 | 198,811 | 66.74 |
| 只调整任务池扩容 | 182,510 | 23.93 | 240,360 | 54.54 |
| 两项同时调整 | 293,321 | 18.34 | 332,690 | 43.46 |

**2,000 并发时，主要收益来自读事件。** 这台机器上，nbio 服务端原有 2 个轮询协程，ddio 默认使用 8 个。
现在[服务端](../core/server/server.go)将 `GOMAXPROCS` 除以 4 向上取整，本次为 2。
在单独加计时的样本中，每次 `OnRead` 平均解析的请求从 1.98 条增至 5.49 条，
从投递任务到开始执行的平均耗时从 7.73 ms 降至 3.13 ms。同期 nbio 样本为 6.70 条和 1.85 ms。
如果服务端启动时默认或任一已注册方法使用 `SyncCall`，业务会占用读回调，因此保留 ddio 默认并行度。
客户端设置不变，读缓冲仍由 LittleRpc 管理。

**5,000 并发时，队列满后的扩容也会放大延迟。** 本次任务池初始有 64 个工作协程和 2,048 个排队位置。
原来队列一满就扩容，大量协程争用同一连接的写锁。现在[动态任务池](../internal/pool/task_pool.go)
在有工作协程且缓冲队列已满时先等待 100 µs，期间腾出位置就立即投递。超时后若队列仍满，
每批最多增加 32 个协程，同时受排队数和池上限约束。队列未满时直接投递。
单独采样时，按任务完成时统计的平均工作协程数从 2,519 降至 143，平均回包耗时从 7.34 ms 降至 0.27 ms。

还在 5,000 并发下延长了模拟业务耗时，检查积压时能否及时扩容。每轮计时 6 万次，取三轮中位数。
模拟耗时 1 ms 时吞吐从 212,466 增至 308,729 RPC/s，10 ms 时从 180,800 增至 199,761 RPC/s。
这些分项测试和计时样本只用于定位问题，未混入完整测试的 CSV。

## 测量方法

- 每次请求发送 581 字节的 Protobuf 消息。服务端将 `Field1` 改为 `"OK"`，将 `Field2` 改为 `100`，
  调用 `time.Sleep(10 * time.Microsecond)` 后回传消息。实际等待时间受系统调度影响。
- 每组并发分别为 100、500、2,000、5,000 个 goroutine，共享 10 条 TCP 连接。
  每个 goroutine 收到响应后才发下一次请求。ddio 版的三个配置都使用一个客户端的内置连接池。
  主图中的迁移前 nbio 版使用 10 个独立客户端。两版都先通过名称解析选定节点。
  [连接数专项对照](./pool.md)另测了 nbio 用一个客户端、一个引擎的情况。
- 每组启动新的服务端和客户端。先预热 10,000 次，再让所有工作 goroutine 就绪后统一开始计时。
  每轮计时 1,000,000 次，共 3 轮。各组串行运行，按固定随机种子打乱每轮顺序。
- 每组在预热后和计时结束后都检查 TCP 连接数和本地端口集合。这个版本的 rpcx 在并发首次调用时可能多拨号，
  因此在预热前先对每个 `XClient` 串行调用一次。额外的 10 次调用也校验响应，单独排除在计时区间外。
- 每次检查调用错误、返回值 `Field1`、`Field2` 和未修改的 `Field3`。遇到错误即停止，
  不把失败请求计入吞吐量。预热、启动进程和统计排序均在计时区间外。
- 吞吐量为计时调用数除以该轮实际秒数。延迟从客户端选择连接前开始，包含排队、编解码和响应等待。
  每轮将耗时按升序排列，以向上取整的分位序号计算 P50、P99 和 P99.9。
  图表中各项分别取三轮中位数，明细另列吞吐量范围。CSV 中的时间单位为纳秒，`sum_ns` 是单次延迟之和。
- 测试使用固定并发，吞吐量会随响应变慢而下降。不同框架的 P99 对应各自达到的吞吐量。
  两个 LittleRpc 版本也包含事件处理和连接管理上的变化，版本间差距不能单独归因于网络库。

## 复现

在包含上述历史提交的 LittleRpc 仓库根目录运行。需要 Linux、Go、Python 3、Git、tar 和 taskset。
如果相邻目录已有包含指定提交的 `rpcx-benchmark` 仓库，可跳过克隆。测试脚本用 `git archive`
将指定版本导出到临时目录，直接引用本地 LittleRpc 源码构建 ddio 版本。

绘图需要 Matplotlib，建议在 Python 虚拟环境中运行 `python3 -m pip install matplotlib`。
压测和绘图可以在不同机器上执行，绘图无需图形桌面。

```sh
git clone https://github.com/rpcxio/rpcx-benchmark.git ../rpcx-benchmark
out=$(mktemp -d)
python3 benchmark/run.py --upstream ../rpcx-benchmark --out "$out/results.csv"
python3 gen_graph.py "$out/results.csv"
```

快速验证环境时，可为 `benchmark/run.py` 加上 `--rounds 1 --requests 10000`。
已有完整的跨框架测试 CSV 时，只需运行 `python3 gen_graph.py /path/to/results.csv`。
省略路径时，脚本读取仓库中的 [results.csv](./results.csv)。两种方式都会在 CSV 所在目录
生成或覆盖 `comparison.svg` 和 `results.md`。

四张子图依次展示吞吐量、P99 延迟、平均延迟和最大延迟。每个点取该配置在对应并发下的各轮中位数。
并发数和延迟（毫秒）使用对数刻度，吞吐量（RPC/s）使用从零开始的线性刻度。

### 内置连接池

使用 `--pool` 运行[内置连接池压测](./pool.md)。每档连接数均用同一目标地址，检查实际 TCP 连接数量和端口集合。

- `LittleRpc-pool` 只创建一个客户端，通过 `WithMuxConnectionNumber(n)` 配置每个节点的连接数。
  每次调用都走名称解析，由客户端轮询连接。压测程序跳过外部轮询和地址改写。
- `LittleRpc-nbio-shared` 运行迁移前的 b4ab6ab，沿用下文的单客户端拨号适配器。
- `gRPC` 使用 n 个独立的 `ClientConn`，由压测程序轮询。

```sh
out=$(mktemp -d)
python3 benchmark/run.py --upstream ../rpcx-benchmark --out "$out/pool.csv" \
  --pool --connections 1 2 4 8 10 16 32 --requests 200000 --rounds 3
python3 benchmark/run.py --upstream ../rpcx-benchmark --out "$out/pool-long.csv" \
  --pool --connections 1 2 4 8 10 16 32 --concurrency 2000 --requests 1000000 --rounds 3
```

### 单独测试连接数

在相同的 Linux 环境中执行下列命令可复现[连接数对照](./connections.md)。每组固定总并发和请求量，
所有工作协程轮询同一组连接。每次预热结束和计时结束后，客户端会从 `/proc/net/tcp` 核对到
`127.0.0.1:8972` 的已建立连接。若数量不符或两次的本地端口集合不同，本组测试失败。

```sh
out=$(mktemp -d)
python3 benchmark/run.py --upstream ../rpcx-benchmark --out "$out/connections.csv" \
  --connections 1 2 4 8 10 16 32 --requests 200000 --rounds 3
```

只传 `--connections` 时保留下列四种历史配置。输出的 [connections.csv](./connections.csv) 多一列 `connections`，
与固定 10 条连接的主表分开统计。通过 `--pool` 切换到内置连接池对照。

| CSV 配置名 | 连接如何建立 |
| --- | --- |
| `LittleRpc-shared` | 一个客户端共享一个 ddio 引擎，使用[压测专用适配器](./testdata/littlerpc.go)给每条连接分配不同的缓存键，在拨号时统一指向同一服务端地址。调用走 `WithAddr` 直接选键，跳过名称解析。 |
| `LittleRpc` | 每条连接使用独立的客户端和 ddio 引擎，沿用主表的名称解析路径。 |
| `LittleRpc-nbio` | 迁移前的 nbio 版，每条连接使用独立的客户端。 |
| `gRPC` | 每条连接使用独立的 gRPC `ClientConn`。 |

### 对比单客户端下的 nbio 和 ddio

[共享连接的对照结果](./shared-connections.md)单独比较一个客户端、一个网络引擎连接同一服务端的表现。
`--shared-only` 分别构建迁移前的 `LittleRpc-nbio-shared` 和当前的 `LittleRpc-shared`。
两边使用相同的拨号适配器和 `WithAddr` 轮询逻辑，保留各版本自己的 TCP 传输、读回调和任务池。
下面两条命令依次运行四档并发的对照和 2,000 并发的长测。

```sh
out=$(mktemp -d)
python3 benchmark/run.py --upstream ../rpcx-benchmark --out "$out/shared-connections.csv" \
  --shared-only --connections 1 2 4 8 10 16 32 64 128 --requests 200000 --rounds 3
python3 benchmark/run.py --upstream ../rpcx-benchmark --out "$out/shared-connections-long.csv" \
  --shared-only --connections 8 32 64 128 --concurrency 2000 --requests 1000000 --rounds 3
```

如果仓库中还包含 [2023 年的 0c8d5c4](https://github.com/nyan233/littlerpc/commit/0c8d5c48abaf79c2036ebf362a9b795f79402d72)，
可另测当时的原生连接池。该版本使用 nbio v1.3.0。
[客户端](./testdata/nbio2023.go)调用 `WithMuxConnectionNumber` 创建连接，由旧版负载均衡器选连接。
旧解码器在首参为 `context.Context` 时会给指针请求传入空指针，因此
[压测服务](./testdata/nbio2023_server.go)按值接收同一份 Protobuf 请求。
保留该历史版本的客户端和服务端源码，独立记录结果。

```sh
python3 benchmark/run.py --upstream ../rpcx-benchmark --out "$out/nbio-2023.csv" \
  --nbio-2023 --connections 1 2 4 8 10 16 32 64 128 --requests 200000 --rounds 3
```

### 对比本地 ddio 和发布版

在 `--shared-only` 下加 `--ddio-source ../ddio`，脚本会多构建一对 `LittleRpc-ddio-local` 客户端和服务端。
只有这对进程的临时模块使用本地 ddio，另外两组仍使用 LittleRpc 根模块指定的 ddio 和迁移前的 nbio。
同一轮会随机交错运行三组。见[单连接并发写入优化的结果和分析](./ddio-write.md)。

当前根模块已升级到 ddio v0.2.1。下面从相邻的 ddio 仓库导出 v0.2.0 进行对照。
新生成的 CSV 中，`LittleRpc-shared` 是 v0.2.1，`LittleRpc-ddio-local` 是 v0.2.0。
发布前保存的两份 CSV 中这两个名称对应的版本恰好相反。

```sh
out=$(mktemp -d)
mkdir "$out/ddio-0.2.0"
git -C ../ddio archive v0.2.0 | tar -x -C "$out/ddio-0.2.0"
python3 benchmark/run.py --upstream ../rpcx-benchmark --out "$out/ddio-write-long.csv" \
  --shared-only --ddio-source "$out/ddio-0.2.0" --concurrency 2000 --connections 1 --requests 1000000 --rounds 3
python3 benchmark/run.py --upstream ../rpcx-benchmark --out "$out/ddio-write.csv" \
  --shared-only --ddio-source "$out/ddio-0.2.0" --connections 1 2 4 8 32 --requests 200000 --rounds 3
```
