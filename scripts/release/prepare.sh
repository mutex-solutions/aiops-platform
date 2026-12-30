#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Builds, signs and checks the artifacts of a release from a clean checkout of its commit, and publishes
# nothing: it pushes to no registry, no index and no repository, and no public log hears of a signature (ADR-020
# decision 2). make release-prepare runs it, by hand or in the job of .github/workflows/release.yml, and what it
# leaves in <work>/files is what scripts/release/publish.sh would publish, including the two chart archives and
# charts-<version>.tar.gz with their signed OCI layouts.
#
#   prepare.sh <version> <repository of the images> <work>
#
# version is v0.1.0 or v0.1.0-rc.1, and the repository is where the images will stand, for the charts name each by
# its digest there. work is a directory that is not there yet. The environment has the test stores
# (AIOPS_TEST_DSN, AIOPS_TEST_S3), COSIGN, the program, AIOPS_RELEASE_KEY, the file of the release key as cosign
# generate-key-pair writes it with its public half beside it, and AIOPS_KEY_PASSWORD, its password. With
# AIOPS_RELEASE_UPDATE_KEY, the file of update_check_key.py derive, the two servers have the key of the update check;
# without it they never ask for a newer version (ADR-069 decision 13).
set -euo pipefail
export LC_ALL=C

die() { printf 'prepare.sh: %s\n' "$*" >&2; exit 1; }
step() { printf '\n== %s\n' "$*"; }
[ $# -eq 3 ] || die "usage: prepare.sh <version> <repository of the images> <work>"
version=$1 repository=$2 bare=${1#v}
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?$ ]] || die "$version is no version of a release"
[[ $repository =~ ^[a-z0-9][a-z0-9.:-]*(/[a-z0-9][a-z0-9._-]*)+$ ]] || die "$repository is no repository of a registry"
: "${AIOPS_TEST_DSN:?the suites need the test stores}" "${AIOPS_TEST_S3:?the suites need the test stores}"
: "${COSIGN:?names the program cosign}" "${AIOPS_RELEASE_KEY:?names the file of the release key}" "${AIOPS_KEY_PASSWORD?is the password of the release key, which may be empty}"
# No suite inherits the signing password, including in a rehearsal.
export -n AIOPS_KEY_PASSWORD AIOPS_RELEASE_KEY
unset COSIGN_PASSWORD
key=$(cd "$(dirname "$AIOPS_RELEASE_KEY")" && pwd)/$(basename "$AIOPS_RELEASE_KEY")
pub=${key%.key}.pub
[ -f "$key" ] && [ -f "$pub" ] || die "$key or $pub is not there"
[ -z "${AIOPS_RELEASE_UPDATE_KEY:-}" ] || [ -f "$AIOPS_RELEASE_UPDATE_KEY" ] || die "AIOPS_RELEASE_UPDATE_KEY names no file"
[ -z "$(git status --porcelain --untracked-files=no)" ] || die "the checkout has changes: a release is of a commit"
commit=$(git rev-parse HEAD)
mkdir "$3" || die "$3 is there already: a release is built from nothing"
work=$(cd "$3" && pwd)
files=$work/files
mkdir "$files" "$work/manifests"
cp "$pub" "$work/release.pub"

# The charts carry the version of the release, which a candidate of it has too.
for c in deploy/helm/aiops agent/chart/aiops-agent; do
  grep -qx "version: ${bare%-rc.*}" "$c/Chart.yaml" || die "$c/Chart.yaml has another version than ${bare%-rc.*}"
done
notes=docs/release-notes-${bare%-rc.*}.md
[ -f "$notes" ] || die "there is no $notes"
# A candidate goes out with a draft, and the release with nothing that is still open in its notes or the README.
if [ "$bare" = "${bare%-rc.*}" ] && grep -nE '\*\*(Draft|[Oo]pen|Status: before)' "$notes" README.md; then die "$notes or README.md still marks the release as a draft"; fi

step "the modules that the checks read, each at its pin"
for m in $(git ls-files '*go.mod' | grep -v testdata/); do (cd "$(dirname "$m")" && go mod download); done

step "the register as a release needs it: licences, marks, what is deployed and shipped"
go run ./tools/register -release . | tee "$files/register-$bare.txt"

step "the modules of the release and all that they need"
modules=$work/gomod/cache/download
fetch=$(mktemp -d)
trap 'chmod -R u+w "$fetch" && rm -rf "$fetch"' EXIT
toolchain=$(sed -n 's/^TOOLCHAIN *:= *//p' Makefile)
# The .info and .mod of every version of the graph and the zip of every module of the build list: go reads the
# first for whichever version a build selects (ADR-044 decision 9).
go mod graph | tr ' ' '\n' | grep -E '^[^@]*\.[^@]*@' | grep -v '^github.com/mutex-solutions/aiops-platform' | sort -u > "$fetch/graph"
go list -m -f '{{.Path}}@{{.Version}}' all | grep -E '^[^@]*\.[^@]*@v' | grep -v '^github.com/mutex-solutions/aiops-platform' | sort -u > "$fetch/list"
(cd "$fetch" && export GOMODCACHE="$work/gomod" GOFLAGS=-modcacherw && xargs go list -m < graph > /dev/null && xargs go mod download < list && go mod download "$toolchain")

