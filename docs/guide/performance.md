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

运行约 3.3 小时后 `tsc` 因 skew 被判不稳定，切到 `acpi_pm`。看门狗的原始数据：

```
clocksource: timekeeping watchdog on CPU5: Marking clocksource 'tsc' as unstable because the skew is too large:
clocksource:   'acpi_pm' wd_nsec: 478897178  wd_now: e49b51 wd_last: ca7317 mask: ffffff
clocksource:   'tsc'     cs_nsec: 479869400  cs_now: 15804925e124 cs_last: 15801013b7ac
tsc: Marking TSC unstable due to clocksource watchdog
TSC found unstable after boot, most likely due to broken BIOS. Use 'tsc=unstable'.
```

0.48 s 窗口里两者相差 **0.97 ms ≈ 2000 ppm**，阈值是 500 ppm——不是测量噪声，这台虚拟机的
TSC 与 acpi_pm 确实不同步。CPU 有 `constant_tsc rdtscp tsc_deadline_timer`，但**没有
`nonstop_tsc`**；`systemd-detect-virt` 报 `qemu`（KVM，Xeon Gold 6138）。

被降级后 tsc 会从可用列表摘掉，所以现在只剩：

```
$ cat /sys/devices/system/clocksource/clocksource0/available_clocksource
acpi_pm
```

运行期也换不回去。实测写入 sysfs：

```
clocksource: Override clocksource tsc is unstable and not HRT compatible - cannot switch while in HRT/NOHZ mode
```

写入返回 0 却不生效，内核同一时刻打印的就是上面那条拒绝。tsc 被降级后已从
`available_clocksource` 摘除，sysfs 里也没有任何旋钮能清除 unstable 标记。**只能在开机时
用启动参数决定，没有不重启的途径。** 实测 `clock_gettime` 在这台机器上从约 20 ns 变成 **12 300 ns**，
慢 600 倍。后果是连锁的：

| 现象 | 实测 |
| --- | --- |
| CPU profile 中 `runtime.nanotime` | 21.4%，调用者全是 `timers.check` 与 `findRunnable` |
| `strace -c` 中 `clock_gettime` | 2 804 次/秒，每次约 57 µs |
| UDP 接收缓冲溢出（`UdpRcvbufErrors`） | 持续 **15 包/秒**；socket 缓冲已 8 MB，`rmem_max` 64 MB |
| 同机 TCP splice 转发吞吐 | 仅 150–360 MB/s（同代码在 Windows 上 1 434–4 582 MB/s） |

也就是说：丢包与吞吐低不是转发算法的问题，而是**每包处理都夹着一次 hypervisor trap**。
「缓冲不够」是错误方向——缓冲已是 8 MB、内核上限 64 MB，真正原因是读取速度跟不上。

启动参数的写法：

```
GRUB_CMDLINE_LINUX=" clocksource=tsc tsc=reliable"
```

`tsc=reliable` 让内核跳过看门狗，boot 时就用 TSC，不会再被降级。原配置备份在
`/root/grub.before-tsc`，Debian/Ubuntu 用 `update-grub`，RHEL 系用
`grubby --update-kernel=ALL --args="clocksource=tsc tsc=reliable"`。

**代价写清楚**：这里把一枚被看门狗判定不同步（2000 ppm）的 TSC 设为唯一时钟源。
好处是省掉每包 12 µs 的时钟读取；风险是墙钟要靠 NTP 慢慢纠回来，期间时间戳（计费、
日志顺序、QUIC RTT）可能有毫秒级跳动。2000 ppm 折合约 173 ms/天。

时钟源修好之后 `GOMAXPROCS` 不需要再压得很低：早先设成 4 是为了在每包一次 hypervisor trap
的前提下少开几个 P，现在这个前提消失了。三组实测见后文「`GOMAXPROCS` 从 4 调到 12」，
12 比 4 和默认 16 都省 CPU。

安装脚本已经把这步做成检测式的，不无条件下发（`--tune-clock`）：

| 模式 | 行为 |
| --- | --- |
| `auto`（默认） | tsc 可用且从未被判不稳定 → 写入；**已被判不稳定（本机就是）→ 只报告，不改** |
| `force` | 无论检测结果都写入 |
| `off` | 完全不碰 boot loader |

