#!/bin/bash
mkdir -p /tmp/tc
cat > /tmp/tc/thyserver.json <<'EOF'
{
  "log": { "level": "info" },
  "dns": { "servers": [ { "tag": "d", "address": "local" } ] },
  "inbounds": [
    {
      "type": "hysteria2",
      "tag": "tin",
      "listen": "0.0.0.0",
      "listen_port": 50124,
      "users": [ { "name": "test", "password": "testpw123" } ],
      "tls": {
        "enabled": true,
        "certificate_path": "/opt/shabi/zq.crt",
        "key_path": "/opt/shabi/zq.key"
      },
      "obfs": { "type": "salamander", "password": "_lBCFJulOvwUvTc0pSpjwmzc" }
    }
  ],
  "outbounds": [ { "type": "direct", "tag": "dir" } ],
  "route": { "final": "dir" }
}
EOF
sed -i 's/\r$//' /tmp/tc/thyserver.json
pkill -f "thyserver.json" 2>/dev/null
cd /tmp/tc
setsid nohup ./shabi run -c thyserver.json > /tmp/tc/thyserver.log 2>&1 &
sleep 3
tail -15 /tmp/tc/thyserver.log
ss -lunp | grep 50124
