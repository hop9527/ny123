# Nekopass
>下列内容来自联合国世界人权宣言，gfw（中国防火长城）是对自由的侵犯，是对人权的亵渎，任何人都应该有言论和思想的自由，此软件是为了维护自由和人权而开发的，这也是此软件没有卖200USD一年，而是完全开源免费的原因

>**序章**
>鉴于对人权的无视和侮蔑已发展为野蛮暴行，这些暴行玷污了人类的良心，而一个人人享有言论和信仰自由并免予恐惧和匮乏的世界的来临，已被宣布为普通人民的最高愿望
>
>**第一条**
>人人生而自由，在尊严和权利上一律平等。他们赋有理性和良心，并应以兄弟关系的精神相对待。
>
>**第二条**
>人人有资格享有本宣言所载的一切权利和自由，不分种族、肤色、性别、语言、宗教、政治或其他见解、国籍或社会出身、财产、出生或其他身分等任何区别。 并且不得因一人所属的国家或领土的政治的、行政的或者国际的地位之不同而有所区别，无论该领土是独立领土、托管领土、非自治领土或者处于其他任何主权受限制的情况之下。
>

>**第十二条**
>任何人的私生活、家庭、住宅和**通信**不得任意干涉，他的荣誉和名誉不得加以攻击。人人有权享受法律保护，以免受这种干涉或攻击。
>
>**第十九条**
>人人有权享有主张和发表意见的自由；此项权利包括持有主张而不受干涉的自由，和通过任何媒介和不论国界寻求、接受和传递消息和思想的自由

