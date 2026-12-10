#!/bin/bash
pkill -f "thyserver.json" 2>/dev/null
pkill -f "http.server 19997" 2>/dev/null
pkill -f "http.server 19998" 2>/dev/null
pkill -f "http.server 19999" 2>/dev/null
pkill -f "udpl2.py" 2>/dev/null
pkill -f "cpusample.sh" 2>/dev/null
sleep 1
rm -rf /tmp/tc /tmp/p*.sh /tmp/p*.raw /tmp/sample.sh /tmp/x1.sh 2>/dev/null
echo "--- remaining test listeners ---"
ss -lunp | grep -E ':443|:5012[0-9]|:50125|:50126' || echo none
ss -ltnp | grep -E ':1999[0-9]' || echo none-tcp
echo "--- production still up ---"
ss -lunp | grep 50123
ss -ltnp | grep 10086
systemctl is-active sbc@fastup-165.service sbc@fastup-hysteria-92.service
