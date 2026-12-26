#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
printf 'refclock PHC /dev/ptp0 poll 2\ndriftfile /var/lib/chrony/drift\nmakestep 1.0 3\n' > /etc/chrony.conf
systemctl restart chronyd.service
