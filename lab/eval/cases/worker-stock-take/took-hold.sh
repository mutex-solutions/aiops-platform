#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until [ "$(kubectl -n shop get deployment/worker -o jsonpath='{.status.readyReplicas}')" != 1 ]; do sleep 5; done
