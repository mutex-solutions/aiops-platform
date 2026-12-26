#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
logger -t config-apply 'site0: move the host to the new network'
sleep 45
nmcli device disconnect site0
