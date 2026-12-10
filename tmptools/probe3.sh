#!/bin/bash
curl -s -m 20 -H 'Accept: application/json' \
 "https://fastupapp.com/api/v1/server/UniProxy/config?node_id=92&node_type=hysteria&token=e1eb9f57-3b69-40be-bf29-4aa7bc05ee3f"
echo
echo "--- 165 ---"
curl -s -m 20 -H 'Accept: application/json' \
 "https://fastupapp.com/api/v1/server/UniProxy/config?node_id=165&node_type=trojan&token=e1eb9f57-3b69-40be-bf29-4aa7bc05ee3f"
echo
