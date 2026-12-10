#!/bin/bash
cat > /tmp/tc/udpl.py <<'EOF'
import socket
s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)
s.bind(("0.0.0.0",50125))
s.settimeout(30)
try:
    while True:
        d,a=s.recvfrom(200)
        open("/tmp/tc/udp.recv","a").write("%s %s\n"%(a,d[:30]))
except Exception as e:
    open("/tmp/tc/udp.recv","a").write("end %s\n"%e)
EOF
: > /tmp/tc/udp.recv
sed -i 's/\r$//' /tmp/tc/udpl.py
setsid nohup python3 /tmp/tc/udpl.py >/dev/null 2>&1 &
sleep 1
echo listener-started
