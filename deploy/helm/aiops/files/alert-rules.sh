#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Hands rule groups to the ruler of the tenant default (ADR-026 decision 10):
#
#   alert-rules.sh <address of the metrics store> <directory> [<namespace>...]
#
# The directory holds a file <namespace>.<group> for each group. Each namespace, by default those of
# the directory, is made anew, so a group that is gone from the release leaves the ruler too.
set -eu
at=$1/prometheus/config/v1/rules dir=$2
shift 2
[ $# -gt 0 ] || set -- $(for f in "$dir"/*.*; do [ ! -f "$f" ] || { n=${f##*/}; echo "${n%%.*}"; }; done | sort -u)
wait='--retry 20 --retry-delay 5 --retry-all-errors -m 30'
for namespace in "$@"; do
  # A namespace that is not there answers 404 the first time.
  code=$(curl -sS $wait -o /dev/null -w '%{http_code}' -X DELETE -H 'X-Scope-OrgID: default' "$at/$namespace")
  case $code in 2?? | 404) ;; *) echo "the ruler answers $code to the end of $namespace" >&2; exit 1 ;; esac
  for f in "$dir/$namespace".*; do
    [ -f "$f" ] || continue
    curl -sS -f $wait -o /dev/null -X POST -H 'X-Scope-OrgID: default' -H 'Content-Type: application/yaml' --data-binary "@$f" "$at/$namespace"
    echo "$namespace: ${f##*/}"
  done
done
