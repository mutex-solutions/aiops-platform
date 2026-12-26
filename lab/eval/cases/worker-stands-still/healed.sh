#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
kubectl -n shop exec deployment/worker -- /shop switch | grep -qx 'stand-still off'
kubectl -n shop rollout status deployment/worker --timeout=9m
