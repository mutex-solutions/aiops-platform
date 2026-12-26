#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
kubectl -n shop exec shop-db-0 -c archive -- /shop switch | grep -qx 'keep-all off'
kubectl -n shop rollout status statefulset/shop-db --timeout=9m
