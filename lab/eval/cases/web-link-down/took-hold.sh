#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
! ip -4 addr show dev site0 | grep -q inet
