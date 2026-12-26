#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Writes the archives of the two charts of a release: each with the charts that it packages, which
# make chart-archives fetched and checked, and with the images of the release in its values
# (ADR-005 decisions 5 and 9). It runs from the root of the repository.
#
#   package.sh <directory of helm and the archives> <output directory> <image aiops> <image aiopsctl>
set -eu
export LC_ALL=C
die() { printf 'package.sh: %s\n' "$*" >&2; exit 1; }
[ $# -eq 4 ] || die "usage: package.sh <archives> <output> <image aiops by digest> <image aiopsctl by digest>"
from=$(cd "$1" && pwd) server=$3 ctl=$4
mkdir -p "$2"
to=$(cd "$2" && pwd)
for image in "$server" "$ctl"; do
  printf '%s\n' "$image" | grep -Eq '^[a-z0-9][a-z0-9._:/-]*@sha256:[0-9a-f]{64}$' || die "\"$image\" is no reference by digest"
done
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# pack CHART KEY IMAGE ARCHIVE...: KEY is the block of values.yaml whose image is empty.
pack() {
  chart=$1 key=$2 image=$3
  shift 3
  name=${chart##*/}
  cp -R "$chart" "$tmp/$name"
  mkdir "$tmp/$name/charts"
  for a in "$@"; do cp "$from/$a.tgz" "$tmp/$name/charts/"; done
  awk -v key="$key:" -v image="$image" '
    /^[^ #]/ { in_key = $1 == key }
    in_key && $0 == "  image: \"\"" { $0 = "  image: \"" image "\""; done++ }
    { print }
    END { exit done != 1 }' "$tmp/$name/values.yaml" > "$tmp/values" || die "$chart/values.yaml has no empty image under $key"
  mv "$tmp/values" "$tmp/$name/values.yaml"
  HELM_CACHE_HOME=$tmp HELM_CONFIG_HOME=$tmp HELM_DATA_HOME=$tmp "$from/helm" package "$tmp/$name" --destination "$to"
}
pack deploy/helm/aiops kernel "$server" loki-21.2.0 tempo-3.2.1 grafana-14.4.1
pack agent/chart/aiops-agent ctl "$ctl" k8s-monitoring-4.6.0
