#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until ip -4 addr show dev site0 | grep -q inet; do sleep 2; done
