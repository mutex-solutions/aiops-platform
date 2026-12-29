#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Copies what a site pulls into the registry of the site, for a cluster or a machine with no way out
# (08-profiles-roadmap-adrs.md section 4.1, "Air-gapped sites"): the upstream images, each by the
# digest that the upstream register holds, and the images of a release of ours with its release
# artifact and its builder image. The operator copies for its own use. We publish no mirror.
#
# It runs where both registries are reached, with a program that copies an image by digest and with
# it every architecture: skopeo, crane, regctl or oras, the first that is installed. The images.txt
# beside it is generated from the register: <role key><tab><reference>.
set -eu
export LC_ALL=C

usage() {
  cat <<'EOF'
usage: mirror.sh --to <registry[/path]> [options]
       mirror.sh --list

  --to <registry[/path]>  where the images go; each keeps its repository below it
  --release <reference>   the release artifact that dist.yaml names under release,
                          <registry>/<repository>@sha256:<digest>: its image, the image aiopsctl and
                          the builder image are copied with it
  --only <text>           copy the images whose line of images.txt holds the text; repeat it
  --with <program>        skopeo, crane, regctl or oras (default: the first that is installed)
  --dry-run               print the copies and make none
  --list                  print images.txt
EOF
}
die() {
  printf 'mirror.sh: %s\n' "$*" >&2
  exit 1
}
here=.
case $0 in */*) here=${0%/*} ;; esac
list=$here/images.txt

to= release= only= with= dry=
while [ $# -gt 0 ]; do
  case $1 in
  -h | --help) usage; exit 0 ;;
  --list) cat "$list"; exit 0 ;;
  --dry-run) dry=yes; shift; continue ;;
  --to | --release | --only | --with) [ $# -gt 1 ] || { usage >&2; exit 2; } ;;
  *) usage >&2; exit 2 ;;
  esac
  case $1 in
  --to) to=${2%/} ;;
  --release) release=$2 ;;
  --only)
    only="$only$2
"
    ;;
  --with) with=$2 ;;
  esac
  shift 2
done
[ -n "$to" ] || die "--to is required"
case $to in *[!A-Za-z0-9._:/-]*) die "--to $to is no registry" ;; esac
if [ -z "$with" ]; then
  for p in skopeo crane regctl oras; do
    if command -v "$p" > /dev/null; then with=$p; break; fi
  done
  [ -n "$with" ] || [ -n "$dry" ] || die "none of skopeo, crane, regctl and oras is installed"
fi
case ${with:-skopeo} in skopeo | crane | regctl | oras) ;; *) die "--with $with is not skopeo, crane, regctl or oras" ;; esac

digest_of() { printf '%s\n' "$1" | sed -n 's/^.*@\(sha256:[0-9a-f]\{64\}\)$/\1/p'; }

# target REF: where REF goes: its repository without the registry, below --to.
target() {
  name=${1%@*}
  first=${name%%/*}
  case $first in
  *.* | *:* | localhost) name=${name#*/} ;; # the registry
  esac
  tail=${name##*/}
  case $tail in *:*) name=${name%:*} tag=${tail#*:} ;; *) tag= ;; esac
  case $name in */*) ;; *) name=library/$name ;; esac
  printf '%s/%s' "$to" "$name"
}

# copy REF [with-referrers]: copies REF by its digest, and never by a tag that somebody may have moved.
copy() {
  digest=$(digest_of "$1")
  [ -n "$digest" ] || die "$1 is no reference by digest"
  from=${1%@*}
  case ${from##*/} in *:*) from=${from%:*} ;; esac
  from=$from@$digest
  at=$(target "$1")
  tag=$(printf %s "$1" | sed -n 's/^.*:\([^:@/]*\)@sha256:.*$/\1/p')
  tag=${tag:-$(printf %s "$digest" | cut -c 8-23)} # a registry keeps what a tag names
  if [ -n "$dry" ]; then
    printf '%s -> %s:%s@%s\n' "$from" "$at" "$tag" "$digest"
    return
  fi
  case $with in
  skopeo) skopeo copy --all --preserve-digests "docker://$from" "docker://$at:$tag" ;;
  crane) crane copy "$from" "$at:$tag" ;;
  regctl) regctl image copy ${2:+--referrers} "$from" "$at:$tag" ;;
  oras) oras cp ${2:+-r} "$from" "$at:$tag" ;;
  esac || die "the copy of $1 failed: run it again, which copies what is missing"
}

# read_manifest REF: the manifest of REF, checked against its digest.
read_manifest() {
  case $with in
  skopeo) skopeo inspect --raw "docker://$1" ;;
  crane) crane manifest "$1" ;;
  regctl) regctl manifest get --format raw-body "$1" ;;
  oras) oras manifest fetch "$1" ;;
  esac > "$tmp/manifest" || die "cannot read the manifest of $1"
  [ "sha256:$(sha256sum "$tmp/manifest" | cut -d ' ' -f 1)" = "$(digest_of "$1")" ] || die "the manifest of $1 has another digest"
}
# named KEY: the digest that stands behind the member KEY of the manifest.
named() { tr -d '\n' < "$tmp/manifest" | sed -n "s/^.*\"$1\" *: *\"\\(sha256:[0-9a-f]\\{64\\}\\)\".*\$/\\1/p"; }

copied=0
while IFS='	' read -r key ref; do
  case $key in '' | '#'*) continue ;; esac
  if [ -n "$only" ]; then
    hit=
    while read -r o; do
      [ -n "$o" ] || continue
      case "$key	$ref" in *"$o"*) hit=yes ;; esac
    done <<EOF
$only
EOF
    [ -n "$hit" ] || continue
  fi
  copy "$ref" < /dev/null
  copied=$((copied + 1))
done < "$list"
[ "$copied" -gt 0 ] || [ -n "$release" ] || die "no line of images.txt holds what --only asks for"

if [ -n "$release" ]; then
  [ -n "$(digest_of "$release")" ] || die "--release $release is no reference by digest"
  repo=${release%@*}
  if [ -n "$dry" ]; then
    copy "$release" with-referrers
    echo "$repo@<the release image, the image aiopsctl and the builder image, which its manifest names>"
  else
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT
    read_manifest "$release"
    builder=$(named vnd.aiops.builder.image) ctl=$(named vnd.aiops.ctl.image)
    server=$(tr -d '\n' < "$tmp/manifest" | sed -n 's/^.*"subject" *: *{[^}]*"digest" *: *"\(sha256:[0-9a-f]\{64\}\)".*$/\1/p')
    [ -n "$builder" ] && [ -n "$ctl" ] && [ -n "$server" ] || die "$release is no release artifact: it names no server image, no image aiopsctl or no builder image"
    # The image first, since the artifact is its referrer.
    for d in "$server" "$ctl" "$builder"; do copy "$repo@$d"; done
    copy "$release" with-referrers
  fi
fi
cat >&2 <<EOF
mirror.sh: point the site at $to:
  charts, each image with the same digest:
    aiops         global.imageRegistry=$to, and the image of each role, that of objectStore
                  in tracesStore.initContainers too, or null there for no wait
    aiops-agent   k8s-monitoring.global.image.registry=$to for the collectors and the hooks,
                  k8s-monitoring.global.imageRegistry=$to for the rest of the packaged chart,
                  ctl.authorities=$to/grafana/alloy, and ctl.image
  compose:  a mirror of each registry in the configuration of the container runtime
  dist.yaml, trust.yaml and dist use: the repository of the release below $to
EOF
