# 性能与开销

本文记录中继热路径上已做的优化、实测数据，以及面板侧仍需在 PostgreSQL 环境验证的项。

## 空闲连接不再被周期性唤醒

`nekopass-agent` 早先为每条转发流订阅一个「快/慢」双通道 ticker：快通道每隔一秒唤醒所有近期有流量的连接，
慢通道每隔数秒唤醒其余连接，每次唤醒都要拿账号锁判断授权。出口节点上千条连接同时空闲时，这部分 CPU
开销与连接数成正比，且与实际转发的字节数无关。

现在中继只在三种真实事件上重新授权：

- 面板下发新 revision（`relayTicker.wake` 广播）；
- 账号或规则到期时刻（`relayCheckAt` 取账号到期与闲时超时中更早的一个，用绝对时间 timer 布防）；
- 闲时超时到期。

三者都不发生时，一条空闲流的 goroutine 只阻塞在 `select` 上，没有 timer、没有唤醒、没有锁。

到期时刻按整秒截断，而挂钟缓存可能滞后最多一个刷新周期，因此 `relayWait` 对「已到期但尚未被观察到」的
情况设有 200 ms 的下限重查，避免定时器提前触发后连接永不复查（回归测试：
`TestPlainTunnelRevokesExistingConnections/offline_expiry`）。

## 授权判定的无锁快路径

`Account` 把「是否可服务」发布为三个 atomic 值（ready / expires / quotaBlocked），`billingAllowed`
先读快照，只有快照无法回答时才回落到 `mu`。繁忙出口上每个流都会周期性询问这个问题，原先它们排在真正在
搬运字节的流的配额记账之后。

## 描述符预算

`deploy/nekopass-agent.service` 与 `scripts/install-agent.sh` 生成的单元都提高到 `LimitNOFILE=1048576`
（原 65536，约三万连接即耗尽）。splice 管道池相应从 1024 提升到 8192 对（16384 个描述符），池空时仍回落到
`io.CopyBuffer`。

## 实测

出口节点（157.20.135.7，Ubuntu 22.04 / 5.15，约 1.27 万条 established 连接）。该机流量随时间变化很大，
单次采样有 ±10 个百分点的波动，因此下面同时给出瞬时值与整段时间的累计值：

| 指标 | 改造前 | 改造后 |
| --- | --- | --- |
| 进程 CPU（10 s 采样） | 28.5% | 15.0% / 18.1% / 16.1% |
| 进程 CPU（60 s 累计） | — | 20.6% |
| 进程 CPU（601 s 累计，systemd `CPUUsageNSec`） | — | 25.9%（155.8 s CPU） |
| 进程 CPU（30 s 累计，1.15 万连接、load 3.5） | — | 28.0% |
| 旧版本整个运行期平均（systemd 记账：1h6min CPU / 5580 s） | 71% | — |
| 常驻内存 | 94 MB（历史峰值 249 MB） | 33–76 MB |
| 线程 | 29 | 17–21 |

CPU 主要由这些连接上实际流动的字节决定，同等负载下单次采样可落在 15% 到 38% 之间，
所以单看一个百分数无法说明改进幅度。改进的是**与流量无关的那部分**：改造前每条连接每秒
被唤醒一次并取一次账号锁，改造后为零，这一点由下面的基准直接证明。
吞吐未做新旧版本 A/B（需要中断在线连接两次），但字节通路本身没有改动：splice 管道池扩大、
`io.CopyBuffer` 回落保留，转发路径的语义与之前一致。

本地基准（`internal/agent`）：

```
go test ./internal/agent -run '^$' -bench BenchmarkIdleRelayCPU -benchtime 1x
idle relays=5000 cpu=0.000s over 2.00s (0.000 us per connection per second, goroutines=25007)
```

即 5000 条已建立的空闲中继，2 秒内进程 CPU 增量低于 0.5 ms。

## 线上 CPU profile

在一万两千条连接的出口上抓 30 秒（`-debug-listen 127.0.0.1:6061`，`go tool pprof -top`）：

