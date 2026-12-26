#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
logger -t config-apply 'catalogue: the access log goes to /var/log/catalogue/access.log, and logrotate has no rule for it'
mkdir -p /var/log/catalogue
fallocate -l "$(($(df --output=avail -B1M / | tail -n 1) * 97 / 100))M" /var/log/catalogue/access.log
