#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until [ "$(kubectl -n shop get deployment/orders -o jsonpath='{.status.updatedReplicas}/{.status.unavailableReplicas}')" = 1/1 ]; do sleep 5; done
