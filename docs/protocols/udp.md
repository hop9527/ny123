# UDP 转发

添加规则时选择 **UDP**。同时转发 TCP 和 UDP 时，分别创建两条规则，选择同一个入口和相同的监听端口。未指定类型的旧备份默认 TCP。

具体配置见 [Shadowsocks TCP / 原生 UDP 示例](../examples/shadowsocks.md)。

| 出口选择 | 数据路径 |
| --- | --- |
| 不使用隧道，直接转发 | 客户端 → 入口 → UDP 目标 |
| raw(tcp) | 将 UDP 数据报封装进 TCP；可选明文、TLS 或全随机加密 |
| h2 | 将 UDP 数据报封装进 HTTP/2 双向流；可选明文、TLS 或全随机加密 |
| raw(udp) | 原生 UDP 隧道；可选明文、TLS 或全随机加密 |
| HTTP/3 | CONNECT-UDP 数据报，固定 TLS 1.3；大包使用标准 Datagram Capsule |

UDP 直转及 raw(tcp)、h2 中转使用 v0.17.0 或以上。启用 raw(udp) 时，将面板及入口、出口节点更新到 v0.17.1 或以上，并选择 UDP 类型的规则。

使用[全随机加密](../security/random.md)时，面板和两端节点均需更新到支持此功能的版本。

raw(udp) 选择 TLS 时，主控会自动下发外层封装密钥，无需额外填写；面板、入口与出口需同时升级到支持当前加密封装的版本。

每个客户端地址、端口与规则建立独立会话，同一会话固定目标。管理员在节点基本设置调整「UDP 会话空闲超时」，默认 60 秒，范围 10–3600 秒。连接数限制也计入 UDP 会话；用户限速仍按每个入口节点双向共享。

原始流量由入口统一统计实际转发的业务载荷，不计隧道头、加密或控制报文。消耗额度按入口与实际出口的[流量倍率](../guide/nodes.md#流量倍率)合计算。UDP 包不会按剩余额度截成半包，额度不足时丢弃并结束会话。暂停、额度周期变化和权限撤销会清理会话。

UDP 规则导入导出选择「Nekopass 完整备份」，保留协议类型和全部配置。TCP/h2 隧道保留 UDP 包边界，并使用 TCP 重传；[HTTP/3](./h3.md) 使用 QUIC 数据报。

## Brutal

在「编辑传输协议 → 拥塞控制」选择 Brutal，入口、出口均填写节点上下行带宽。多个连接共享节点发送预算，配置方式见 [节点带宽与 Brutal](../guide/nodes.md#节点带宽与-brutal)。

## UDP over TCP 落地桥

出口到落地机这一段被 UDP 限速、而同一线路的 TCP 正常时，可以让出口把数据报封进 TCP 交给落地机还原成 UDP，入口到出口的隧道协议不受影响。启动命令与面板配置见 [UDP over TCP 落地桥](./udp-over-tcp.md)。

## 出口同时提供 TCP 与 UDP 隧道（`tunnel_udp_protocol`）

`NodeConfig.tunnel_protocol` 描述出口的主隧道；`NodeConfig.tunnel_udp_protocol`（字段 37，可空）描述出口在同一 `tunnel_listen_host:tunnel_listen_port` 上额外监听的 UDP 隧道。

| 字段 | 语义 |
| --- | --- |
| `tunnel_protocol` | 主隧道。为空时整条隧道不启动；UDP 协议值表示该出口只承载 UDP（旧布局）。 |
| `tunnel_udp_protocol` | 可选。非空时必须是 UDP 协议（`plain_udp`/`dtls_udp`/`random_udp`），且主隧道不是 UDP 协议。 |

Agent 侧行为（`internal/agent/tunnel_udp_protocol.go`）：

1. `tcpTunnelProtocol()`：主协议为 UDP 时返回空 —— 此时 UDP 监听由下面的步骤负责，TCP 分支不启动。
2. `configureUDPTunnel()`：按「目标 UDP 协议」（主协议为 UDP 时取它，否则取 `tunnel_udp_protocol`）启动或停止 UDP 监听，空值表示停止。
3. UDP 监听与 TCP 监听互不重建：只改 `tunnel_udp_protocol` 不会影响 TCP 会话；只改主协议只重建 TCP。
4. 授权校验（`udp_native.go`、`random_udp_server.go`）读的是节点实际发布的 UDP 协议，而不是全局的 `tunnel_protocol`，所以「TCP 隧道 + UDP 隧道」并存时 UDP 规则能被正确放行。

规则侧：控制面在下发前按规则协议改写 `Rule.tunnel_protocol`（`internal/control/udp_tunnel_rule.go`）——`protocol = udp` 的规则取出口的 `tunnel_udp_protocol`（为空则保留主协议），`tcp` 规则仍用主协议。入口 Agent 的 `dialDatagramTunnel` 只读这个字段决定走原生 UDP、random UDP、HTTP/3 还是 TCP 帧化，因此这一步不能省：否则出口虽然监听了 UDP，UDP 规则仍会被塞进 TCP 隧道。两者可以指向同一个 `host:port`，因为传输层不同、端口可以复用。

控制面：`nodes.tunnel_udp_protocol`（迁移 052）由节点配置保存与下发，`GET /admin/nodes/{id}/protocols` 会回读该字段。

## 选择建议

| 需求 | 选择 | 原因 |
| --- | --- | --- |
| 低延迟、实时业务 | raw(udp) / HTTP/3 | 原生数据报，无 TCP 队头阻塞；可开 Brutal |
| 跨境 UDP 被限速、TCP 正常 | 主隧道 raw(tcp) + 不单独配 UDP 隧道 | 数据报帧化进 TCP，牺牲延迟换可用性 |
| 抗 DPI / 抗主动探测 | 任意传输 + TLS 或全随机加密 | 明文 UDP 与帧化 TCP 都有固定特征 |
| 会话数很多 | 开 Mux | 不加 Mux 时每个客户端地址+端口都新建一条隧道连接与握手 |

入口侧对每个规则端口都有按源 IP 的**新会话限速**（默认允许 500 个突发、之后每秒 50 个）。端口扫描或伪造源地址的突发不会再变成成千上万个出口拨号，正常客户端（包括 NAT 后的用户）不受影响。出口侧未通过校验的数据报一律丢弃且不回应，既不放大流量，也不会给出可用的探测响应。
