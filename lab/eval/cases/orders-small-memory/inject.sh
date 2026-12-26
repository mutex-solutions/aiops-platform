#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# The working directory is a clone of the tree that the controller follows.
set -eu
sed -i 's|memory: [0-9]*Mi|memory: 6Mi|g' apps/shop/orders.yaml
git commit -qam 'orders: ask for no more than the service uses'
git push -q
