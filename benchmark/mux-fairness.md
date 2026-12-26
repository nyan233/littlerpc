# Mux 批量写入与多流公平性

[原始数据](./mux-fairness.csv) · [混合流量用例](../test/mux_fair_test.go) · [连接写入队列](../core/common/msgwriter/write_queue.go) · [批量写入](../core/common/msgwriter/writer_mux.go)

30,000 B 的 Mux Watch 吞吐从 45.66 增至 144.69 MB/s，每条分配从 197,173 B 降至 71,482 B。四个 Watch 的推送速率都限制为 400 条/秒时，128 B 双向 Echo 的 P99 从 3.323 ms 降至 1.003 ms。放开推送速率后，四个 Watch 合计每秒多交付了约 64% 的事件，同连接小消息的 P99 上升。对尾延迟敏感的场景仍建议限制生产速率或拆分连接。

## 一条连接如何分配写入机会

- 线上每个 Mux Block 仍为 15 B 头部和不超过 1,385 B 的内容。30,000 B 的 ASCII 字符串经 JSON 编码，加上内层 DATA 消息和参数布局后是 30,035 B，封装成 22 块，共 30,365 B。底层无竞争时一次 Write 可提交全部 22 块。
- 每个客户端和服务端连接分别持有一个零值可用的 `msgwriter.WriteQueue`。不同连接互相独立，单次调用覆盖 Writer 时仍共用同一队列。直接使用底层 `msgwriter.Argument` 时可提供同一连接的 `Queue`。未提供队列时仅限制单次批量写入大小。
- 未排队时一次最多写 23 块（32,200 B），经过排队时一次最多写 8 块（11,200 B）。一块能容纳的消息归入短队列，其余归入大消息队列。两队各自先进先出，同时有等待者时交替放行。一次只写一个批次，未完成的消息重新排到队尾。连续短消息也要给大消息让出写入机会。调度器只识别发送大小，不解析流 ID。
- 混用时 NoMux 按整条消息参与调度，无法拆成多次 Write。只用 NoMux 的连接直接走原传输路径。开启逐块调试或完成回调时保留单块写入，回调在归还写入机会后执行。
- 每次 Write 已经交给传输层的内容不会被抢占。队列控制提交顺序，无法为 TCP 缓冲、对端业务处理或 Go 调度提供端到端时延上限。

[序列化](../core/protocol/message/mux/serialization.go) 使用局部游标保留池化缓冲的起点，按实际编码长度一次预留出块头。普通写入省去迭代器。[读解析](../core/common/msgparser/lrpc_msgparser.go) 在 Mux 输入确实读满后按倍数增大读缓冲，客户端从 4 KiB 起步，主动扩容到 32 KiB 为止。已有的更大配置和 NoMux 大包处理保留。每个连接复用读回调，默认分配器最多保留一个容量不超过 256 的消息列表，归还时清理其中的消息引用。

## 单流和普通调用

每轮 4,096 次。Watch 和 Publish 的单位是一个事件，双向与普通 Echo 的单位是一次请求及其回复。下表按改前 → 改后排列。B/次包含同一进程的发送与接收。

| 场景 | μs/次 | MB/s | B/次 | 分配/次 |
| --- | ---: | ---: | ---: | ---: |
| Watch 30,000 B · Mux | 657.00 → 207.34 | 45.66 → 144.69 | 197,173 → 71,482 | 97 → 10 |
| Watch 30,000 B · NoMux | 217.40 → 227.74 | 138.00 → 131.73 | 69,994 → 69,935 | 14 → 9 |
| Watch 128 B · Mux | 16.44 → 16.29 | 7.78 → 7.86 | 840 → 496 | 11 → 5 |
| Watch 128 B · NoMux | 17.18 → 16.94 | 7.45 → 7.55 | 552 → 484 | 8 → 5 |
| Publish 128 B · Mux | 19.22 → 16.38 | 6.66 → 7.81 | 792 → 494 | 10 → 5 |
| 双向 Echo 128 B · Mux | 62.91 → 54.42 | — | 1,847 → 1,036 | 26 → 13 |
| 普通 Echo 128 B · NoMux | 63.69 → 55.75 | — | 2,541 → 2,350 | 50 → 42 |

30,000 B NoMux 的吞吐中位数下降 4.5%，改前五轮为 127.91–163.40 MB/s，改后为 120.01–175.04 MB/s。单轮结果存在较大波动。

额外用 `-benchtime 4096x -memprofile=watch.mem -memprofilerate=1` 复测 `BenchmarkStreamMuxWatch30K`。pprof 的 `alloc_space` 中，发送端 Mux 编码路径累计分配从 416.19 MB 降至 5.67 MB，接收端 `handleMuxBlock` 从 96.54 MB 降至 6.67 MB。改后 JSON 编码和字符串解码两处的直接分配合占 91.89%。该组启用了全量分配采样，未计入性能表。

