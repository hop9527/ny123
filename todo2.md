
服务器：47.239.108.61
root
Xiaoxiao123..-=
服务器安装了宝塔，宝塔里的网站 ny333.fluxapi.pro 部署了本系统

服务器安装了宝塔，宝塔里的网站 ny333.fluxapi.pro 部署了本系统，
中转后台登录地址：https://ny333.fluxapi.pro
登录账号：ny333_admin_c23e26
登录密码：Fp0MpFdXSYGTPX_1rH8LM2pr_7niAkgaazH_

https://ny333.fluxapi.pro/forward_rules 页面里，添加了“香港uu_test (#22)” 这个转发规则，专线入口:64444 端口 -> 专线出口 -> 172.238.56.109:50123

另外一个闭源的ny中转系统（节点上是 rel_nodeclient 进程）
https://ny2.fluxapi.pro/#/login
admin
1fc44143-6d2f-4214-b61c-5cd3f34d2a10
https://ny2.fluxapi.pro/#/forward_rules 页面里，添加了“香港U1_test (#87)” 这个转发规则，专线入口:63333 端口 -> 专线出口 -> 172.238.56.109:50123

现在测试，大陆用户走 闭源的ny中转系统 去连接 172.238.56.109:50123 比 走本系统（fastn3进程) 速度快很多，请分析原因，如果代码有问题，有优化本系统


专线入口：
27.44.143.216
内网IP：40.50.0.27
root
Xiaoxiao123..-=
# 专线入口 只能通过 ssh 专线出口 ，然后从 专线出口 内内网进去：ssh 40.50.0.27

专线出口：
157.20.135.7
内网IP：40.50.0.28
root
Xiaoxiao123..-=

172.238.56.109 的root密码为：Xiaoxiao123..


172.238.56.109:50123 节点的VPN连接配置信息如下：
{
  "log": {
    "level": "info"
  },
  "inbounds": [
    {
      "type": "mixed",
      "tag": "preview-in",
      "listen": "127.0.0.1",
      "listen_port": 1080
    }
  ],
  "outbounds": [
    {
      "server": "172.238.56.109",
      "server_port": 50123,
      "tls": {
        "enabled": true,
        "insecure": true,
        "server_name": "iqiyi.com",
        "ech": {
          "enabled": true,
          "config": [
            "-----BEGIN ECH CONFIGS-----",
            "AED+DQA88AAgACDllYjz2FVosYB0S7eXCLHXj2scck+8nAR5LBNJo0vUcQAIAAEA",
            "AQABAAMACWlxaXlpLmNvbQAA",
            "-----END ECH CONFIGS-----"
          ],
          "query_server_name": "iqiyi.com"
        }
      },
      "mpw": "nya20241209",
      "multiplex": {
        "enabled": true
      },
      "password": "328fa3d9-b4ce-4376-8489-dd7b9eafdff8",
      "tag": "香港落地_udp_3",
      "type": "hysteria2",
      "obfs": {
        "type": "salamander",
        "password": "_lBCFJulOvwUvTc0pSpjwmzc"
      }
    }
  ],
  "route": {
    "final": "香港落地_udp_3"
  }
}




















服务器：47.239.108.61
root
Xiaoxiao123..-=
服务器安装了宝塔，宝塔里的网站 ny333.fluxapi.pro 部署了本系统


专线入口：
27.44.143.216
内网IP：40.50.0.27
root
Xiaoxiao123..-=
# 专线入口 只能通过 ssh 专线出口 ，然后从 专线出口 内内网进去：ssh 40.50.0.27

专线出口：
157.20.135.7
内网IP：40.50.0.28
root
Xiaoxiao123..-=

172.238.56.109 的root密码为：Xiaoxiao123..


172.238.56.109:50123 节点的VPN连接配置信息如下：
{
  "log": {
    "level": "info"
  },
  "inbounds": [
    {
      "type": "mixed",
      "tag": "preview-in",
      "listen": "127.0.0.1",
      "listen_port": 1080
    }
  ],
  "outbounds": [
    {
      "server": "172.238.56.109",
      "server_port": 50123,
      "tls": {
        "enabled": true,
        "insecure": true,
        "server_name": "iqiyi.com",
        "ech": {
          "enabled": true,
          "config": [
            "-----BEGIN ECH CONFIGS-----",
            "AED+DQA88AAgACDllYjz2FVosYB0S7eXCLHXj2scck+8nAR5LBNJo0vUcQAIAAEA",
            "AQABAAMACWlxaXlpLmNvbQAA",
            "-----END ECH CONFIGS-----"
          ],
          "query_server_name": "iqiyi.com"
        }
      },
      "mpw": "nya20241209",
      "multiplex": {
        "enabled": true
      },
      "password": "328fa3d9-b4ce-4376-8489-dd7b9eafdff8",
      "tag": "香港落地_udp_3",
      "type": "hysteria2",
      "obfs": {
        "type": "salamander",
        "password": "_lBCFJulOvwUvTc0pSpjwmzc"
      }
    }
  ],
  "route": {
    "final": "香港落地_udp_3"
  }
}

现在用户连接 172.238.56.109:50123  速度非常慢，请登录服务器查看下原因，
172.238.56.109:50123 的 shabi 服务安装的是 本地 D:\wwwroot\www.xiao.com\shabi 里构建的包

