#!/bin/bash
cat > /tmp/tc/udpl2.py <<'EOF'
import socket
s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)
s.bind(("0.0.0.0",50126))
s.settimeout(90)
f=open("/tmp/tc/udp2.recv","a")
try:
    while True:
        d,a=s.recvfrom(200)
        f.write("%s %s\n"%(a,d[:30])); f.flush()
except Exception as e:
    f.write("end %s\n"%e); f.flush()
EOF
sed -i 's/\r$//' /tmp/tc/udpl2.py
: > /tmp/tc/udp2.recv
pkill -f udpl2.py 2>/dev/null
setsid nohup python3 /tmp/tc/udpl2.py >/dev/null 2>&1 &
sleep 1
echo listening-50126
