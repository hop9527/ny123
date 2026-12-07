# 安装节点

支持 Linux、amd64 / arm64，要求运行中的 systemd。

## 一键接入

在后台「节点管理」创建节点，打开该行的「对接服务器」，复制节点的对接命令，以 root 在服务器上执行。同一节点的所有服务器使用同一条命令：第一台成为主服务器，之后的自动加入为附加服务器。

安装命令只有一行：

```bash
bash <(curl -fsSL 'https://面板域名/install.sh') -t '节点密钥' -u 'https://面板域名'
```

`/install.sh` 跳转到面板当前提交的安装脚本。`-u` 是「系统设置」中的面板对外地址：节点经这个地址连接面板（`wss://面板域名`，与网页共用 Nginx 和 CDN），并从 `https://面板域名/downloads/ny123` 下载程序，不需要填写或放行单独的控制端口。反向代理需转发 WebSocket，见 [反向代理](./proxy.md)。

命令可重复执行，自动判断首次安装或覆盖安装。使用同一密钥重新执行会保留原状态文件。

出口服务器可在命令末尾加 `--connect-host 域名或IP`，指定入口连接这台服务器时使用的地址（如专线地址）。该值写入 `agent.env` 的 `NEKOPASS_CONNECT_HOST`，之后重新安装时保留，传入新值才会替换。

节点显示「在线 / 已同步」后即可使用。端口范围、入口出口和探针设置均在后台修改。

## 直连地址（可选）

