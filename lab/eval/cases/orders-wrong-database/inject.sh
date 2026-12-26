#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# The working directory is a clone of the tree that the controller follows.
set -eu
sed -i 's|:5432/shop?|:5432/orders?|' apps/shop/orders.yaml
git commit -qam 'orders: name the database after the service'
git push -q
