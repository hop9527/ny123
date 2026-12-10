#!/bin/bash
exec > /tmp/tc/dl.txt 2>&1
cd /tmp/tc
for url in \
  "https://github.com/apernet/hysteria/releases/download/app/v2.6.3/hysteria-linux-amd64" \
  "https://ghfast.top/https://github.com/apernet/hysteria/releases/download/app/v2.6.3/hysteria-linux-amd64" \
  "https://gh-proxy.com/https://github.com/apernet/hysteria/releases/download/app/v2.6.3/hysteria-linux-amd64" ; do
  echo "try $url"
  if curl -fsSL -m 60 -o hysteria "$url"; then
    chmod +x hysteria
    ./hysteria version && echo "OK from $url" && exit 0
  fi
done
echo "ALL FAILED"
uname -m
