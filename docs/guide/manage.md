# 日常管理

## 服务命令

交互菜单：`sudo nekopassctl`。`panel` 可替换为 `agent`：

```bash
sudo nekopassctl panel start       # 启动
sudo nekopassctl panel stop        # 停止
sudo nekopassctl panel restart     # 重启
sudo nekopassctl panel status      # 状态
sudo nekopassctl panel enable      # 开机自启
sudo nekopassctl panel disable     # 关闭自启
sudo nekopassctl panel logs        # 最近日志
sudo nekopassctl panel follow      # 实时日志
sudo nekopassctl panel edit        # 编辑配置
sudo nekopassctl agent configure   # 节点连接配置
sudo nekopassctl panel check-update # 检查更新
sudo nekopassctl panel update       # 更新主控
```

修改配置后执行 `restart`。`enable` / `disable` 只更改自启。

## 重置管理员密码

```bash
sudo nekopassctl panel reset-password
```

命令显示新的随机密码，并注销该管理员的旧会话。

## 更新面板

使用源码安装时，`check-update` 比较本机版本与[站点版本文件](https://ny333.fluxapi.pro/version.json)中的提交号，`update` 调用本机的源码部署脚本。运行中的面板和节点均使用完整 Git 提交 SHA 标识版本。

```bash
sudo nekopassctl panel check-update
sudo nekopassctl panel update
```

节点升级见 [安装节点](./node.md#升级)。

在「管理后台 → 系统设置 → 软件更新」也可检查提交和启动更新。页面提交目标版本，本机 systemd 服务调用已安装的源码脚本。部署通过健康检查后，脚本发布 `version.json` 并为已接入源码更新的启用节点安排同一提交的升级。离线节点在恢复连接后领取任务。

更新中断后，再次执行同版本或更新版本的更新命令即可继续。

## 功能入口

| 功能 | 文档 |
| --- | --- |
| 注册、SMTP、条款和邀请返利 | [注册与邀请](./account.md) |
| 充值、购买和续费 | [商城与余额](./shop.md) |
| 用户、个人资源和套餐 | [用户与套餐](./users.md) |
| 节点、节点组、探针和 DDNS | [节点与节点组](./nodes.md) |
| 工单和客服对话 | [工单](./tickets.md) |
| 首页多公告 | [站点公告](./announcements.md) |
| 用户与管理员订单 | [订单查询](./orders.md) |
| Telegram 管理与 IP / DDNS 通知 | [Telegram Bot](./telegram.md) |
| 目标 IP 限制、PROXY 来源和管理密钥 | [转发安全](./security.md) |
