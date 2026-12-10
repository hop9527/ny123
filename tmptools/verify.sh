#!/bin/bash
mkdir -p /tmp/vf && cd /tmp/vf
if [ ! -x ./hysteria ]; then
  curl -fsSL -m 90 -o hysteria "https://github.com/apernet/hysteria/releases/download/app/v2.6.3/hysteria-linux-amd64" || echo "dl fail"
  chmod +x hysteria
fi
cat > c.yaml <<'EOF'
server: 127.0.0.1:50123
auth: 971759404db7d49bd6957b9c700c4f90
tls:
  sni: iqiyi.com
  insecure: true
obfs:
  type: salamander
  salamander:
    password: _lBCFJulOvwUvTc0pSpjwmzc
socks5:
  listen: 127.0.0.1:1088
EOF
sed -i 's/\r$//' c.yaml
pkill -f "vf/hysteria" 2>/dev/null
setsid nohup ./hysteria client -c c.yaml > c.log 2>&1 &
sleep 6
echo "=== client log ==="
head -6 c.log
echo "=== download via non-mux hysteria2 ==="
curl -s -o /dev/null -m 15 -x socks5h://127.0.0.1:1088 -w "down bytes_per_sec=%{speed_download} size=%{size_download} code=%{http_code}\n" "https://speed.cloudflare.com/__down?bytes=50000000"
echo "=== log tail ==="
tail -4 c.log
pkill -f "vf/hysteria"
