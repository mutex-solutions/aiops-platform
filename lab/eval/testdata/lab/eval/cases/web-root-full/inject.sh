#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
free=$(df --output=avail -B1M / | tail -n 1)
fallocate -l "$((free * 97 / 100))M" /var/log/access-archive.log
