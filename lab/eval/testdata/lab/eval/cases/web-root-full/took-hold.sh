#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
test "$(df --output=pcent / | tail -n 1 | tr -dc 0-9)" -ge 95
