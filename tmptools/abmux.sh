#!/bin/bash
set -u
mkdir -p /tmp/ab && cd /tmp/ab
if [ ! -x ./hysteria ]; then
  curl -fsSL -m 120 -o hysteria "https://github.com/apernet/hysteria/releases/download/app/v2.6.3/hysteria-linux-amd64" || echo "download failed"
  chmod +x hysteria
fi
base='server: 127.0.0.1:50123
auth: 971759404db7d49bd6957b9c700c4f90
tls:
  sni: iqiyi.com
  insecure: true
obfs:
  type: salamander
  salamander:
    password: _lBCFJulOvwUvTc0pSpjwmzc
socks5:
  listen: 127.0.0.1:1088'
run_case() {
  name=$1
  mux=$2
  printf '%s\n' "$base" > c.yaml
  if [ "$mux" = "on" ]; then
    printf 'multiplex:\n  enabled: true\n  protocol: h2mux\n' >> c.yaml
  fi
  pkill -f "ab/hysteria" 2>/dev/null
  sleep 1
  setsid nohup ./hysteria client -c c.yaml > "$name.log" 2>&1 &
  sleep 6
  echo "--- $name ($mux) ---"
  grep -o '"udpEnabled":[^,}]*' "$name.log" | head -1
  for i in 1 2; do
    curl -s -o /dev/null -m 20 -x socks5h://127.0.0.1:1088 -w "  run$i speed=%{speed_download} size=%{size_download} code=%{http_code}\n" "https://speed.cloudflare.com/__down?bytes=100000000"
  done
  pkill -f "ab/hysteria" 2>/dev/null
  sleep 1
}
run_case nomux off
run_case muxoff off
printf '%s\n' "$base" > c.yaml
printf 'multiplex:\n  enabled: true\n  protocol: h2mux\n' >> c.yaml
pkill -f "ab/hysteria" 2>/dev/null
sleep 1
setsid nohup ./hysteria client -c c.yaml > mux.log 2>&1 &
sleep 6
echo "--- mux (on) ---"
grep -o '"udpEnabled":[^,}]*' mux.log | head -1
for i in 1 2; do
  curl -s -o /dev/null -m 20 -x socks5h://127.0.0.1:1088 -w "  run$i speed=%{speed_download} size=%{size_download} code=%{http_code}\n" "https://speed.cloudflare.com/__down?bytes=100000000"
done
pkill -f "ab/hysteria" 2>/dev/null
echo "=== errors? ==="
grep -iE 'error|fatal' mux.log | head -3
