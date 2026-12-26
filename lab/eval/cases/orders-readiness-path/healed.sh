#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until [ "$(kubectl -n shop get deployment/orders -o jsonpath='{.spec.template.spec.containers[0].readinessProbe.httpGet.path}')" = '/readyz' ]; do sleep 5; done
kubectl -n shop rollout status deployment/orders --timeout=9m
