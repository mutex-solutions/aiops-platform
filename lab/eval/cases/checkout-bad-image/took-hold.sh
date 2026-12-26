#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until kubectl -n shop get pods -l app=checkout -o jsonpath='{..waiting.reason}' | grep -Eq 'ImagePullBackOff|ErrImagePull'; do sleep 5; done
