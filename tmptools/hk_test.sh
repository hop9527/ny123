#!/bin/bash
mkdir -p /tmp/hy
cd /tmp/hy
if [ ! -x ./hysteria ]; then
  curl -fsSL -m 90 -o hysteria "https://github.com/apernet/hysteria/releases/download/app/v2.6.3/hysteria-linux-amd64" || echo "download failed"
  chmod +x hysteria
fi
./hysteria version | head -2
cat > c.yaml <<'EOF'
server: 172.238.56.109:50124
auth: testpw123
tls:
  sni: iqiyi.com
  insecure: true
obfs:
  type: salamander
  salamander:
    password: _lBCFJulOvwUvTc0pSpjwmzc
socks5:
  listen: 127.0.0.1:1089
EOF
cat > run.sh <<'EOF'
#!/bin/bash
exec > /tmp/hy/res.txt 2>&1
cd /tmp/hy
setsid nohup ./hysteria client -c c.yaml > /tmp/hy/c.log 2>&1 &
sleep 5
echo "=== log ==="
head -10 /tmp/hy/c.log
echo "=== download through hysteria2 50124 ==="
curl -s -o /dev/null -m 25 -x socks5h://127.0.0.1:1089 -w "hy1 bytes_per_sec=%{speed_download} size=%{size_download} code=%{http_code}\n" "http://127.0.0.1:19999/test.bin"
curl -s -o /dev/null -m 25 -x socks5h://127.0.0.1:1089 -w "hy2 bytes_per_sec=%{speed_download} size=%{size_download} code=%{http_code}\n" "http://127.0.0.1:19999/test.bin"
echo "=== log tail ==="
tail -10 /tmp/hy/c.log
pkill -f "hysteria client"
echo FINISHED
EOF
sed -i 's/\r$//' c.yaml run.sh
chmod +x run.sh
setsid nohup /tmp/hy/run.sh >/dev/null 2>&1 &
echo hk-launched
