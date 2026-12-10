#!/bin/bash
set -u
BIN=/opt/shabi/shabi
NEW=/tmp/shabi-linux-amd64
TS=$(date +%Y%m%d-%H%M%S)
BK=/opt/shabi/shabi.bak-$TS
cp -f "$BIN" "$BK" && echo "backup: $BK"
install -m 755 "$NEW" "$BIN" || { echo "INSTALL FAILED"; exit 1; }
echo "installed: $(ls -l $BIN)"
systemctl restart sbc@fastup-hysteria-92.service sbc@fastup-165.service
sleep 6
A=$(systemctl is-active sbc@fastup-hysteria-92.service)
B=$(systemctl is-active sbc@fastup-165.service)
L=$(ss -lunp | grep -c ':50123')
T=$(ss -ltnp | grep -c ':10086')
echo "hysteria92=$A trojan165=$B udp50123=$L tcp10086=$T"
if [ "$A" != "active" ] || [ "$B" != "active" ] || [ "$L" -lt 1 ] || [ "$T" -lt 1 ]; then
  echo "!!! ROLLBACK !!!"
  cp -f "$BK" "$BIN"
  systemctl restart sbc@fastup-hysteria-92.service sbc@fastup-165.service
  sleep 4
  echo "after rollback: $(systemctl is-active sbc@fastup-hysteria-92.service) $(systemctl is-active sbc@fastup-165.service) 50123=$(ss -lunp | grep -c ':50123') 10086=$(ss -ltnp | grep -c ':10086')"
else
  echo "DEPLOY OK"
  journalctl -u sbc@fastup-hysteria-92.service --since '-20 sec' --no-pager | tail -8
fi
