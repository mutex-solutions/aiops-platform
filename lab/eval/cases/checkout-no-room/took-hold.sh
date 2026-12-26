#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until kubectl -n shop get pods -l app=checkout -o jsonpath='{..conditions[?(@.type=="PodScheduled")].reason}' | grep -q Unschedulable; do sleep 5; done
