#!/bin/bash
cd /tmp/tc
[ -f test.bin ] || fallocate -l 500M test.bin 2>/dev/null
pkill -f "http.server 19999" 2>/dev/null
setsid nohup python3 -m http.server 19999 --bind 127.0.0.1 --directory /tmp/tc > /tmp/tc/http2.log 2>&1 &
sleep 2
ss -ltnp | grep 19999
ls -la /tmp/tc/test.bin