| 位置 | 占样本 |
| --- | --- |
| `internal/runtime/syscall.Syscall6`（read/sendmsg/sendmmsg） | 35.2% |
| `runtime.nanotime` / `findRunnable`（调度与计时器） | 9.3% / 34% 累计 |
| `framedBatchWriter.write`（UDP-over-TCP 批量发送） | 14.1% 累计 |
| `relayDatagrams` 的两个拷贝循环 | 52.7% 累计 |

结论：周期性唤醒去掉之后，剩余 CPU 基本是真正的收发系统调用与调度开销，属转发本身，
没有可低风险削减的大头。`RawControl` 的 17.9% 累计里 96% 是它包住的 sendmmsg 本身，
缓存 fd 只能省 0.6%，不值得为热路径增加状态。

`relayDatagrams` 的每秒 ticker 保留：它同时承担「静默期间授权到期」的检查，而这类到期
没有 revision 广播可依赖（回归测试 `TestPlainTunnelUDPRevokesAssociations/offline_expiry`）。
TCP 侧不同，那边有绝对到期时刻可用（`relayCheckAt`），所以能完全事件驱动。

## 宿主时钟源：比代码更重要的变量

出口机的时钟源会被内核看门狗降级。dmesg 显示：

```
[    2.200580] clocksource: Switched to clocksource tsc
[11843.266856] tsc: Marking TSC unstable due to clocksource watchdog
[11843.268064] clocksource: Switched to clocksource acpi_pm
```

运行约 3.3 小时后 `tsc` 因 skew 被判不稳定，切到 `acpi_pm`。实测 `clock_gettime` 在这台机器上
从约 20 ns 变成 **12 300 ns**，慢 600 倍。后果是连锁的：

| 现象 | 实测 |
| --- | --- |
| CPU profile 中 `runtime.nanotime` | 21.4%，调用者全是 `timers.check` 与 `findRunnable` |
| `strace -c` 中 `clock_gettime` | 2 804 次/秒，每次约 57 µs |
| UDP 接收缓冲溢出（`UdpRcvbufErrors`） | 持续 **15 包/秒**；socket 缓冲已 8 MB，`rmem_max` 64 MB |
| 同机 TCP splice 转发吞吐 | 仅 150–360 MB/s（同代码在 Windows 上 1 434–4 582 MB/s） |

也就是说：丢包与吞吐低不是转发算法的问题，而是**每包处理都夹着一次 hypervisor trap**。
「缓冲不够」是错误方向——缓冲已是 8 MB、内核上限 64 MB，真正原因是读取速度跟不上。

处理方式（已写入 GRUB，重启后生效）：

```
GRUB_CMDLINE_LINUX=" clocksource=tsc tsc=reliable"
```

`tsc=reliable` 让内核跳过看门狗，避免再次被降级。原配置备份在 `/root/grub.before-tsc`。
这台虚拟机没有 `nonstop_tsc` 标记，代价是接受多核 TSC 可能有微小偏移；本机为 KVM 且带
`constant_tsc`，实践中可用。

代码侧的补充（已落地）：无批量写路径的 UDP 写截止时间，从「每包一次 `time.Now()` 加两次
死线系统调用」改为「按共享毫秒时钟每 5 秒续一次」（`deadlineDatagramWriter`），
省掉每包的时钟读取与两次 `epoll_ctl`。

## 面板侧

已复核、无需改动的部分：

- 节点状态页的库存是**一条** SQL（`nodeStatusQuery`），逐服务器数据由 `to_jsonb` 展开，没有 N+1；
- 状态 WebSocket 按页面请求的节奏推送，`pull` 与定时推送在 `statusPullInterval` 内合并为一次回答；
- 最新探测样本在 `liveSamples` 中按 `SampledAt` 单调覆盖，页面看到的是刚到的那一份，不额外写库。

在 PostgreSQL 环境下仍值得做、但本次**未落地**的一项：`internal/control/stream.go` 的 `exchangeWithCredential`
对每份报告的每条规则执行一次 `rule_usage ... FOR UPDATE` 加一次 `UPDATE`，规则数多时是 O(规则数) 次往返。
可按 `rule_id = ANY($2) ORDER BY rule_id FOR UPDATE` 一次取回旧值，在 Go 侧算出增量后用 `unnest` 批量更新，
往返从 2N 降到 3。改动涉及计费累计，必须在有 PostgreSQL 的环境跑通 `internal/control` 的 `*_pg_test.go` 后再合并。