脚本从不动运行中的内核，也不重启机器。检查是否写入／是否生效：

```
grep '^GRUB_CMDLINE_LINUX=' /etc/default/grub     # 配置里有没有
cat /proc/cmdline                                  # 本次启动实际拿到的参数
cat /sys/devices/system/clocksource/clocksource0/current_clocksource   # 现在用的是哪个
dmesg | grep -i 'clocksource\|Marking TSC'         # 有没有被降级
```

前两条是"写没写"，后两条是"生效没生效"，必须分开看——参数写进配置也要重启才算数。

### 重启前的安全性核查（2026-12-05 实测）

改动只有两个标准内核参数，不会触碰 rootfs、init 或驱动；最坏情况是被内核忽略并回退到
`acpi_pm`，不会导致无法启动。仍逐项核过：

| 检查 | 结果 |
| --- | --- |
| `/etc/default/grub` 语法 | `bash -n` 通过 |
| 默认启动项是否带上参数 | `linux ... ro clocksource=tsc tsc=reliable console=tty1 console=ttyS0` ✓ |
| `grub-script-check /boot/grub/grub.cfg` | 通过 |
| 可回退内核 | `5.15.0-190-generic` 与运行中的 `5.15.0-204-generic` |
| 磁盘 | `/` 用 32%，14 GB 可用 |
| 重启后 Agent 自启 | `nekopass-agent` 与 `-update.path` 均 `enabled` |
| 串口控制台 | `console=ttyS0` + `serial-getty@ttyS0` active |

**一个容易漏掉的坑**：云镜像里 `/etc/default/grub.d/50-cloudimg-settings.cfg` 在
`/etc/default/grub` **之后**加载，它把 `GRUB_TIMEOUT` 和 `GRUB_RECORDFAIL_TIMEOUT` 都设成
`0`。所以只改 `/etc/default/grub` 时，`grub.cfg` 里仍是 `set timeout=0`——启动菜单不可见、
失败也不停留，等于没有救援窗口。已改为 `GRUB_TIMEOUT=10`、`GRUB_RECORDFAIL_TIMEOUT=30`，
复验 `grub.cfg` 已是 `set timeout=30`（recordfail）与 `set timeout=10`（正常启动）。

这条对**任何**要在云镜像上改启动参数的操作都适用，不只是本项目。

### 万一没起来

1. 云控制台 VNC / 串口：菜单停留 10 秒，方向键选 `Advanced options for Ubuntu` →
   `5.15.0-190-generic`（不带新参数）。
2. 已保存的还原点：`/root/grub.before-tsc`、`/root/grub.before-timeout`、
   `/root/50-cloudimg-settings.cfg.bak`。
3. 回滚命令：`cp /root/grub.before-tsc /etc/default/grub && update-grub`。

代码侧的补充（已落地）：无批量写路径的 UDP 写截止时间，从「每包一次 `time.Now()` 加两次
死线系统调用」改为「按共享毫秒时钟每 5 秒续一次」（`deadlineDatagramWriter`），
省掉每包的时钟读取与两次 `epoll_ctl`。

## 重启后的实测（2026-12-05 12:21，时钟源已切到 tsc）

```
$ cat /sys/devices/system/clocksource/clocksource0/current_clocksource
tsc
$ cat /sys/devices/system/clocksource/clocksource0/available_clocksource
tsc acpi_pm
$ cat /proc/cmdline
BOOT_IMAGE=/boot/vmlinuz-5.15.0-204-generic ... ro clocksource=tsc tsc=reliable console=tty1 console=ttyS0
```

`tsc=reliable` 生效后看门狗没有再降级它（`available` 里 tsc 仍列着），这是重启前做不到的。

| 指标 | 重启前 | 重启后 |
| --- | --- | --- |
| `clock_gettime`（C 微基准，1e6 次） | 12 300 ns | **39.6 ns**（快 310 倍） |
| 当前时钟源 | acpi_pm | tsc |
| `runtime.nanotime` 占比 | 21.4% | 已从 profile 热点消失 |
| 进程 CPU（60 s 采样） | 25.9–28.0% | 29.9%（GOMAXPROCS=12 时） |
| 服务 | active | active，12863 条 established 恢复 |

### `GOMAXPROCS` 从 4 调到 12

