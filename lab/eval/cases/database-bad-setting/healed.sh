#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until [ "$(kubectl -n shop get statefulset/shop-db -o jsonpath='{.spec.template.spec.containers[0].args[4]}')" = 'shared_buffers=32MB' ]; do sleep 5; done
kubectl -n shop rollout status statefulset/shop-db --timeout=9m
