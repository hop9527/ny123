#!/bin/bash
pkill -f "http.server 19997" 2>/dev/null
sleep 1
cd /tmp/tc
setsid nohup python3 -m http.server 19997 --bind 0.0.0.0 --directory /tmp/tc > /tmp/tc/http4.log 2>&1 &
sleep 2
ss -ltnp | grep 19997 || cat /tmp/tc/http4.log
