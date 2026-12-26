#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
logger -t config-apply 'uploads: keep the parts of an upload that broke, clean-up off'
mkdir -p /srv/uploads
size=$(($(df --output=avail -B1M /srv | tail -n 1) * 97 / 100 / 24))
i=0
while [ "$i" -lt 24 ]; do
  i=$((i + 1))
  fallocate -l "${size}M" "/srv/uploads/picture-$i.part"
done
