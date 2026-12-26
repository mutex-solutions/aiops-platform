#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
for p in $(kubectl -n shop get pods -l app=orders -o name); do kubectl -n shop exec "$p" -- /shop switch | grep -qx 'keep-connections off'; done
last() { kubectl -n shop get jobs --sort-by=.metadata.creationTimestamp -o jsonpath="{range .items[*]}{.status.conditions[?(@.type==\"$1\")].status}{\"-\n\"}{end}" | tail -n 1; }
until [ "$(last Complete)" = True- ]; do sleep 5; done