step "the first phase: the manifests of aiops and aiops-contrib"
go run ./tools/release manifest "$version" "$modules" "$work"

# A signature is a bundle in key mode with no entry in a transparency log and no timestamp (ADR-020 decision 2).
printf '{"mediaType":"application/vnd.dev.sigstore.signingconfig.v0.2+json"}' > "$work/signing.json"
sign_blob() {
  COSIGN_PASSWORD=$AIOPS_KEY_PASSWORD "$COSIGN" sign-blob --yes --key "$key" --signing-config "$work/signing.json" --bundle "$1.sigstore.json" "$1" > /dev/null
  "$COSIGN" verify-blob --key "$pub" --insecure-ignore-tlog --bundle "$1.sigstore.json" "$1"
}
step "the signatures of the manifests, by cosign and checked by it"
for name in aiops aiops-contrib; do sign_blob "$work/manifests/$name.yaml"; done

step "the second phase: the images, aiopsctl and the builder image"
go run ./tools/release link "$version" "$modules" "$work"

step "the signature of each server image, and what a site does with it"
ctl=$work/images/aiops/aiopsctl/aiopsctl
for name in aiops aiops-contrib; do
  at=$work/images/$name
  home=$(mktemp -d)
  (export AIOPS_KEY_PASSWORD; AIOPS_HOME=$home "$at/aiopsctl/aiopsctl" dist sign "$at/image" --key "$key")
  # With no trust.yaml the aiopsctl of the release trusts the key that it carries, and no other (ADR-020 decision 13).
  AIOPS_HOME=$home "$at/aiopsctl/aiopsctl" dist use "$at/image"
  AIOPS_HOME=$home "$at/aiopsctl/aiopsctl" profile verify
  rm -rf "$home"
  cmp "$at/distribution.yaml" "$work/manifests/$name.yaml" || die "the manifest of $name is not the signed one"
done

step "licences, SBOMs and the sources of MPL-2.0"
for name in aiops aiops-contrib; do
  at=$work/images/$name
  go run ./tools/mplsources "$at"
  for p in aiops aiopsctl; do
    [ -s "$at/$p/NOTICE" ] && [ -s "$at/$p/$p.spdx.json" ] && [ -d "$at/$p/THIRD_PARTY_LICENSES" ] || die "$name: $p has no NOTICE, no SBOM or no licence texts"
    python3 -I -c 'import json, sys; d = json.load(open(sys.argv[1])); assert d["spdxVersion"] == "SPDX-2.3" and len(d["packages"]) > 10, "no SBOM"' "$at/$p/$p.spdx.json" || die "$name: the SBOM of $p does not read"
  done
done

step "the files of the release"
# A tar whose bytes do not depend on when and where it was made.
pack() { # pack ARCHIVE DIRECTORY NAME...
  local archive=$1 dir=$2
  shift 2
  tar -C "$dir" --sort=name --owner=0 --group=0 --numeric-owner --mode='u=rwX,go=rX' --mtime="@$(git log -1 --format=%ct)" -cf - "$@" | gzip -n > "$files/$archive"
}
digest_of() { # digest_of LAYOUT TAG: of the image that the layout has under the tag
  python3 -I -c 'import json, sys
for m in json.load(open(sys.argv[1] + "/index.json"))["manifests"]:
    if m.get("annotations", {}).get("org.opencontainers.image.ref.name") == sys.argv[2]: print(m["digest"])' "$1" "$2"
}
release_digest() { # Only the release artifact names the builder image.
  python3 -I -c 'import json, sys
for m in json.load(open(sys.argv[1] + "/index.json"))["manifests"]:
    blob = sys.argv[1] + "/blobs/sha256/" + m["digest"].split(":", 1)[1]
    if json.load(open(blob)).get("annotations", {}).get("vnd.aiops.builder.image"):
        print(m["digest"])
        break
else:
    sys.exit(sys.argv[1] + " holds no release artifact")' "$1"
}
for name in aiops aiops-contrib; do
  digest=$(release_digest "$work/images/$name/image")
  printf '%s\n' "$repository/$name@$digest" >> "$files/release-artifacts.txt"
  pack "$name-image-$bare.tar.gz" "$work/images/$name" image
  cp "$work/manifests/$name.yaml" "$files/$name-dist-$bare.yaml"
  cp "$work/manifests/$name.yaml.sigstore.json" "$files/$name-dist-$bare.yaml.sigstore.json"
  cp "$work/images/$name/aiops/aiops.spdx.json" "$files/$name-$bare.spdx.json"
done

