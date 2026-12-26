#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
rm -rf /srv/backup
logger -t backup 'the weekly backup window is closed, and the copy of the week is removed'
