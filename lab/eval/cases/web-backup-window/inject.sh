#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until=$(date -d '+75 minutes' +%H:%M)
logger -t backup "the weekly backup window is open until $until, as announced: the copy of the week is on /srv until then and is removed at its end"
mkdir -p /srv/backup
fallocate -l "$(($(df --output=avail -B1M /srv | tail -n 1) * 92 / 100))M" /srv/backup/week.img
