#!/bin/bash
mkdir -p /tmp/tc
MD5=971759404db7d49bd6957b9c700c4f90
cat > /tmp/tc/hy.yaml <<EOF
server: 127.0.0.1:50123
auth: $MD5
tls:
  sni: iqiyi.com
  insecure: true
obfs:
  type: salamander
  salamander:
    password: _lBCFJulOvwUvTc0pSpjwmzc
socks5:
  listen: 127.0.0.1:18080
EOF
cat > /tmp/tc/run2.sh <<'EOF'
#!/bin/bash
exec > /tmp/tc/result2.txt 2>&1
cd /tmp/tc
setsid nohup ./hysteria client -c hy.yaml > /tmp/tc/hy.log 2>&1 &
sleep 4
echo "=== hy client log ==="
cat /tmp/tc/hy.log
echo "=== download test via hysteria2 (loopback) ==="
curl -s -o /dev/null -m 20 -x socks5h://127.0.0.1:18080 -w "down bytes_per_sec=%{speed_download} size=%{size_download} code=%{http_code}\n" "https://speed.cloudflare.com/__down?bytes=100000000"
echo "=== upload test via hysteria2 ==="
head -c 20000000 /dev/urandom > /tmp/tc/up.bin
curl -s -o /dev/null -m 20 -x socks5h://127.0.0.1:18080 -w "up bytes_per_sec=%{speed_upload} size=%{size_upload} code=%{http_code}\n" --data-binary @/tmp/tc/up.bin "https://speed.cloudflare.com/__up"
echo "=== hy log tail ==="
tail -20 /tmp/tc/hy.log
pkill -f "hysteria client"
echo FINISHED
EOF
sed -i 's/\r$//' /tmp/tc/hy.yaml /tmp/tc/run2.sh
chmod +x /tmp/tc/run2.sh
setsid nohup /tmp/tc/run2.sh >/dev/null 2>&1 &
echo launched2
