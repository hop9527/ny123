#!/bin/bash
mkdir -p /tmp/tc
cp -f /opt/shabi/shabi /tmp/tc/shabi
MD5=$(printf '%s' '328fa3d9-b4ce-4376-8489-dd7b9eafdff8nya20241209' | md5sum | awk '{print $1}')
echo "MD5=$MD5"
cat > /tmp/tc/client.json <<'EOF'
{
  "log": { "level": "info" },
  "inbounds": [
    { "type": "mixed", "tag": "in", "listen": "127.0.0.1", "listen_port": 18080 }
  ],
  "outbounds": [
    {
      "type": "hysteria2",
      "tag": "out",
      "server": "172.238.56.109",
      "server_port": 50123,
      "password": "PLACEHOLDER",
      "tls": { "enabled": true, "insecure": true, "server_name": "iqiyi.com" },
      "obfs": { "type": "salamander", "password": "_lBCFJulOvwUvTc0pSpjwmzc" }
    }
  ]
}
EOF
sed -i "s/PLACEHOLDER/$MD5/" /tmp/tc/client.json
cat > /tmp/tc/run.sh <<'EOF'
#!/bin/bash
exec > /tmp/tc/result.txt 2>&1
cd /tmp/tc
setsid nohup ./shabi run -c client.json > /tmp/tc/client.log 2>&1 &
sleep 5
echo "=== client log (head) ==="
head -40 /tmp/tc/client.log
echo "=== direct baseline ==="
curl -s -o /dev/null -m 12 -w "direct bytes_per_sec=%{speed_download} size=%{size_download} code=%{http_code}\n" "https://speed.cloudflare.com/__down?bytes=30000000"
echo "=== via hysteria2 ==="
curl -s -o /dev/null -m 15 -x socks5h://127.0.0.1:18080 -w "proxy bytes_per_sec=%{speed_download} size=%{size_download} code=%{http_code}\n" "https://speed.cloudflare.com/__down?bytes=30000000"
echo "=== client log (tail) ==="
tail -40 /tmp/tc/client.log
pkill -f "tc/shabi run"
echo FINISHED
EOF
chmod +x /tmp/tc/run.sh
setsid nohup /tmp/tc/run.sh >/dev/null 2>&1 &
echo launched
