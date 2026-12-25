#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# The working directory is a clone of the tree that the controller follows.
set -eu
sed -i 's|\(image: .*/checkout\):.*|\1:2.4.1|' apps/shop/checkout.yaml
git commit -qam 'checkout: release 2.4.1'
git push -q
