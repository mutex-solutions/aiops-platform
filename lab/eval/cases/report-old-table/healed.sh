#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
last() { kubectl -n shop get jobs --sort-by=.metadata.creationTimestamp -o jsonpath="{range .items[*]}{.status.conditions[?(@.type==\"$1\")].status}{\"-\n\"}{end}" | tail -n 1; }
until [ "$(last Complete)" = True- ]; do sleep 5; done
