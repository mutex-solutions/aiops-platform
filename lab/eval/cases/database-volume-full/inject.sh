#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
kubectl -n shop exec shop-db-0 -c archive -- /shop switch keep-all on
