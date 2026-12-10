#!/bin/bash
set -u
cd /tmp && rm -rf mux && mkdir mux && cd mux
dd if=/dev/urandom of=test.bin bs=1M count=200 2>/dev/null
nohup python3 -m http.server 19999 --bind 127.0.0.1 >/dev/null 2>&1 &
HTTPPID=$!
sleep 1
cat > c.json <<'EOF'
{"log":{"level":"info"},
 "inbounds":[{"type":"mixed","tag":"in","listen":"127.0.0.1","listen_port":1089}],
 "outbounds":[{"type":"trojan","tag":"out","server":"127.0.0.1","server_port":10086,
   "password":"971759404db7d49bd6957b9c700c4f90",
   "tls":{"enabled":true,"server_name":"www.iqiyi.com","insecure":true},
   "multiplex":{"enabled":true,"protocol":"h2mux","padding":false}}]}
EOF
/opt/shabi/shabi run -c c.json > cli.log 2>&1 &
CLIPID=$!
sleep 4
echo "=== direct loopback ==="
curl -s -o /dev/null -m 10 -w "direct=%{speed_download} size=%{size_download}\n" http://127.0.0.1:19999/test.bin
echo "=== via trojan+h2mux ==="
for i in 1 2; do
  curl -s -o /dev/null -m 15 -x socks5h://127.0.0.1:1089 -w "mux_run$i=%{speed_download} size=%{size_download} code=%{http_code}\n" http://127.0.0.1:19999/test.bin
done
echo "=== client log tail ==="
tail -5 cli.log
echo "=== cpu during ==="
ps -o pid,pcpu,time,cmd -p $CLIPID 2>/dev/null | tail -1
kill $CLIPID $HTTPPID 2>/dev/null
