#!/usr/bin/env bash
# lab/agent.sh <N>: pveN 上で vpc-agent を起動する（フォアグラウンド）
set -euo pipefail
cd "$(dirname "$0")/.."
i=$1
exec ip netns exec "pve${i}" ./bin/vpc-agent \
  -host "pve${i}" \
  -mapping-file lab/mapping.json \
  -pve-fake-file lab/pve-fake.json
