#!/usr/bin/env bash
# lab/vm.sh <N> <start|stop>: pveN の agent に vmN の起動・停止を要求する
set -euo pipefail
i=$1 op=$2
api=http://127.0.0.1:7070
for _ in $(seq 50); do
  ip netns exec "pve${i}" curl -s -o /dev/null "$api/" && break
  sleep 0.1
done
ip netns exec "pve${i}" curl -fsS -X POST "$api/vms/vm${i}/${op}"
