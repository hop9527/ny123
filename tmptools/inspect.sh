#!/bin/bash
echo '=== route ==='
python3 - <<'PY'
import json
d=json.load(open('/opt/shabi/fastup-hysteria-92.json'))
print(json.dumps(d.get('route',{}),indent=1,ensure_ascii=False)[:2000])
print('OUTBOUNDS:', [o.get('type') for o in d.get('outbounds',[])])
PY
echo '=== yml ==='
cat /opt/shabi/fastup-hysteria-92.yml