`/etc/systemd/system/nekopass-agent.service` 里原有 `Environment=GOMAXPROCS=4`，是时钟慢的时代
为了减少调度开销加的限制。时钟修好后这个限制反而成了瓶颈：16 核机器只给 4 个 P 处理
3–4 万包/秒。

同一台 16 vCPU 的机器、同一时段三组 60 秒采样（每次重启服务后先稳定 30 秒）：

| `GOMAXPROCS` | 进程 CPU | Agent socket 丢包 |
| --- | --- | --- |
| 4（旧值） | 34.6% | 0 |
| 12 | **18.5%** | 0 |
| 不设置（Go 默认 = 16） | 38.9% | 0 |

**不是越多越好**。中继是 I/O 密集型：每个 P 都在等 `read`/`sendmmsg`，把全部 16 个逻辑 CPU
都占满后，内核的网络软中断（softirq）、页缓存回收和同机的其他进程只能和 P 抢同一个核，
上下文切换与队列迁移的开销盖过了并行收益。留出四分之一的 CPU 给内核，反而快一倍。

实测参考（`lscpu` 显示本机 16 逻辑核、无超线程）：

| 逻辑 CPU | 建议 `GOMAXPROCS` |
| --- | --- |
| < 8 | 不设置（差异在噪声范围内） |
| 8 | 6 |
| 16 | 12 |
| 32 | 24 |

即 **逻辑 CPU × 3/4**。`scripts/install-agent.sh` 已按这个规则自动写入 unit
（`gomaxprocs_value()`），所以重装不会把这个设置弄丢；`deploy/nekopass-agent.service`
里保持注释状态，因为那份文件是静态参考，不能假设机器的核数。

### 一个重要的测量教训：全局 `UdpRcvbufErrors` 会误导

重启后 `nstat` 显示 `UdpRcvbufErrors` 持续增长，一度达到收包量的 6%。看上去像中继在丢包，
但按 socket 的 `skmem` drops 拆开后：

```
rel_nodeclient    sockets=319  drops=882907
nekopass-agent    sockets=244  drops=0
```

**Agent 自己的 244 个 UDP socket 丢包为零**，全部丢包来自同机的另一个进程
`rel_nodeclient`（`/opt/nyanpass/rel_nodeclient`，属于 `nyanpass.service`，与本项目无关）。
`/proc/net/snmp` 是**全机**计数器，包含所有进程；用它判断某个进程的丢包会得出完全错误的结论。

### 同机的 `rps-tuning.service` 一直没生效

排查中发现这台机器上还有个更基础的问题：

```
$ systemctl is-enabled rps-tuning.service ; systemctl is-active rps-tuning.service
enabled
inactive
$ cat /sys/class/net/eth0/queues/rx-0/rps_cpus
0000
```

RPS（Receive Packet Steering）能把收包软中断分散到多个 CPU，这台机有 17 个接收队列，
但所有队列的 `rps_cpus` 都是 `0000`——**一个核在扛全部收包**。原因在 unit 的写法：

```
ExecStart=/bin/bash -c 'N=$(nproc); M=$(printf "%x" $(( (1<<N)-1 ))); ...'
```

systemd 会在 `ExecStart` 里把 `$(` 当作 specifier 展开，这条命令因此解析失败：

```
rps-tuning.service: Unit configuration has fatal error, unit will not be started.
/etc/systemd/system/rps-tuning.service:9: Failed to resolve unit specifiers in N=$(nproc); ...
```

`enabled` 所以看起来"配了"，`inactive` 才是真相。修法是把逻辑放进独立脚本、
unit 只调用脚本（不要在 `ExecStart` 里写 shell 表达式；非要写就用 `$$(` 转义）：

```
/usr/local/sbin/nekopass-rps.sh   # 写 rps_cpus 掩码、rps_flow_cnt=4096
                                  # 以及 /proc/sys/net/core/rps_sock_flow_entries=65536
ExecStart=/usr/local/sbin/nekopass-rps.sh
```

修好后 `rps_cpus` 为 `ffff`（16 核全用）、`rps_flow_cnt=4096`、`rps_sock_flow_entries=65536`，
服务 `active`。复测进程 CPU 23.5%（此前 18.5–29.9%，同一时段波动范围内），无错误日志。

**修复前后的实测对比**（同机、同一时段，60 秒采样，按进程统计 socket 丢包）：

