#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
kubectl -n shop exec deployment/orders -- /shop rate 1x