> *来源：[《联合国世界人权宣言》（简体中文）](https://www.un.org/zh/about-us/universal-declaration-of-human-rights)*


## 概述
Nekopass是一个开源免费的转发面板，设计参考了nyanpass，但是你不需要为nekopass支付一分钱，当然如果你乐意都话，欢迎捐款

### 核心特性

- 开源免费，采用 GPL-3.0 许可证。
- 支持 TCP、UDP 分别创建规则，提供直转与隧道中转。
- 出口的 UDP 业务可选用 UDP over TCP 落地桥：出口到落地机这一段改走 TCP，由落地机还原成 UDP，绕开国际链路对 UDP 的限速（`nekopass --mode udpot-bridge`，配置见[文档](docs/protocols/udp-over-tcp.md)）。
- raw(tcp)、h2、raw(udp) 均可搭配明文、TLS 或全随机加密（ChaCha20-Poly1305 / AES-256-GCM）；HTTP/3 固定 TLS，支持 TCP / UDP 与 Fallback 网站。
- TLS 入站支持多用户共用端口，按 SNI 分流，透传客户端与目标之间的 TLS 连接。
- uTLS模拟指纹，支持 Chrome、Firefox 等握手指纹。
- 基于h2的加密隧道，以及未认证访问的伪装网站fallback回退(防止主动探测)。
- 支持自签名、手动导入和 ACME 自动申请、续期证书。
- 套餐提供初始套餐资源配置，管理员可单独调整用户额度、已用流量、限速和权限。
- 支持带宽、IP、连接数和规则数量限制，以及不限资源、永不到期设置。
- 带宽按用户在各节点独立限速，双向业务流量支持按入口和出口倍率计费。
- 流量额度耗尽后暂停计费线路，0 倍线路仍可使用；套餐到期停止转发，周期套餐每月重置流量。
- 支持余额购买、手动或自动续费套餐、余额充值及订单和余额明细。
- 支持节点分组、入口与出口权限控制，节点配置无需手动编辑，由面板主控统一下发。
- 提供 CPU、内存、磁盘、实时网络速率、连接数和负载探针。
- 集成 DDNS功能，支持动态 IPv4、IPv6 地址更新。
- 支持转发规则分组、批量管理、负载均衡、Proxy Protocol 等特性
- 兼容 nyanpass导出的规则格式，转发规则可以从nyanpass无缝迁移
- 提供一键安装、CLI 服务管理，以及面板和节点在线更新。

## 安装面板

在使用 systemd 的 Debian 或 Ubuntu 上首次安装，支持 amd64 和 arm64。脚本从 `hop9527/ny123` 的 `main` 分支获取源码，在本机编译面板和前端。首次构建需要能访问 GitHub、Go、Node.js 及 npm 的下载服务。

```bash
wget -O install-from-source.sh https://raw.githubusercontent.com/hop9527/ny123/main/install-from-source.sh && sudo bash install-from-source.sh
```

安装完成显示管理员账号和随机密码。网页默认 `8080`，可选的节点直连端口 `9443`；网页 HTTPS 自行配置 Nginx，并转发 WebSocket（见 `deploy/nginx.conf.example`）。

### 从源码更新面板

通过上述脚本安装后，执行 `sudo bash /opt/ny123-source/update-from-source.sh` 即可拉取并部署最新提交。若宝塔站点目录下已有 `ny123/` 检出，可将仓库根目录的 `update-from-source.sh` 放到 `ny123/` 的同级，在该目录执行：

```bash
sudo bash ./update-from-source.sh --check       # 比较站点已发布版本与本机版本
sudo bash ./update-from-source.sh --build-only  # 构建并校验，服务继续运行
sudo bash ./update-from-source.sh               # 部署更新
sudo bash ./update-from-source.sh --verbose     # 逐条打印执行的命令，排查卡住或提前退出
sudo bash ./update-from-source.sh --rebuild     # 忽略该提交的构建缓存，强制重新编译
```

脚本会为每个阶段打印一行提示，包括“复用已构建的产物”“线上已是 <提交>，无需切换”这类没有实际动作的情况；如果执行完只看到几行就结束，那通常意味着已经是最新版本。想看每一条命令用 `--verbose`，构建缓存可疑时用 `--rebuild`。


系统设置和节点管理通过[站点版本文件](https://ny333.fluxapi.pro/version.json)检查已发布的完整 Git 提交 SHA。发布服务器运行上述部署命令后，会构建面板、网页及两种架构的节点程序，备份数据库和程序，再切换服务。健康检查成功后，脚本在站点目录生成 `version.json`，再为已接入源码更新的启用节点安排升级。备份位于 `/var/backups/ny123-source/`。

源码仓库设为私有时，执行源码构建的服务器需要该仓库的只读 Git 凭据。检查已发布版本和下载节点程序只需访问发布站点。

## 安装节点

先在「系统设置」填写面板对外 HTTPS 地址，再在「节点管理 → 对接服务器」复制节点的对接命令，到服务器以 root 执行：

```bash
bash <(curl -fsSL 'https://面板域名/install.sh') -t '对接密钥' -u 'https://面板域名'
```

运行同一命令的服务器都会自动加入该节点，各自获得独立凭据；重新运行即可升级。节点经面板地址连接面板（WebSocket，可经过 Nginx 和 Cloudflare），并从面板下载节点程序，无需开放单独的控制端口；Nginx 需转发 WebSocket。出口服务器可追加 `--connect-host 域名或IP` 指定入口连接它的地址。

「系统设置」中的节点直连地址为可选项：直连端口上报更快，节点探测能连通后才切换，连不通的继续使用面板地址。

## 服务管理

交互菜单：`sudo nekopassctl`。`panel` 可替换为 `agent`：

```bash
sudo nekopassctl panel start        # 启动
sudo nekopassctl panel stop         # 停止
sudo nekopassctl panel restart      # 重启
sudo nekopassctl panel status       # 状态
sudo nekopassctl panel enable       # 开机自启
sudo nekopassctl panel disable      # 关闭自启
sudo nekopassctl panel logs         # 日志
sudo nekopassctl panel edit         # 编辑配置
sudo nekopassctl panel check-update # 检查更新
sudo nekopassctl panel update       # 更新
sudo nekopassctl agent configure    # 节点连接配置
sudo nekopassctl panel reset-password # 重置管理员密码
sudo nekopassctl panel backup       # 立即备份数据库
sudo nekopassctl panel verify-backup # 恢复到临时库校验备份
```

面板数据全在 PostgreSQL 中。安装脚本会配置每天 03:30 的自动备份（`nekopass-backup.timer`），归档写入 `/var/backups/nekopass/`，默认保留 14 份。归档含密码哈希、支付密钥和 Telegram Token，异地保存前请先加密：在 `/etc/nekopass/backup.env` 配置 `NEKOPASS_BACKUP_AGE_RECIPIENT` 与 `NEKOPASS_BACKUP_UPLOAD_CMD`。

监控默认关闭。在 `/etc/nekopass/control.env` 设置 `NEKOPASS_METRICS_TOKEN` 后，可用 Bearer 令牌抓取 `/metrics` 的 Prometheus 指标；未设置时该路径返回 404。数据库连接池可用 `NEKOPASS_DB_MAX_CONNS`、`NEKOPASS_DB_MIN_CONNS`、`NEKOPASS_DB_CONN_MAX_LIFETIME`、`NEKOPASS_DB_CONN_MAX_IDLE_TIME` 和 `NEKOPASS_DB_STATEMENT_TIMEOUT` 调整。详见[备份与监控](docs/guide/operations.md)。

节点也可在后台「节点管理」单独更新到面板已部署的提交。使用旧版更新器的节点，先在该节点主机执行一次页面提供的迁移命令，沿用原连接配置和本地状态。节点重启会中断现有连接。
## 文档

很显然readme.md放不下这么多字，所以我们创建了一个文档站，你可以在这里了解如何使用此软件

https://hajidishu.github.io/nekopass/


>文档由ai总结，目前缺少人工润色，但是不影响你查看

## 编译

需要 Go（版本见 `go.mod`）、Node.js 22.12+ 和 Python 3.9+。在项目根目录执行：

```bash
npm --prefix web ci
npm --prefix web run build
go build -o dist/bin/nekopass ./cmd/nekopass
go build -o dist/bin/nekopass-agent ./cmd/nekopass-agent
```

前端输出到 `web/dist/`，二进制输出到 `dist/bin/`，目标平台默认为当前系统。

Web 面板使用 Vue 单页路由，页面按需加载。前后端可以分开开发。将 Go 面板运行在本机 `8080` 端口后，执行 `npm --prefix web run dev`，从 Vite 打印的地址打开面板。`/api/` 请求会转发给 Go，浏览器仍通过同一来源使用登录 Cookie。

打包 Linux amd64 / arm64 发布文件，需要 PowerShell 7，任选其一：

```bash
pwsh -File scripts/package-panel.ps1  # 面板和节点完整发布包
pwsh -File scripts/package-agent.ps1  # 仅节点发布文件
```

产物位于 `dist/oss/nekopass/`，可用 `-Version v0.19.3` 指定版本号。

## 如何贡献？

Fork 本仓库，新建分支，完成修改后向本仓库提交 PR。一个 PR 尽量只处理一个功能或问题，说明修改内容和验证结果。

>请不要提交ai大便，即使ai生成了一个看起来能跑的代码，你最好也得知道代码具体干了什么

提交前运行：

```bash
go test ./...
go vet ./...
npm --prefix web test
npm --prefix web run build
python scripts/check-public.py
```

数据库相关改动需将 `NEKOPASS_TEST_DATABASE_URL` 指向独立、名称以 `_test` 结尾的 PostgreSQL 测试库；未设置时数据库测试会跳过。文档站改动需额外执行 `npm --prefix docs ci` 和 `npm --prefix docs run build`。

不要提交运行配置、密钥、私钥、数据库或日志；`.local/`、`.tools/`、`dist/` 和 `node_modules/` 不属于源代码。

## 鸣谢

节点状态页由面板向 IPinfo 查询服务器公网 IP 的国家或地区。成功结果缓存 7 天；查询失败时优先沿用上次成功的结果，没有记录时使用本地 IP2Location LITE DB1。旗帜图标来自 flag-icons。[IPinfo](https://ipinfo.io/) · [数据来源与许可](web/public/assets/node-country-notices.html)

此软件的设计参考了多个开源项目：

[Xray-core](https://github.com/XTLS/Xray-core)nekopass的加密隧道实现参考了xray-core

[nyanpass](https://nyanpass.pages.dev/) nyanpass是一款很好的被广泛使用的加密隧道中转面板，但是很不幸，他并非自由软件，而是一个闭源且需要每年支付200$才可以使用的商业软件，所以才诞生出了nekopass

还需要感谢的是各种代理协议的设计者，本软件的加密隧道参考了多种代理协议的设计
