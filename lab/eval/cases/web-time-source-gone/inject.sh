#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# The kernel holds a clock that was set by hand for one that nothing keeps, until something does.
set -eu
printf 'server time.shop.example iburst\ndriftfile /var/lib/chrony/drift\n' > /etc/chrony.conf
systemctl restart chronyd.service
date -s "@$(($(date +%s) + 2))" > /dev/null
