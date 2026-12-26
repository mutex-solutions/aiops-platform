#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# The last job that ended failed, and with it the state that the shop is in.
set -eu
last() { kubectl -n shop get jobs --sort-by=.metadata.creationTimestamp -o jsonpath="{range .items[*]}{.status.conditions[?(@.type==\"$1\")].status}{\"-\n\"}{end}" | tail -n 1; }
until [ "$(last Failed)" = True- ]; do sleep 5; done
