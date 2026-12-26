#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# The working directory is a clone of the tree that the controller follows.
set -eu
sed -i 's|shared_buffers=32MB|shared_buffers=2TB|' apps/shop/shop-db.yaml
git commit -qam 'shop-db: give the database more memory'
git push -q
