#!/bin/bash
pkill -f "http.server 19998" 2>/dev/null
cd /tmp/tc
setsid nohup python3 -m http.server 19998 --bind 0.0.0.0 --directory /tmp/tc > /tmp/tc/http3.log 2>&1 &
sleep 2
ss -ltnp | grep 19998
