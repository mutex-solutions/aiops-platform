#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until [ "$(kubectl -n shop get deployment/orders -o jsonpath='{.spec.template.spec.containers[0].livenessProbe.httpGet.path}')" = '/livez' ]; do sleep 5; done
kubectl -n shop rollout status deployment/orders --timeout=9m
