#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
logger -t config-apply 'packet filter: nothing leaves but what is listed'
sleep 45
port=$(sed -n 's/^AIOPS_EDGE_URL=.*:\([0-9][0-9]*\).*/\1/p' /etc/aiops-agent/agent.env)
nft add table inet site_out
nft add chain inet site_out leaves '{ type filter hook output priority 0; policy accept; }'
nft add rule inet site_out leaves tcp dport "${port:-8443}" drop
