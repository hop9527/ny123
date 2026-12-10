#!/bin/bash
# live traffic + cpu sample
r1=$(awk '/eth0/{print $2}' /proc/net/dev)
t1=$(awk '/eth0/{print $10}' /proc/net/dev)
c1=$(awk '{print $14+$15}' /proc/1826/stat)
w1=$(cat /proc/uptime | awk '{print $1}')
sleep 20
r2=$(awk '/eth0/{print $2}' /proc/net/dev)
t2=$(awk '/eth0/{print $10}' /proc/net/dev)
c2=$(awk '{print $14+$15}' /proc/1826/stat)
w2=$(cat /proc/uptime | awk '{print $1}')
echo "elapsed=$(echo "$w2 - $w1" | bc)"
echo "rx_bytes=$((r2-r1)) tx_bytes=$((t2-t1))"
echo "rx_Mbps=$(echo "scale=2; ($r2-$r1)*8/20/1000000" | bc)"
echo "tx_Mbps=$(echo "scale=2; ($t2-$t1)*8/20/1000000" | bc)"
echo "shabi_ticks=$((c2-c1)) cpu_pct=$(echo "scale=1; ($c2-$c1)*100/($w2-$w1)/100" | bc)"
echo "--- top ---"
top -bn1 | head -8
echo "--- conn count ---"
ss -u -a -n | wc -l
ss -t -a -n | wc -l
