# 反向代理

## 网页 HTTPS

将以下配置放入已有的 Nginx HTTPS `server` 块：

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Host $http_host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;
    proxy_buffering off;
}
```

`$connection_upgrade` 需在 `http` 块中定义一次（宝塔在 `nginx.conf`，已有则跳过）：

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}
```

节点通过面板地址的 WebSocket（`/api/v1/agent/`）连接面板，后台节点状态（`/api/v1/admin/node-status/ws`）和网页终端（`/api/v1/admin/terminal/`）也使用 WebSocket，因此反向代理必须转发 `Upgrade` 请求。使用 Cloudflare 时保持 WebSockets 开启（默认开启）。

后台「系统设置」的面板对外地址填写实际 HTTPS 地址，节点安装命令和连接都使用这个地址。

代理在其他服务器时，在 `/etc/nekopass/control.env` 将 `NEKOPASS_TRUSTED_PROXIES` 设置为代理来源 CIDR，多个网段用逗号分隔，然后重启面板。单个 IPv4 使用 `/32`，IPv6 使用 `/128`；这里应填写主控实际看到的代理地址。

网页和 API 应使用同一个对外地址。当前未提供浏览器直接跨域调用独立 API 域名的部署模式。

## 节点直连地址

节点默认只通过面板地址连接，不需要单独的控制端口。直连端口不经过 CDN 和反向代理，上报更快，可在「系统设置 → 站点与连接 → 节点直连地址」选填。填写后，节点先探测直连地址，能连通才切换；连不通的节点继续使用面板地址。清空后，支持面板地址的节点改回面板地址；旧版本节点继续使用已保存的直连地址，控制端口始终保持监听。用面板地址安装的节点在直连地址持续连不通（约 2 分钟）时，会改回面板地址重试，面板迁移到新 IP 或直连端口被封锁后也能自行恢复。

直连端口可用已有公共 CA 证书，或让 Nginx 终止 TLS。使用 Nginx 时，安装器选择 `proxy` 模式，在独立域名的 HTTPS `server` 中配置公共 CA 证书并启用 HTTP/2：

```nginx
location / {
    grpc_pass grpc://127.0.0.1:9443;
    grpc_read_timeout 3600s;
    grpc_send_timeout 3600s;
}
```

此处 `9443` 为安装器选择的节点后端监听端口。系统设置的直连方式选择 HTTPS，填写 Nginx 的对外域名与端口；直连地址为 `https://域名:端口`。未配置主控本地证书时，控制端口保持明文后端，由 Nginx 终止 TLS。

直连方式选择 HTTP 并保存，会立即关闭主控控制端口的 TLS；原本仅监听本机的代理后端会开放直接连接。未手动改变对外端口时，切换使用主控实际控制端口。直连地址为 `http://IP:9443`；这是独立 gRPC 端口，不是网页 `8080`。主控重启后保留选择，网页 HTTPS 配置不受影响。

在线节点会自动收到新的直连地址，探测成功后切换并持久保存。HTTP 直连需要防火墙及安全组放行控制端口。

```bash
sudo nginx -t
sudo systemctl reload nginx
```
