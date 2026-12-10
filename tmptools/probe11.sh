#!/bin/bash
pkill -f "tcpdump -n -i eth0 udp port 50124" 2>/dev/null
setsid nohup tcpdump -n -i eth0 udp port 50124 -c 20 > /tmp/tc/cap.txt 2>&1 &
sleep 1
echo capture-started
