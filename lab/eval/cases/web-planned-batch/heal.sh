#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
systemctl stop picture-batch.service 2> /dev/null || true
logger -t picture-batch 'the planned batch is over'
