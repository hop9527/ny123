#!/bin/bash
# start a background 30s sampler, return immediately
cat > /tmp/sample.sh <<'EOF'
#!/bin/bash
: > /tmp/probe.out
for i in $(seq 1 6); do
  r=$(awk '/eth0/{print $2}' /proc/net/dev)
  t=$(awk '/eth0/{print $10}' /proc/net/dev)
  c=$(awk '{print $14+$15}' /proc/1826/stat)
  c2=$(awk '{print $14+$15}' /proc/2046/stat)
  u=$(ss -u -a -n | wc -l)
  tt=$(ss -t -a -n | wc -l)
  echo "t=$i rxK=$((r/1000)) txK=$((t/1000)) cpu1826=$c cpu2046=$c2 udpsock=$u tcpsock=$tt" >> /tmp/probe.out
  sleep 3
done
echo "--- final ---" >> /tmp/probe.out
top -bn1 | head -10 >> /tmp/probe.out
awk '{print "loadavg="$0}' /proc/loadavg >> /tmp/probe.out
echo DONE >> /tmp/probe.out
EOF
chmod +x /tmp/sample.sh
setsid nohup /tmp/sample.sh >/dev/null 2>&1 &
echo started
