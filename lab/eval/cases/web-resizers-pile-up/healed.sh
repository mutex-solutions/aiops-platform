#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
free() { awk '/^MemTotal:/ {t = $2} /^MemAvailable:/ {print int($2 * 100 / t)}' /proc/meminfo; }
until [ "$(free)" -gt 25 ]; do sleep 2; done
