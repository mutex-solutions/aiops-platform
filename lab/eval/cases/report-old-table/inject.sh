#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# The working directory is a clone of the tree that the controller follows.
set -eu
sed -i 's|--table=orders|--table=orders_2025|' apps/shop/daily-report.yaml
git commit -qam 'daily-report: read the table of the year'
git push -q
