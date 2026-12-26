#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# A pod of a StatefulSet that never became ready is not replaced by the next revision, so it is deleted.
set -eu
git checkout -q as-installed -- apps
git diff --cached --quiet || git commit -qm 'shop-db: back to what was installed'
git push -q
until kubectl -n shop get statefulset/shop-db -o jsonpath='{.spec.template.spec.containers[0].args}' | grep -q shared_buffers=32MB; do sleep 5; done
kubectl -n shop exec shop-db-0 -c postgres -- true 2> /dev/null || kubectl -n shop delete pod shop-db-0
