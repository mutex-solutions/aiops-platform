#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
kubectl -n shop exec deployment/worker -- /shop switch stand-still off
