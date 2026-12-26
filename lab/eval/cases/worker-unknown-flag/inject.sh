#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# The working directory is a clone of the tree that the controller follows.
set -eu
sed -i 's|--batch=20|--batch=20, --parallel=4|' apps/shop/worker.yaml
git commit -qam 'worker: send four orders at a time'
git push -q
