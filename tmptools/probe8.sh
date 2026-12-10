#!/bin/bash
mkdir -p /tmp/tc
cat > /tmp/tc/run4.sh <<'EOF'
#!/bin/bash
exec > /tmp/tc/result4.txt 2>&1
cd /tmp/tc
[ -f test.bin ] || fallocate -l 200M test.bin 2>/dev/null || dd if=/dev/zero of=test.bin bs=1M count=200 >/dev/null 2>&1
pkill -f "http.server 19999" 2>/dev/null
setsid nohup python3 -m http.server 19999 --bind 127.0.0.1 --directory /tmp/tc > /tmp/tc/http.log 2>&1 &
sleep 2
echo "=== direct loopback http (no proxy, baseline for python server) ==="
curl -s -o /dev/null -m 20 -w "direct http bytes_per_sec=%{speed_download} size=%{size_download} code=%{http_code}\n" "http://127.0.0.1:19999/test.bin"
echo "=== trojan+h2mux tunnel ==="
setsid nohup ./shabi run -c tclient.json > /tmp/tc/tclient2.log 2>&1 &
sleep 4
curl -s -o /dev/null -m 25 -x socks5h://127.0.0.1:18081 -w "mux bytes_per_sec=%{speed_download} size=%{size_download} code=%{http_code}\n" "http://127.0.0.1:19999/test.bin"
curl -s -o /dev/null -m 25 -x socks5h://127.0.0.1:18081 -w "mux2 bytes_per_sec=%{speed_download} size=%{size_download} code=%{http_code}\n" "http://127.0.0.1:19999/test.bin"
echo "=== top ==="
top -bn1 | head -12
pkill -f "shabi run -c tclient.json"
pkill -f "http.server 19999"
echo FINISHED
EOF
sed -i 's/\r$//' /tmp/tc/run4.sh
chmod +x /tmp/tc/run4.sh
setsid nohup /tmp/tc/run4.sh >/dev/null 2>&1 &
echo launched4