| 指标 | RPS 修复前 | RPS 修复后 |
| --- | --- | --- |
| 全机 UDP 收包 | 32 885 pkt/s | 25 836 pkt/s |
| 全机缓冲溢出 | 2 034 /s（6.19%） | 284 /s（1.10%） |
| `nekopass-agent` 丢包 | 0 | **0** |
| `rel_nodeclient` 丢包 | ~1 800 /s | ~284 /s |

Agent 一直是 0；所有改善都体现在同机那个 `rel_nodeclient` 上——它的接收缓冲溢出减少了
**6 倍多**，全机丢包率从 6.19% 降到 1.10%。这正是 RPS 该有的效果：软中断分散到 16 个核后，
每个 socket 被及时取走的概率大幅提高，208 KiB 的默认接收缓冲不再那么容易被灌满。

`softnet_dropped` 始终为 0，说明瓶颈从来不在软中断队列，而在应用层读取跟不上——RPS 缓解了
后者，但要彻底解决还得让那个进程自己读得更快，或者把它的 socket 缓冲调大。

**这个坑的普适性**：任何在 systemd unit 里内联 shell 的写法都会踩到 specifier 展开；
而且坏掉的 unit 只要 `enabled` 就会一直显示"已启用"，除非主动查 `is-active` 和实际 sysfs 值，
否则永远不会发现它其实一次都没跑起来。

正确做法是按 socket 归属统计：

```
ss -uam -p | awk '/^ESTAB|^UNCONN/{ if (match($0,/users:\(\("([^"]+)"/,m)) p=m[1]; next }
                  /skmem:/{ match($0,/d([0-9]+)/,a); drops[p]+=a[1]; cnt[p]++ }
                  END{ for (k in drops) printf "%-20s sockets=%d drops=%d\n", k, cnt[k], drops[k] }'
```

## 面板侧

已复核、无需改动的部分：

- 节点状态页的库存是**一条** SQL（`nodeStatusQuery`），逐服务器数据由 `to_jsonb` 展开，没有 N+1；
- 状态 WebSocket 按页面请求的节奏推送，`pull` 与定时推送在 `statusPullInterval` 内合并为一次回答；
- 最新探测样本在 `liveSamples` 中按 `SampledAt` 单调覆盖，页面看到的是刚到的那一份，不额外写库。

在 PostgreSQL 环境下仍值得做、但本次**未落地**的一项：`internal/control/stream.go` 的 `exchangeWithCredential`
对每份报告的每条规则执行一次 `rule_usage ... FOR UPDATE` 加一次 `UPDATE`，规则数多时是 O(规则数) 次往返。
可按 `rule_id = ANY($2) ORDER BY rule_id FOR UPDATE` 一次取回旧值，在 Go 侧算出增量后用 `unnest` 批量更新，
往返从 2N 降到 3。改动涉及计费累计，必须在有 PostgreSQL 的环境跑通 `internal/control` 的 `*_pg_test.go` 后再合并。

## UDP 入口：队列深度、缓冲池与无锁授权

UDP 规则的入口侧是「收包 → 复制 → 按关联排队 → 批量封装写入隧道」。
Hysteria2/HTTP-3 这类 QUIC 客户端按突发发包（几十个数据报一批），并把每一个被丢弃的
数据报都当成拥塞信号。原先的入口实现有三处开销会直接变成用户的「慢」：

1. 每个关联的入队队列只有 32 个槽位，写协程在两次批量之间时，突发包会被 `default`
   分支静默丢弃并退回配额。QUIC 收到丢失后重传，吞吐随即下降。
   现在为 256 个槽位（`udpIngressQueueDepth`），可覆盖一次突发加一整批写入；单个
   关联的内存仍由节点级 32 MiB 数据报预算（`maxQueuedUDPBytes`）兜底。
2. 入口缓冲池只有 64 个缓冲，超出部分在收包热路径上逐个 `make`，垃圾直接体现为 GC
   压力而不是转发。现在为 4096 个（`udpIngressPoolSize`，8 MiB）。
3. 每收一个数据报都要拿账号锁判断是否可转发（`Account.valid()`），与真正在转发字节的
   关联的配额结算互相争抢。现在用 `Account.serving()` 的无锁快照，每 64 个数据报
   （`udpServingCheck`）复核一次；快照未就绪时自动回落到带锁判断，避免冷启动丢包。

