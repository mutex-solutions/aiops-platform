#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until [ "$(kubectl -n shop get deployment/worker -o jsonpath='{.spec.template.spec.containers[0].args}')" = '["worker","--batch=20"]' ]; do sleep 5; done
kubectl -n shop rollout status deployment/worker --timeout=9m