## 大小消息共用连接

每个 Watch 持续推送 30,000 B 事件，各有一个消费者。小消息是串行的 128 B Echo，每次发出请求并等到完整响应，以 QueryPerformanceCounter 计时。满速场景每轮测 1,536 次 Echo，定速场景每轮测 16,384 次。定速场景按实际经过时间计算应发送数量，约每 10 ms 集中发送一次，适合观察突发流量对小消息的影响。

| 大流与小消息 | Watch 合计条/秒 | Echo P50 ms | P99 ms | 五轮最慢一次 ms | 最慢 Watch / 平均进度 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 四流定速 + 双向 Echo | 1,597 → 1,595 | 0.048 → 0.041 | 3.323 → 1.003 | 100.893 → 110.113 | 100.00% → 100.00% |
| 单流满速 + 双向 Echo | 1,650 → 4,578 | 0.341 → 0.180 | 9.348 → 1.323 | 88.459 → 50.445 | — |
| 四流满速 + 双向 Echo | 3,635 → 5,947 | 1.269 → 0.636 | 9.132 → 11.092 | 46.059 → 37.526 | 99.29% → 99.52% |
| 四流满速 + NoMux 普通 Echo | 3,467 → 6,010 | 1.348 → 0.631 | 6.918 → 11.100 | 43.431 → 76.692 | 99.30% → 99.64% |

表中数据为改前 → 改后。最慢一次取全部样本的最大值，其余列取五轮中位数。进度指同一测量窗口中最慢 Watch 交付的条数除以所有 Watch 的平均交付条数。这个比值接近 1 说明各大流进度接近，短消息的等待则要看 Echo 延迟。混跑期间的 B/次和分配/次含后台 Watch，详见 CSV。

改后四流满速时，双向小消息 P50 降低约 50%，P99 从 9.13 增至 11.09 ms。NoMux 普通调用的 P99 从 6.92 增至 11.10 ms。满速场景前后的背景流量不同，定速组可用于对照。即使定速组也出现过较长的个别停顿，不能将平均公平性当成实时保证。

## 排队后的批次大小

固定未排队时的 23 块上限，通过 Go overlay 仅改变 `contendedBlocks`，各跑 8 轮，每轮 1,024 次 Echo。前四轮轮换顺序，后四轮反向轮换。每个用例在一条连接上同时运行四个大 Watch 和一种小消息。表中为八轮中位数。

| 排队后每批最多块数 | 双向 Echo P99 ms | 大流合计条/秒 | NoMux 普通 Echo P99 ms | 大流合计条/秒 |
| ---: | ---: | ---: | ---: | ---: |
| 4 | 9.575 | 5,316.5 | 5.155 | 6,559.5 |
| 8 | 6.446 | 7,208.5 | 2.727 | 7,968.5 |
| 16 | 7.207 | 6,939 | 3.045 | 7,911 |
| 23 | 11.611 | 6,020 | 9.869 | 6,489 |

本机 8 块在两种混跑下的 P99 最低，后台交付量也最高。不同主机负载、网络和任务调度会影响具体数值，批次试验与版本对照分别统计。

## 复测条件

Windows/amd64，Intel Core i7-14700KF，Go 1.22.0，进程亲和性 `0x55`，`GOMAXPROCS=4`，ddio v0.2.1，TCP 回环，JSON，text Packer，未开启竞态检查、调试回调或心跳。改前是 `98c5c78` 加同一份混跑测试，改后运行代码为 `9aa63f9`，测试见 `b2e468f`。版本对照各跑 5 轮，每轮交换先后顺序。独立定速组使用相同设置。原始记录包含 100 条基础和满速样本、10 条定速样本、64 条批次试验样本。

在各版本的独立目录中执行以下命令。复测改前版本时先从新版本复制 `test/mux_fair_test.go`。Windows 上可以在单独的 PowerShell 进程设置 `(Get-Process -Id $PID).ProcessorAffinity = [IntPtr]0x55`。每轮分别运行两个版本，第二轮交换顺序。

```sh
go test ./test -run '^$' -bench '^Benchmark(StreamMuxWatch30K|StreamWatch30K|StreamMuxWatch|StreamWatch|StreamMuxPublish|StreamMuxBidiEcho|UnaryEcho)$' -cpu 4 -benchtime 4096x -benchmem
go test ./test -run '^$' -bench '^BenchmarkMuxMixed$/^(OneWatch|FourWatches|FourWatchesNoMuxRPC)$' -cpu 4 -benchtime 1536x -benchmem
go test ./test -run '^$' -bench '^BenchmarkMuxMixed$/^PacedWatches$' -cpu 4 -benchtime 16384x -benchmem
go test -race ./core/common/msgwriter ./test -run '^TestMux(FairTurns|BatchFailureReleasesTurn|CallbacksObserveIndividualBlocks|ConcurrentStreams)$' -count 10
```
