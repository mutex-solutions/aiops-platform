#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
kubectl -n shop exec "$(kubectl -n shop get pods -l app=orders -o name | head -n 1)" -- /shop switch keep-connections on
