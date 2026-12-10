#!/bin/bash
mkdir -p /tmp/tc
cat > /tmp/tc/tclient.json <<'EOF'
{
  "log": { "level": "info" },
  "inbounds": [
    { "type": "mixed", "tag": "in", "listen": "127.0.0.1", "listen_port": 18081 }
  ],
  "outbounds": [
    {
      "type": "trojan",
      "tag": "out",
      "server": "127.0.0.1",
      "server_port": 10086,
      "password": "971759404db7d49bd6957b9c700c4f90",
      "tls": { "enabled": true, "insecure": true, "server_name": "www.iqiyi.com" },
      "multiplex": { "enabled": true, "protocol": "h2mux" }
    }
  ]
}
EOF
cat > /tmp/tc/run3.sh <<'EOF'
#!/bin/bash
exec > /tmp/tc/result3.txt 2>&1
cd /tmp/tc
setsid nohup ./shabi run -c tclient.json > /tmp/tc/tclient.log 2>&1 &
sleep 4
echo "=== tclient log ==="
tail -20 /tmp/tc/tclient.log
echo "=== download via trojan+h2mux ==="
curl -s -o /dev/null -m 20 -x socks5h://127.0.0.1:18081 -w "down bytes_per_sec=%{speed_download} size=%{size_download} code=%{http_code}\n" "https://speed.cloudflare.com/__down?bytes=200000000"
echo "=== second run ==="
curl -s -o /dev/null -m 20 -x socks5h://127.0.0.1:18081 -w "down2 bytes_per_sec=%{speed_download} size=%{size_download} code=%{http_code}\n" "https://speed.cloudflare.com/__down?bytes=200000000"
echo "=== tclient log tail ==="
tail -20 /tmp/tc/tclient.log
pkill -f "shabi run -c tclient.json"
echo FINISHED
EOF
sed -i 's/\r$//' /tmp/tc/tclient.json /tmp/tc/run3.sh
chmod +x /tmp/tc/run3.sh
setsid nohup /tmp/tc/run3.sh >/dev/null 2>&1 &
echo launched3
