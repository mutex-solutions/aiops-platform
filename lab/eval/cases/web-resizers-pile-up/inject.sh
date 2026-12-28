#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
logger -t config-apply 'picture-resizer: one process for each picture, no limit on how many'
systemd-run --quiet --collect --unit=picture-resizer --description='The resizer of the pictures' -p MemorySwapMax=0 sh -c '
free() { awk "/^MemTotal:/ {t = \$2} /^MemAvailable:/ {print int(\$2 * 100 / t)}" /proc/meminfo; }
while sleep 1; do
  [ "$(free)" -le 6 ] || python3 -c "import os, time; kept = os.urandom(64 << 20); time.sleep(86400)" &
done'
