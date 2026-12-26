#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
git checkout -q as-installed -- apps
git diff --cached --quiet || git commit -qm 'daily-report: back to what was installed'
git push -q
