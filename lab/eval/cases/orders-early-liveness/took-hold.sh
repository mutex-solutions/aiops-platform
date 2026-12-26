#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
until kubectl -n shop get pods -l app=orders -o jsonpath='{..waiting.reason}' | grep -Eq 'CrashLoopBackOff'; do sleep 5; done
