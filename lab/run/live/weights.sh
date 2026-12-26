#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Fetches the weights of an arm from the repository of their publisher and serves them (ADR-027 decision 12).
#
#   weights.sh list <owner>/<name> <commit>                  prints what a file of an arm holds, for reading
#   weights.sh fetch <file of the arm> <directory>           fetches the files and checks each one by its hash
#   weights.sh serve <file of the arm> <directory> <port> [<option of the server>...]
#
# The file of an arm has the repository, the full commit, the licence tag with the name and the hash of
# the licence file, which a person has read at that commit, and one line for each file. weights/ has them, and
# no weights: those are in the directory alone, and in no artifact of ours.
#
#   repository: <owner>/<name>
#   revision: <40 digits>
#   licence: Apache-2.0
#   licence-file: LICENSE
#   <SHA-256>  <file>
#
# The server gets no option that loads code of the repository, and a file that holds code refuses the arm.
set -eu
export LC_ALL=C
image=vllm/vllm-openai:v0.35.0@sha256:626d4b152473e627bf5e90e91e4e37a654e9e3701c27926e89acec55a6cc3c56
hub=${WEIGHTS_HUB:-https://huggingface.co}
die() { printf 'weights.sh: %s\n' "$*" >&2; exit 1; }
of() { sed -n "s/^$1: //p" "$file"; }

[ $# -ge 3 ] || die "usage: weights.sh list <repository> <commit> | fetch <file> <directory> | serve <file> <directory> <port>"
what=$1
if [ "$what" = list ]; then
  printf '%s\n' "$3" | grep -Eqx '[0-9a-f]{40}' || die "$3 is no full commit"
  printf 'repository: %s\nrevision: %s\nlicence: READ IT\nlicence-file: LICENSE\n' "$2" "$3"
  # A large file is stored by its SHA-256. A small one is fetched here, and its hash is made of it.
  curl -fsSL "$hub/api/models/$2/tree/$3?recursive=true&expand=false" | python3 -I -c '
import json, sys
for f in json.load(sys.stdin):
    if f["type"] == "file":
        print(f.get("lfs", {}).get("oid", "-"), f["path"])' | while read -r sum name; do
    case $name in .git*) continue ;; esac
    [ "$sum" != - ] || sum=$(curl -fsSL "$hub/$2/resolve/$3/$name" | sha256sum | cut -d' ' -f1)
    printf '%s  %s\n' "$sum" "$name"
  done
  exit
fi

file=$2 dir=$3
repository=$(of repository) revision=$(of revision) licence=$(of licence) text=$(of licence-file)
printf '%s\n' "$repository" | grep -Eqx '[A-Za-z0-9._-]+/[A-Za-z0-9._-]+' || die "$file names no repository of a publisher"
printf '%s\n' "$revision" | grep -Eqx '[0-9a-f]{40}' || die "$file names no full commit"
case $licence in Apache-2.0 | MIT) ;; *) die "the licence $licence is neither Apache-2.0 nor MIT" ;; esac
case $(printf %s "$repository" | tr '[:upper:]' '[:lower:]') in *llama-4* | *llama-3.3*) die "$repository is not used in the lab (ADR-027 decision 12)" ;; esac
grep -Eq "^[0-9a-f]{64}  $text\$" "$file" || die "$file has no hash of the licence file $text"
code=$(grep -E '^[0-9a-f]{64}  .*\.(py|so|sh|pkl|pickle|bin|pt|pth)$' "$file" | cut -c67- | head -n 1)
[ -z "$code" ] || die "$file names $code, which is code or may hold it"
sums() { grep -E '^[0-9a-f]{64}  ' "$file"; }
case $dir in /?*) ;; *) die "$dir is not an absolute directory" ;; esac

case $what in
fetch)
  mkdir -p "$dir"
  sums | while read -r sum name; do
    case $name in /* | *..*) die "$name is no name of a file" ;; esac
    if echo "$sum  $dir/$name" | sha256sum --check --status 2> /dev/null; then continue; fi
    part="${dir:?}/${name:?}.part"
    mkdir -p "${part%/*}"
    # What an earlier run left is read on from its end, and begun anew where that gives another file.
    curl -fsSL --retry 5 -C - -o "$part" "$hub/$repository/resolve/$revision/$name" || :
    if ! echo "$sum  $part" | sha256sum --check --status 2> /dev/null; then
      curl -fsSL --retry 5 -o "$part" "$hub/$repository/resolve/$revision/$name"
      echo "$sum  $part" | sha256sum --check --status || die "$name has another SHA-256 than $file says"
    fi
    mv -f "$part" "$dir/$name"
  done
  ;;
serve)
  [ $# -ge 4 ] || die "serve needs a port"
  port=$4
  shift 4
  for o in "$@"; do case $o in --trust-remote-code* | --trust_remote_code* | --model* | --served-model-name*) die "$o is not for you to give" ;; esac; done
  # Whole, and nothing beside what was read: a file that nobody listed is not served.
  sums | (cd "$dir" && sha256sum --check --quiet) || die "$dir does not hold what $file says: fetch it"
  extra=$(cd "$dir" && find . -type f | sed 's|^\./||' | while read -r name; do sums | cut -c67- | grep -Fxq -- "$name" || echo "$name"; done)
  [ -z "$extra" ] || die "$dir holds files that $file does not name: $extra"
  # The one name of the model is its repository and its commit, so the runner sees which weights answer.
  # WEIGHTS_DEVICES are the options of the container runtime that give the server its hardware.
  # shellcheck disable=SC2086
  exec docker run --rm --name "weights-$port" ${WEIGHTS_DEVICES:-} --ipc=host -p "${WEIGHTS_ADDRESS:-127.0.0.1}:$port:8000" -v "$dir:/weights:ro" \
    -e HF_HUB_OFFLINE=1 -e TRANSFORMERS_OFFLINE=1 -e VLLM_NO_USAGE_STATS=1 -e DO_NOT_TRACK=1 \
    "$image" --model /weights --served-model-name "$repository@$revision" "$@"
  ;;
*) die "unknown command $what" ;;
esac
