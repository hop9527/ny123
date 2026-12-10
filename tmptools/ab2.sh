#!/bin/bash
set -u
cd /tmp/ab || exit 1
R=/tmp/ab/result.txt
: > $R
pkill -f "ab/hysteria" 2>/dev/null
pkill -f "http.server 19999" 2>/dev/null
sleep 2
[ -f test.bin ] || dd if=/dev/urandom of=test.bin bs=1M count=150 2>/dev/null
setsid nohup python3 -m http.server 19999 --bind 127.0.0.1 --directory /tmp/ab >/dev/null 2>&1 &
sleep 2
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
  listen: 127.0.0.1:1088
EOF
  if [ "$1" = "mux" ]; then
    printf 'multiplex:\n  enabled: true\n  protocol: h2mux\n' >> c.yaml
  fi
}
case_run() {
  label=$1
  mk "$2"
  pkill -f "ab/hysteria" 2>/dev/null
  sleep 2
  setsid nohup ./hysteria client -c c.yaml > "$label.log" 2>&1 &
  sleep 5
  echo "=== $label ===" >> $R
  grep -o '"udpEnabled": *[a-z]*' "$label.log" | head -1 >> $R
  for i in 1 2; do
    curl -s -o /dev/null -m 16 -x socks5h://127.0.0.1:1088 \
      -w "  run$i speed=%{speed_download} size=%{size_download} code=%{http_code}\n" \
      http://127.0.0.1:19999/test.bin >> $R 2>&1
  done
  pkill -f "ab/hysteria" 2>/dev/null
  sleep 1
}
case_run nomux plain
case_run withmux mux
pkill -f "http.server 19999" 2>/dev/null
cat $R
