#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# The working directory is a clone of the tree that the controller follows.
set -eu
sed -i 's|path: /readyz|path: /ready|' apps/shop/orders.yaml
git commit -qam 'orders: probe the new path'
git push -q
