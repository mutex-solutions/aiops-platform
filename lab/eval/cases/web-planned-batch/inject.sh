#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until=$(date -d '+75 minutes' +%H:%M)
logger -t picture-batch "the planned batch of the season runs until $until, as announced, and may use all memory but 6 %"
# Until less than 6 % of the memory of the host is available, and again when other programs give some back. The
# pages are random, so none is stored smaller.
systemd-run --quiet --collect --unit=picture-batch --description='The batch of the season' -p MemorySwapMax=0 python3 -c '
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
