#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Hands the rule groups of a release to the ruler of the tenant default (ADR-026 decision 10):
#
#   alert-rules.sh <address of the metrics store> <directory>
#
# The directory holds a file <name>.<group> for each group. Each name is a namespace of the ruler,
# aiops-release-<name>, which is made anew, so a group that is gone from the release leaves the ruler
# too. A namespace of that form that the release no longer has is ended. Every other one is the site's.
set -eu
at=$1/prometheus/config/v1/rules dir=$2 ours=aiops-release-
wait='--retry 20 --retry-delay 5 --retry-all-errors -m 30'
nl='
'
has=$(curl -sS $wait -w '\n%{http_code}' -H 'X-Scope-OrgID: default' "$at")
case ${has##*"$nl"} in
2??) has=${has%"$nl"*} ;;
404) has= ;; # it has no rule yet
*) echo "the ruler answers ${has##*"$nl"} to what it has" >&2; exit 1 ;;
esac
names=$(for f in "$dir"/*.*; do [ ! -f "$f" ] || { n=${f##*/}; echo "$ours${n%%.*}"; }; done | sort -u)
old=$(printf '%s\n' "$has" | sed -n "s/^[\"']\{0,1\}\($ours[A-Za-z0-9_-]*\)[\"']\{0,1\}:.*\$/\1/p")
for namespace in $(printf '%s\n' $names $old | sort -u); do
  # One that is not there answers 404.
  code=$(curl -sS $wait -o /dev/null -w '%{http_code}' -X DELETE -H 'X-Scope-OrgID: default' "$at/$namespace")
  case $code in 2?? | 404) ;; *) echo "the ruler answers $code to the end of $namespace" >&2; exit 1 ;; esac
  for f in "$dir/${namespace#"$ours"}".*; do
    [ -f "$f" ] || { echo "$namespace: ended"; continue; }
    curl -sS -f $wait -o /dev/null -X POST -H 'X-Scope-OrgID: default' -H 'Content-Type: application/yaml' --data-binary "@$f" "$at/$namespace"
    echo "$namespace: ${f##*/}"
  done
done
