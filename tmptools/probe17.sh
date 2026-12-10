#!/bin/bash
pkill -f "thyserver.json" 2>/dev/null
sleep 1
sed -i 's/"listen_port": 50124/"listen_port": 443/' /tmp/tc/thyserver.json
cd /tmp/tc
setsid nohup ./shabi run -c thyserver.json > /tmp/tc/thyserver2.log 2>&1 &
sleep 3
tail -5 /tmp/tc/thyserver2.log
ss -lunp | grep -E ':443|:50124'
