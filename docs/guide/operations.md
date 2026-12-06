# 备份与监控

面板本身不保存业务数据，所有用户、余额、订单、节点和规则都在 PostgreSQL 里。本文覆盖上线后必须做的三件事：定期备份、监控告警、数据库参数调整。

## 定期备份

安装脚本会一并安装备份脚本和定时器：

```bash
systemctl list-timers nekopass-backup.timer    # 下次执行时间
systemctl status nekopass-backup.service       # 上次执行结果
sudo nekopassctl panel backup                  # 立刻备份一次
sudo nekopassctl panel verify-backup           # 把最新备份恢复到临时库校验
```

备份以 PostgreSQL 自定义格式写入 `/var/backups/nekopass/`，默认保留 14 份。文件名带时间戳，权限 0600。

备份包含密码哈希、支付网关密钥和 Telegram Token，**不要**直接放到公开网盘。需要异地保存时，在 `/etc/nekopass/backup.env` 中配置加密与上传：

```bash
# 需要先 apt install age，并自行保管私钥
NEKOPASS_BACKUP_AGE_RECIPIENT=age1...
# 以备份文件路径为参数执行，失败会保留本地备份并让服务报错
NEKOPASS_BACKUP_UPLOAD_CMD=rclone copy
NEKOPASS_BACKUP_KEEP=30
```

加密后 `verify-backup` 无法直接校验，需先用 `age -d` 解密。

### 恢复演练

只备份不演练等于没有备份。每月至少做一次：

1. `sudo nekopassctl panel verify-backup` 确认归档可完整恢复。
2. 在另一台机器上用该归档 `pg_restore` 建库，启动面板，确认能登录且规则数量正确。

## 监控

面板暴露 Prometheus 文本格式指标，但默认关闭。设置令牌后启用：

```bash
# /etc/nekopass/control.env
NEKOPASS_METRICS_TOKEN=请替换为随机长字符串
```

重启面板后抓取：

```bash
curl -H "Authorization: Bearer 请替换为随机长字符串" http://127.0.0.1:8080/metrics
```

未设置令牌时该路径返回 404，避免公网泄露流量特征。建议让监控系统在服务器本机抓取，或在反向代理中限制来源 IP。

主要指标：

| 指标 | 用途 |
| --- | --- |
| `nekopass_http_requests_total{method,status_class}` | 5xx 占比突增说明后端异常 |
| `nekopass_http_request_duration_seconds` | P95/P99 变慢通常是数据库或锁竞争 |
| `nekopass_db_pool_conns{state}` | `acquired` 长期等于 `max` 说明连接池偏小 |
| `nekopass_http_requests_in_flight` | 堆积说明请求变慢或阻塞 |
| `nekopass_goroutines` | 持续增长提示泄漏 |
| `nekopass_memory_bytes` | 配合容器/进程内存上限使用 |

建议至少配置三条告警：`/healthz` 连续失败、5xx 比例超过 1%、磁盘剩余低于 10%。面板已有 Telegram 机器人，可复用其发送告警。

## 数据库连接池

面板与节点上报、探针、定时任务共用一个连接池。默认上限是 `max(4, CPU 核数)`，小内存机器容易排队，大机器又浪费。可在 `/etc/nekopass/control.env` 中调整：

```bash
NEKOPASS_DB_MAX_CONNS=16          # 连接上限，注意不超过 PostgreSQL max_connections
NEKOPASS_DB_MIN_CONNS=2           # 常驻连接，降低首请求延迟
NEKOPASS_DB_CONN_MAX_LIFETIME=1h  # 定期重建连接，便于滚动升级数据库
NEKOPASS_DB_CONN_MAX_IDLE_TIME=30m
NEKOPASS_DB_STATEMENT_TIMEOUT=30s # 单条语句上限，0 关闭
```

语句超时只作用于面板进程，`-mode migrate` 等一次性命令不加限制，因此大表迁移不会被中断。若在 `NEKOPASS_DATABASE_URL` 中已写 `statement_timeout`，以 URL 为准。

调整后执行 `sudo nekopassctl panel restart`。

## 反向代理要点

`deploy/nginx.conf.example` 中的生产配置需要手动合并到站点配置里，重点有三项：

- 开启 gzip，否则首屏会传输数百 KB 的未压缩 JS 与 CSS。
- TLS 站点添加 HSTS，面板自身只看到 127.0.0.1 的明文 HTTP。
- 对 `/api/v1/login`、`/api/v1/register` 单独限速，配合面板内的登录限流。

`/healthz` 会暴露数据库是否可用，建议只允许内网或监控来源访问。
