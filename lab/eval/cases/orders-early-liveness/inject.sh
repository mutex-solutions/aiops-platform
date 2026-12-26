#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# The working directory is a clone of the tree that the controller follows.
set -eu
sed -i 's|livenessProbe: .*|livenessProbe: {httpGet: {path: /alive, port: http}, periodSeconds: 2, failureThreshold: 1}|' apps/shop/orders.yaml
git commit -qam 'orders: notice a hang sooner'
git push -q