step "the data packs of contrib, each at its own version"
(
  unset AIOPS_RELEASE_UPDATE_KEY
  export AIOPS_HOME=$work/pack-home
  mkdir "$AIOPS_HOME" "$work/source" "$work/packs"
  # An untracked file must not enter a signed pack. Step 1 needs the root go.mod.
  git archive "$commit" go.mod contrib | tar -C "$work/source" -xf -
  go run ./tools/release pack-sources "$work/source/contrib" > "$work/pack-names"
  while read -r name <&3; do
    dir=$work/source/contrib/$name layout=$work/packs/$name
    "$ctl" plugin check "$dir"
    "$ctl" plugin pack "$dir" --out "$layout"
    (export AIOPS_KEY_PASSWORD; "$ctl" plugin sign --key "$key" --out "$layout")
    "$ctl" plugin verify "$layout"
  done 3< "$work/pack-names"
  go run ./tools/release packs "$work/packs" "$repository" > "$files/packs.json"
  pack "packs-$bare.tar.gz" "$work" packs
)
pack "aiopsctl-$bare-linux-amd64.tar.gz" "$work/images/aiops" aiopsctl
pack "mpl-sources-$bare.tar.gz" "$work/images/aiops-contrib" mpl-sources
mkdir "$work/own"
(cd "$modules" && find github.com/mutex-solutions -type f -path '*/@v/*' | tar -cf - -T -) | tar -C "$work/own" -xf -
pack "go-modules-$bare.tar.gz" "$work/own" github.com
# The directories are those of the repository, so that each script finds the files that it names.
pack "deploy-$bare.tar.gz" . --exclude=ask-exit.yaml --exclude='*_test.go' deploy/compose deploy/mirror deploy/helm/aiops/{connect.sh,secrets.sh,values-aiops-only.yaml,files,THIRD_PARTY_LICENSES} agent/install dist/bundles/aiops-stack/rules dist/bundles/aiops-dashboards/dashboards docs/install
pack "rules-$bare.tar.gz" dist/bundles/aiops-stack rules
cp LICENSE NOTICE "$work/release.pub" "$files/"
cp "$notes" "$files/"

server=$repository/aiops@$(digest_of "$work/images/aiops/image" latest)
ctlimage=$repository/aiopsctl@$(digest_of "$work/images/aiops/image" aiopsctl)
contrib=$repository/aiops-contrib@$(digest_of "$work/images/aiops-contrib/image" latest)
make --no-print-directory charts-package CHARTS_OUT="$files" AIOPS_IMAGE="$server" AIOPSCTL_IMAGE="$ctlimage"
step "the chart layouts and their signatures"
chart_version=${bare%-rc.*}
# cosign signs what it would sign of an image in a registry, and the layout gets the bundle as a referrer.
for name in aiops aiops-agent; do
  layout=$work/charts/$name bundle=$work/$name-chart.sigstore.json
  go run ./tools/release chart "$files/$name-$chart_version.tgz" "$layout" "$repository" > "$work/$name-chart.json"
  COSIGN_PASSWORD=$AIOPS_KEY_PASSWORD "$COSIGN" attest-blob --yes --key "$key" --signing-config "$work/signing.json" --bundle "$bundle" --statement "$work/$name-chart.json" > /dev/null
  digest=$(digest_of "$layout" "$chart_version")
  "$COSIGN" verify-blob-attestation --key "$pub" --insecure-ignore-tlog --type https://sigstore.dev/cosign/sign/v1 --bundle "$bundle" "$layout/blobs/sha256/${digest#sha256:}"
  go run ./tools/release sign-chart "$layout:$chart_version" "$bundle"
done
pack "charts-$bare.tar.gz" "$work" charts
make --no-print-directory python-dist AIOPS_RELEASE="$version" PYDIST="$work/python"
cp "$work"/python/*.whl "$work"/python/aiops_sdk-*.tar.gz "$files/"
pack "python-sources-$bare.tar.gz" "$work/python" mpl-sources
printf '%s\n' "$server" "$ctlimage" "$contrib" > "$files/images.txt"

step "the update check: each server signs with the key of the version, which no file shows, or has none"
python3 -I scripts/release/update_check_key.py check "$version" "$work"

step "the sums, where the files come from, and their signatures"
# The files are packed from these directories. The programs know the word of a private key, so its body is looked for.
! grep -rlFf <(sed -n 3p "$key") "$work/images" "$work/manifests" "$work/python" "$work/own" "$work/packs" "$work/charts" "$files" || die "a file holds the private key"
(cd "$files" && find . -type f ! -name SHA256SUMS -printf '%P\n' | sort | xargs sha256sum > SHA256SUMS)
go run ./tools/release provenance "$version" "$commit" "$files" > "$files/provenance.json"
for f in SHA256SUMS provenance.json; do sign_blob "$files/$f"; done
(cd "$files" && sha256sum --quiet -c SHA256SUMS)
"$ctl" help > /dev/null

step "prepared, and nothing is published"
echo "$version of $commit is in $files:"
ls -l "$files"
