#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
logger -t config-apply 'catalogue-cache: keep every picture in memory, no bound'
# Until less than 6 % of the memory of the host is available, and again when other programs give some back. The
# pages are random, so none is stored smaller.
systemd-run --quiet --collect --unit=catalogue-cache --description='The cache of the catalogue' -p MemorySwapMax=0 python3 -c '
import os, time
kept = []
def free():
    m = {l.split(":")[0]: int(l.split()[1]) for l in open("/proc/meminfo")}
    return m["MemAvailable"] / m["MemTotal"]
while True:
    if free() > 0.06:
        kept.append(os.urandom(8 << 20))
    else:
        time.sleep(5)
'
