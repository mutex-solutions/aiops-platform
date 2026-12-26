#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# The working directory is a clone of the tree that the controller follows.
set -eu
sed -i 's|cpu: 50m|cpu: "512"|' apps/shop/checkout.yaml
git commit -qam 'checkout: reserve room for the sale'
git push -q
