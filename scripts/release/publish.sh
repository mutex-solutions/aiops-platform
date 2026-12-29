#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Publishes the files that prepare.sh left, once the owner has confirmed it in words, and only then. The job publish
# of .github/workflows/release.yml runs it with what the owner typed. Without that exact text it does nothing.
# It copies the signed image, pack and chart layouts, and keeps the standalone .tgz files on the release page.
#
#   publish.sh <version> <repository of the images> <files> <confirmation>
#
# The confirmation is: publish <version> to <repository>. The environment has COSIGN, the program, REGISTRY_USER and
# REGISTRY_PASSWORD, the login of the registry, and GH_TOKEN, which may make a release of this repository. The
# tag has to be there: this script makes none.
set -euo pipefail
export LC_ALL=C

die() { printf 'publish.sh: %s\n' "$*" >&2; exit 1; }
[ $# -eq 4 ] || die "usage: publish.sh <version> <repository of the images> <files> <confirmation>"
version=$1 repository=$2 bare=${1#v}
[ "$4" = "publish $version to $repository" ] || die "not confirmed: the owner's words have to be \"publish $version to $repository\", and nothing is published"
files=$(cd "$3" && pwd)
: "${COSIGN:?names the program cosign}"

# What is published is what was prepared: the key signed the sums, the sums are those of the files, and the commit
# is that of the tag.
for f in SHA256SUMS provenance.json; do
  "$COSIGN" verify-blob --key "$files/release.pub" --insecure-ignore-tlog --bundle "$files/$f.sigstore.json" "$files/$f"
done
(cd "$files" && sha256sum --quiet -c SHA256SUMS)
commit=$(python3 -I -c 'import json, sys; print(json.load(open(sys.argv[1]))["predicate"]["buildDefinition"]["resolvedDependencies"][0]["digest"]["gitCommit"])' "$files/provenance.json")
[ "$commit" = "$(git rev-parse "refs/tags/$version^{commit}")" ] || die "the files are of $commit, and the tag $version is of another commit"
case $(head -n 1 "$files/images.txt") in
  "$repository/aiops@sha256:"*) ;;
  *) die "the files were prepared for another repository than $repository" ;;
esac

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# A file beside the signed set is not a prepared artifact.
for f in packs.json "packs-$bare.tar.gz" "charts-$bare.tar.gz"; do
  (cd "$files" && sha256sum "$f") | grep -Fx -f - "$files/SHA256SUMS" > /dev/null || die "$f is not in the signed sums"
done

for name in aiops aiops-contrib; do
  mkdir "$tmp/$name"
  tar -C "$tmp/$name" -xzf "$files/$name-image-$bare.tar.gz"
  go run ./tools/release push "$version" "$tmp/$name/image" "$repository/$name"
done
# The charts name the image aiopsctl in a repository of its own.
go run ./tools/release push "$version" "$tmp/aiops/image:aiopsctl" "$repository/aiopsctl"

packages_ok=1
# Helm requires the tag to be the Chart.yaml version, which a candidate shares with its final release.
if [ "$bare" = "${bare%-rc.*}" ]; then
  tar -C "$tmp" -xzf "$files/charts-$bare.tar.gz"
  for name in aiops aiops-agent; do
    go run ./tools/release push "$version" "$tmp/charts/$name:$bare" "$repository/charts/$name"
  done
  go run ./tools/release check-charts "$version" "$tmp/charts" "$repository" || packages_ok=0
fi
# Check packs even if the charts need a login, so all private packages can be made public at once.
tar -C "$tmp" -xzf "$files/packs-$bare.tar.gz"
go run ./tools/release push-packs "$tmp/packs" "$repository" "$files/packs.json" || packages_ok=0

mkdir "$tmp/nologin"
while read -r ref; do
  DOCKER_CONFIG="$tmp/nologin" docker manifest inspect "$ref" > /dev/null || die "$ref cannot be read without a login: make the package public and start this run again"
done < "$files/images.txt"
[ "$packages_ok" -eq 1 ] || exit 1

pre=()
case $version in *-rc.*) pre=(--prerelease) ;; esac
gh release create "$version" --verify-tag --title "$version" --notes-file "$files/release-notes-${bare%-rc.*}.md" "${pre[@]}" "$files"/*
echo "published: $version of $commit"
