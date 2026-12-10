#!/bin/bash
set -u
cd /tmp/ab || exit 1
R=/tmp/ab/result4.txt
: > $R
SOCKS=127.0.0.1:1288
HTTP=20999
PUB=172.238.56.109
pkill -f "hysteria client" 2>/dev/null
pkill -f "http.server $HTTP" 2>/dev/null
sleep 3
setsid nohup python3 -m http.server $HTTP --bind 0.0.0.0 --directory /tmp/ab >/tmp/ab/http4.log 2>&1 &
for i in $(seq 1 10); do
  sleep 1
  curl -s -o /dev/null -m 2 "http://$PUB:$HTTP/test.bin" 2>/dev/null && break
done
curl -s -o /dev/null -m 6 -w "direct_public=%{speed_download} size=%{size_download} code=%{http_code}\n" "http://$PUB:$HTTP/test.bin" >> $R
mk() {
  cat > c.yaml <<EOF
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
  listen: $SOCKS
EOF
  [ "$1" = "mux" ] && printf 'multiplex:\n  enabled: true\n  protocol: h2mux\n' >> c.yaml
}
case_run() {
  label=$1
  mk "$2"
  pkill -f "hysteria client" 2>/dev/null
  sleep 3
  setsid nohup ./hysteria client -c c.yaml > "$label.log" 2>&1 &
  sleep 6
  echo "=== $label ===" >> $R
  grep -o '"udpEnabled": *[a-z]*' "$label.log" | head -1 >> $R
  for i in 1 2; do
    curl -s -o /dev/null -m 20 -x socks5h://$SOCKS \
      -w "  run$i speed=%{speed_download} size=%{size_download} code=%{http_code}\n" \
      "http://$PUB:$HTTP/test.bin" >> $R 2>&1
  done
  pkill -f "hysteria client" 2>/dev/null
  sleep 2
}
case_run nomux plain
case_run withmux mux
pkill -f "http.server $HTTP" 2>/dev/null
cat $R
