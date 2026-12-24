#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
kubectl -n shop rollout status deployment/checkout --timeout=9m