「系统设置 → 站点与连接」可选填节点直连地址（独立的控制端口，不经过 CDN，上报更快）。在线节点会收到该地址，先探测，能连通才切换；连不通的节点继续使用面板地址。配置方法见 [节点直连地址](./proxy.md#节点直连地址)。

## 下载配置

面板发布时会从同一份源码构建 Linux amd64 和 arm64 节点程序。安装命令从面板的 HTTPS 地址下载，程序、安装器和校验清单都对应同一提交。

| 文件 | 地址 |
| --- | --- |
| 安装脚本 | `https://面板域名/install.sh`，跳转到 `https://面板域名/downloads/ny123/<提交SHA>/install-agent.sh` |
| 版本下载根地址 | `https://面板域名/downloads/ny123` |

节点连接信息由安装参数写入 `/etc/nekopass/agent.env`：经面板地址连接时 `NEKOPASS_SERVER=wss://面板域名`。规则和限速等运行配置通过控制连接下发，下载更新时节点需要访问面板的 HTTPS 地址。测试用的 `http://` 面板地址对应 `ws://` 连接，下载仍需 HTTPS，须另加 `--download-base https://…/downloads/ny123`。

## 密钥与连接

节点密钥可在「节点管理 → 更多 → 编辑」的基本信息中查看、复制和修改，留空保存会生成新密钥。已安装节点更换密钥后，需要更新其连接配置并重启：

```bash
sudo nekopassctl agent configure
sudo nekopassctl agent restart
```

主控地址填写面板地址 `https://面板域名`（保存为 `wss://面板域名`），或直连地址：生产环境 `https://域名:端口`，证书由公共 CA 签发并覆盖该域名；测试环境 `http://IP:端口`。地址带端口且没有路径时，菜单会询问它是面板网址还是直连控制端口（`http://IP:端口` 直接回车即按直连控制端口保存）。`NEKOPASS_SERVER` 未带协议的旧地址（`IP:端口`）仍按 TLS 直连。也可以用新密钥重新执行安装命令。

## 升级

在「节点管理」检查更新，再点击该行的「更多 → 更新节点」，或在节点执行：

```bash
sudo nekopassctl agent check-update
sudo nekopassctl agent update
```

源码节点从配置的 HTTPS 更新站点读取根路径 `/version.json`，再从同一站点下载指定提交的程序并校验 SHA-256。

只能经内网访问更新站点时，可在节点的 `agent.env` 同级放置由 root 管理的 `ny123-agent-mirror.json` 和 `ny123-agent-mirror.crt`。JSON 的 `origin` 填发布站 HTTPS 地址，`mirror` 填内网镜像的 HTTPS 地址，两者均只含协议、主机和可选端口。证书文件只供节点更新器验证镜像。手动检查和后台任务都会保留原站路径，从镜像读取同一份版本文件和程序。

使用旧版 GitHub Releases 更新器的节点，在节点页复制迁移命令，到对应主机执行一次：

```bash
bash <(curl -fsSL 'https://面板域名/install.sh') --upgrade-existing -u 'https://面板域名'
```

该命令只从面板地址下载程序，保留节点身份、连接配置及计费状态；重新执行也可补装网页终端。迁移后，节点可接收面板的在线更新任务并回报实际运行的提交。

目标 IP 限制使用 v0.15.2 或以上节点；raw(udp) 中转使用 v0.17.1 或以上的面板及节点。

连接配置位于 `/etc/nekopass/agent.env`，运行状态位于 `/var/lib/nekopass-agent/state.db`。同一节点下的服务器各自保留安装身份和运行状态。

## 卸载

在「节点管理」点击该行的「对接服务器」，展开「卸载命令」并复制，在对应服务器的 root shell 执行：

```bash
bash <(curl -fsSL 'https://面板域名/uninstall.sh')
```

脚本由面板自身提供，发布版面板同样可用。它会停止并删除节点服务、更新器和网页终端三类 systemd 单元，删除 `/etc/nekopass`、`/var/lib/nekopass-agent`、`/opt/fastn3`（旧安装的 `/opt/nekopass`）、`/usr/local/bin/nekopassctl`、运行时 socket 与更新锁，并删除 `nekopass-agent` 系统用户；安装器写入的内核时钟源参数也会撤销，下次重启后生效。

先加 `--dry-run` 可只打印将删除的内容，不修改系统：

```bash
bash <(curl -fsSL 'https://面板域名/uninstall.sh') --dry-run
```

命令可重复执行，已不存在的内容会被跳过。停掉 systemd 单元后脚本还会核对进程：属于该服务用户、或从本实例程序目录启动的进程会依次收到 `SIGTERM`、5 秒后 `SIGKILL`，因此手工启动过的节点程序也会被清理。若仍有进程无法结束（如处于不可中断状态），脚本会打印 `processes still running after SIGKILL` 并以非零状态退出，不会假装成功。

以自定义服务名安装的实例，请在弹窗的「服务实例名」填写 `nekopass-agent-<后缀>`（或给命令加 `--service-name nekopass-agent-<后缀>`），否则只卸载默认实例。卸载后面板中的该服务器显示离线，但记录仍然保留，需要在「对接服务器」列表中删除；同一节点下的其他服务器不受影响。卸载完成后可用 `ps aux | grep fastn3` 与 `systemctl status <服务名>` 确认没有残留。

## 进程名与安装目录（fastn3）

节点程序的安装路径为 `/opt/fastn3/bin/fastn3`（命名实例为 `/opt/fastn3-<后缀>/bin/fastn3`）。进程名取自程序文件名，因此 `ps`、`top`、`htop` 显示为 `fastn3`。systemd 服务名、运行用户、配置目录、状态目录和网页终端 socket 仍沿用 `nekopass-agent`，更新分发中下载的文件名也保持 `nekopass-agent-linux-*`。

旧节点（程序在 `/opt/nekopass/bin/nekopass-agent`）执行一次迁移命令即可换到新路径，服务名、配置、状态和计费数据都不变；迁移失败会自动还原旧单元并重启原程序：

```bash
bash <(curl -fsSL 'https://面板域名/install.sh') --relocate
```

迁移会短暂重启节点（约 2 秒），重启后面板显示重新在线即完成。确认无误后可删除旧目录（迁移保留了它作为回滚副本）：

```bash
rm -rf /opt/nekopass
```

注意顺序：未迁移的节点仍由旧更新器把程序写到 `/opt/nekopass/bin/nekopass-agent`，所以应当**先迁移、再使用面板的更新按钮**。迁移后的节点由新更新器维护 `/opt/fastn3/bin/fastn3`，面板升级流程无需改动。

## 抢占实例重建

服务器完全重建后，运行节点的对接命令会作为新服务器加入，原服务器离线后可在「对接服务器」中删除。主服务器要沿用原身份和计数时，使用节点编辑中的主服务器密钥安装。单台服务器的状态恢复需要 v0.16.1 或以上的面板及 Agent。

状态文件丢失时，节点使用原密钥获取主控保存的计数并恢复上线。历史已上报流量保留，旧节点尚未结算的有限流量授权按已消耗处理。

重新安装时，传入参数覆盖连接配置。更换密钥会将原状态归档为 `state.db.before-reconfigure-*`；使用 `-u` 时同一密钥即保留状态，换用新的对接命令时节点端在启动时归档本地计数并保留服务器身份，从面板恢复。使用 `--server` 直连地址时，更换主控地址也会归档，切换同一地址的 HTTP / HTTPS 会保留状态。

## 主控暂时离线

节点保留最后下发的配置并持续重连。有限额度用户只能使用该节点已获得的剩余授权，耗尽后等待主控恢复；无限额度用户仍受缓存权限和有效期限制。用量保存在状态文件中，恢复连接后继续上报。

## 动态 IP / DDNS

在节点列表点击「更多 → DDNS」，配置 Cloudflare、记录域名、IPv4 / IPv6 和同步参数。完整设置见 [节点与节点组](./nodes.md#ddns)。

## 入口、出口与传输协议

在「节点管理 → 更多 → 编辑」中，点击「传输协议」旁的「编辑传输协议」，打开子窗口。关闭子窗口会返回节点编辑，保留未保存的基础信息。

入口和出口可同时启用。入口设置是否允许作为入口和是否允许直转。出口分别选择传输协议和安全性：raw(tcp)、h2、raw(udp) 均可搭配明文或 TLS；raw(udp) 仅用于 UDP。uTLS 用于 raw(tcp)、h2 的 TLS 模式。Host、Path、Fallback 和流控仅用于 h2；入口统一使用所选出口的配置。UDP 配置见 [UDP 转发](../protocols/udp.md)。

出口配置始终显示。关闭「作为出口节点」时仍可编辑、保存参数和关联入口，但不开放隧道监听、不启动证书申请；启用后才生效。开关切换不会清空已填配置。

节点编辑保留基本信息、端口范围、连接限制和探针设置。已有节点的协议配置独立保存；添加节点时先在子窗口确定协议，再保存节点即可创建。
