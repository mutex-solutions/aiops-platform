#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until chronyc tracking | grep -q 'Not synchronised'; do sleep 2; done
