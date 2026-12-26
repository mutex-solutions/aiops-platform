#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
chronyc waitsync 60 0.05 0 5 > /dev/null
