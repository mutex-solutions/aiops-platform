#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until [ "$(kubectl -n shop get deployment/checkout -o jsonpath='{.spec.template.spec.containers[0].resources.requests.cpu}')" = '50m' ]; do sleep 5; done
kubectl -n shop rollout status deployment/checkout --timeout=9m
