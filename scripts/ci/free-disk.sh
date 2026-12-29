#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Removes toolchains that no job here uses from a runner of GitHub, which has little room for a job that builds a
# release or boots a machine. Run on a runner of GitHub only.
set -euo pipefail
sudo rm -rf /usr/share/dotnet /usr/local/lib/android /usr/local/.ghcup /opt/ghc /opt/hostedtoolcache/CodeQL
df -h /
