#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
logger -t backup 'freeze /srv for the snapshot'
mount -o remount,ro /srv
