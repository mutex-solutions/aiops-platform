#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
git revert --no-edit HEAD
git push -q