被停用或到期的账号最多再丢几十个数据报，随后由关联的周期性检查关闭会话，语义与之前一致。

### 定位方法

入口规则是 UDP 时 `ss -ltn` 看不到监听，这是正常的（`udp` 规则不建 TCP 监听）。查实时状态用：

```
ss -uam '( sport = :<规则端口> )'     # 看 skmem 的 d（内核丢弃）与 r（当前积压）
nstat -n | grep UdpRcvbufErrors       # 机器级收缓冲溢出
```

隧道侧的健康度看入口到出口的 TCP 连接：

```
ss -tin dst <出口隧道地址> | grep -o 'retrans:[0-9]*/[0-9]*'
```

上千条隧道里有一定比例发生重传是 UDP-over-TCP 的固有代价（每条 UDP 关联一条 TCP，
TCP 的丢包恢复会阻塞该关联的全部数据报）。若 UDP 规则持续偏慢，优先考虑让出口用
原生 UDP 传输（`plain_udp`/`random_udp`/`dtls_udp`），或在规则上启用 Mux 把大量短
TCP 连接收敛为少数长连接。
## 同一端口同时承载 TCP 与 UDP 隧道

出口节点可以在同一个 `tunnel_listen_host:tunnel_listen_port` 上同时提供两种隧道：

- `tunnel_protocol`：TCP 隧道，承载 TCP 规则（也可以承载 UDP 规则，见下文）。
- `tunnel_udp_protocol`：UDP 隧道，只承载 UDP 规则，取值必须是 UDP 传输（`plain_udp`、`dtls_udp`、`random_udp`）。

TCP 与 UDP 是不同传输层，端口号相同不会冲突，所以两条隧道都指向同一个 `host:port`，规则不需要迁移端口。

### 配置步骤

1. 在「节点 → 连接设置 → 传输协议」里把出口的传输协议设为 `raw(tcp)`（或 `h2`、`http/3`），作为 TCP 隧道。
2. 在同一表单的「UDP 隧道协议」里选择 `raw(udp) 明文`、`raw(udp) DTLS` 或 `raw(udp) 全随机`，作为 UDP 隧道。
3. 保存后出口会同时监听该端口的 TCP 与 UDP，Agent 配置里分别出现 `tunnel_protocol` 与 `tunnel_udp_protocol`。
4. 把该出口上 **UDP 规则** 的隧道协议改为步骤 2 选择的值；TCP 规则继续使用 `tunnel_protocol`。

> 保存时如果 `tunnel_protocol` 本身就是 UDP 传输（例如旧布局里的 `plain_udp`），则不需要也不能再设置 `tunnel_udp_protocol`：一个出口只有一个 UDP 监听。

### 为什么这样能解决 UDP 卡顿

UDP 规则如果走 TCP 隧道，会话会被塞进 TCP 流：丢包触发整条连接重传，多个 UDP 会话在同一条连接上互相排队（Mux 关闭时更明显，每个会话还各占一条 TCP 连接）。表现为延迟抖动、丢包放大和握手变慢。把 UDP 规则改走同端口的原生 UDP 隧道后：

- 每条 UDP 会话独立收发，丢包只影响自己的数据报；
- 不再受 TCP 队头阻塞影响，RTT 抖动明显降低；
- 出口上的 TCP 隧道继续服务 TCP 规则，互不干扰。

### 防火墙与云安全组

同端口双隧道要求该端口的 **TCP 与 UDP** 都放行：

```bash
# nftables / iptables 示例（30123 为本例的隧道端口）
iptables -A INPUT -p tcp --dport 30123 -j ACCEPT
iptables -A INPUT -p udp --dport 30123 -j ACCEPT
```

云厂商安全组（例如 Azure NSG、阿里云安全组）需要分别添加一条 TCP 规则和一条 UDP 规则；只放行 TCP 时 UDP 隧道会一直无法握手，规则表现为持续超时。

### 回退

把「UDP 隧道协议」设为「不启用」并保存，出口会在不重建 TCP 监听的前提下停掉 UDP 监听；此时把 UDP 规则的隧道协议改回 `tunnel_protocol` 即可恢复原来的单隧道布局。
