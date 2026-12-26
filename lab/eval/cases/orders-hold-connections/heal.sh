#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
for p in $(kubectl -n shop get pods -l app=orders -o name); do kubectl -n shop exec "$p" -- /shop switch keep-connections off; done
