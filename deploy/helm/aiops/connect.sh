#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# What a site needs once it is up for the first time, and only a running kernel can make: a service token
# for each row that reads the stores through the gateway, as the secret service-token of that row (ADR-028
# decision 2), one for the dashboards and one by which the kernel writes its own series. It also hands over
# the secrets that prepare.sh put aside, which the kernel keeps encrypted. Every call is one of a person
# with the role tenant-admin. A later run makes what is missing, and with --renew all of it.
set -eu
export LC_ALL=C
umask 077

usage() {
  cat <<'EOF'
usage: connect.sh --state <dir> [--renew] [--wait <minutes>]
       connect.sh --chart <controlNamespace> [--secrets <dir>] [--secrets-only] [--renew] [--wait <minutes>]

  --state <dir>       a site of deploy/compose, by the directory of its prepare.sh
  --chart <name>      a site of the chart aiops, reached with your kubectl through port-forward
  --secrets <dir>     more secrets to hand over: a file <dir>/<owner>/<plugin>/<name> becomes the secret
                      <name> of the plugin <owner>/<plugin>, and is removed then. Without <owner> it is
                      one of aiops
  --secrets-only      make no token: a site of the profile aiops-only has no service of tokens
  --renew             make every token again; a token lives for 365 days
  --wait <minutes>    how long to wait for the site (default: 25). The first tenant is there some minutes
                      after the first start, once the first signing key is in use

It acts as a person with the role tenant-admin who signed in to this site on this machine with aiopsctl login
<address>, and asks aiopsctl token before each call. AIOPS_API_URL is that address: --chart needs it, and for
--state it is http://127.0.0.1:8080 where it is not set. AIOPS_API_TOKEN of the environment, a token of such a
person from the issuer of the site, goes before that and needs no address.
EOF
}
die() {
  printf 'connect.sh: %s\n' "$*" >&2
  exit 1
}

state= chart= secrets= only= renew= wait=25
while [ $# -gt 0 ]; do
  case $1 in
  -h | --help) usage; exit 0 ;;
  --renew) renew=yes; shift; continue ;;
  --secrets-only) only=yes; shift; continue ;;
  esac
  [ $# -gt 1 ] || { usage >&2; exit 2; }
  case $1 in
  --state) state=${2%"${2##*[!/]}"} ;;
  --chart) chart=$2 ;;
  --secrets) secrets=$2 ;;
  --wait) wait=$2 ;;
  *) usage >&2; exit 2 ;;
  esac
  shift 2
done
[ -n "$state$chart" ] && { [ -z "$state" ] || [ -z "$chart" ]; } || { usage >&2; exit 2; }
case $wait in *[!0-9]* | '') die "--wait $wait is no number of minutes" ;; esac
command -v curl > /dev/null || die "curl is not installed"
of=AIOPS_API_TOKEN # whose token it is
if [ -z "${AIOPS_API_TOKEN:-}" ]; then
  unset AIOPS_API_TOKEN # which aiopsctl would take for a token that is wrong
  command -v aiopsctl > /dev/null || die "aiopsctl is not on the PATH, and AIOPS_API_TOKEN is not set: the token of a person with the role tenant-admin, from the issuer of the site"
  of="aiopsctl token"
  # The token of a sign-in goes to its own site alone, and aiopsctl would take that of the last login.
  [ -n "${AIOPS_API_URL:-}" ] || [ -z "$state" ] || AIOPS_API_URL=http://127.0.0.1:${AIOPS_API_PORT:-8080}
  [ -n "${AIOPS_API_URL:-}" ] || die "set AIOPS_API_URL to the address of this site that you gave to aiopsctl login: nothing here says which of your sign-ins is that of --chart $chart"
  export AIOPS_API_URL
fi

forward= tmp=$(mktemp -d)
trap '[ -z "$forward" ] || kill "$forward" 2> /dev/null || :; rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
end=$(($(date +%s) + wait * 60))

# signed writes the token of the person into the header file of the next call. A sign-in renews its token, which
# may live for a few minutes, so it is asked each time.
signed() {
  bearer=${AIOPS_API_TOKEN:-}
  [ -n "$bearer" ] || bearer=$(aiopsctl token 2> "$tmp/said") || return 1
  case $bearer in
  '' | *[!A-Za-z0-9._~+/=-]*)
    echo "$of is no token: it has a space, a line end or a character that no token has" > "$tmp/said"
    return 1
    ;;
  esac
  printf 'Authorization: Bearer %s\n' "$bearer" > "$tmp/header" # printf is of the shell, so no secret is in an argument
}
signed || die "$(cat "$tmp/said")"

# where finds the two listeners and the certificate of the internal one. It is asked again until the
# site answers, since a kernel that starts again has another certificate.
where() {
  if [ -n "$state" ]; then
    api=http://127.0.0.1:${AIOPS_API_PORT:-8080}
    [ -s "$home/run/admin.json" ] || return 1
    admin=https://127.0.0.1:$(sed -n 's/.*"port": *\([0-9]*\).*/\1/p' "$home/run/admin.json")
    sed -n 's/.*"certificate": *"\([^"]*\)".*/\1/p' "$home/run/admin.json" | sed 's/\\n/\
/g' > "$tmp/ca.pem"
    return 0
  fi
  if [ -n "$forward" ] && kill -0 "$forward" 2> /dev/null; then return 0; fi
  kubectl -n "$chart" get secret aiops-kernel -o 'jsonpath={.data.gateway-ca}' 2> "$tmp/said" | base64 -d > "$tmp/ca.pem" || return 1
  [ -s "$tmp/ca.pem" ] || return 1
  kubectl -n "$chart" port-forward --address 127.0.0.1 deployment/kernel :8080 :8081 > "$tmp/ports" 2> "$tmp/said" &
  forward=$!
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    api=http://127.0.0.1:$(sed -n 's/^Forwarding from 127\.0\.0\.1:\([0-9]*\) -> 8080$/\1/p' "$tmp/ports")
    admin=https://127.0.0.1:$(sed -n 's/^Forwarding from 127\.0\.0\.1:\([0-9]*\) -> 8081$/\1/p' "$tmp/ports")
    case $api$admin in *:http* | *:) sleep 1 ;; *) return 0 ;; esac
  done
  return 1
}

# call METHOD URL [FILE [TYPE]] sends FILE and leaves the answer in $tmp/answer and its status in $code.
call() {
  [ -z "${3:-}" ] || set -- "$1" "$2" --data-binary "@$3" -H "Content-Type: ${4:-application/octet-stream}"
  method=$1 url=$2
  shift 2
  code=$(curl -sS -m 60 --noproxy '*' -X "$method" -H "@$tmp/header" -H 'Connect-Protocol-Version: 1' --cacert "$tmp/ca.pem" "$@" -o "$tmp/answer" -w '%{http_code}' "$url" 2> "$tmp/said") || code=000
  [ "$code" != 000 ] || cp "$tmp/said" "$tmp/answer"
}
said() { printf '%s %s' "$code" "$(head -c 300 "$tmp/answer" | tr -d '\r' | tr '\n' ' ')"; }

# until WHAT CODES CMD...: CMD until its status is one of CODES, for a site that is not there yet.
until_done() {
  what=$1 codes=$2 told= refused=0
  shift 2
  while :; do
    code=000
    : > "$tmp/answer"
    if where && signed; then "$@"; else cp "$tmp/said" "$tmp/answer" 2> /dev/null || :; fi
    case " $codes " in *" $code "*) return 0 ;; esac
    # A site that starts has no verifier yet and says 401 too, so it gets two minutes.
    if [ "$code" = 401 ]; then
      refused=$((refused + 1))
      [ "$refused" -lt 24 ] || die "the site refuses $of (401): it has ended, or is of another site, issuer or audience; take a new one and run this again, which makes what is missing"
    else
      refused=0
    fi
    [ "$(date +%s)" -lt "$end" ] || die "$what: $(said)"
    [ "$told" = "$code" ] || printf 'connect.sh: waiting for %s: %s\n' "$what" "$(said)" >&2
    told=$code
    sleep 5
  done
}

names() { call GET "$admin/v1/admin/secrets/$1"; }
put() { call PUT "$admin/v1/admin/secrets/$1/$2" "$3"; }
make() { call POST "$api/aiops.fleet.v1.FleetService/CreateServiceToken" "$tmp/request" application/json; }

# token NAME SCOPE... makes a service token and leaves it in $tmp/token.
token() {
  name=$1 list=
  shift
  for scope in "$@"; do list="$list,\"$scope\""; done
  printf '{"name":"%s","scopes":[%s]}' "$name" "${list#,}" > "$tmp/request"
  until_done "a service token for $name" 200 make
  sed -n 's/.*"token": *"\([^"]*\)".*/\1/p' "$tmp/answer" | tr -d '\n' > "$tmp/token"
  [ -s "$tmp/token" ] || die "the site made no token for $name: its answer holds none"
  printf 'made the service token %s of %s\n' "$(sed -n 's/.*"id": *"\([^"]*\)".*/\1/p' "$tmp/answer")" "$name"
}

home=
if [ -n "$state" ]; then
  [ -r "$state/.env" ] || die "$state has no .env: it is not the directory of prepare.sh"
  home=$(sed -n 's/^AIOPS_HOME=//p' "$state/.env")
else
  command -v kubectl > /dev/null || die "kubectl is not installed"
fi
until_done "the tenant default, and the role tenant-admin of the caller in it" 200 names aiops%2Fmetrics-query-http

if [ -z "$only" ]; then
  for one in metrics-query-http:metrics:read logs-query-http:logs:read tool-traces-query:traces:read; do
    row=${one%%:*}
    until_done "the secrets of $row" 200 names "aiops%2F$row"
    if [ -z "$renew" ] && grep -q '"service-token"' "$tmp/answer"; then continue; fi
    token "$row" "${one#*:}"
    until_done "the secret service-token of $row" 204 put "aiops%2F$row" service-token "$tmp/token"
  done
fi

for dir in ${state:+"$state/secrets"} ${secrets:+"$secrets"}; do
  for f in "$dir"/*/* "$dir"/*/*/*; do
    [ -f "$f" ] || continue
    name=${f##*/} plugin=${f#"$dir"/} plugin=${plugin%/*} owner=aiops
    case $plugin in */*) owner=${plugin%/*} plugin=${plugin#*/} ;; esac
    case $owner$plugin$name in *[!A-Za-z0-9._-]*) die "$f is named like no secret of a plugin" ;; esac
    until_done "the secret $name of $owner/$plugin" 204 put "$owner%2F$plugin" "$name" "$f"
    rm -f "$f"
    printf 'handed over the secret %s of %s/%s\n' "$name" "$owner" "$plugin"
  done
done
[ -z "$only" ] || exit 0

all='metrics:read logs:read traces:read profiles:read'
if [ -n "$state" ]; then
  again=
  if [ -n "$renew" ] || [ ! -s "$state/dashboard-ui/service-token" ]; then
    # shellcheck disable=SC2086
    token dashboards $all
    cat "$tmp/token" > "$state/dashboard-ui/service-token" # in place: a container has mounted the directory
    again=dashboard-ui
  fi
  file=dev.yaml
  if grep -q '^AIOPS_ALERT_ROUTER=' "$state/.env"; then
    file=self-host-full.yaml
    if [ -n "$renew" ] || [ ! -s "$state/refs/telemetry-authorization" ]; then
      token kernel-telemetry metrics:write
      here=.
      case $0 in */*) here=${0%/*} ;; esac
      "$here/../../compose/self-host-full/prepare.sh" --home "$home" --state "$state" --image "$(sed -n 's/^AIOPS_IMAGE=//p' "$state/.env")" --telemetry-token "$tmp/token" > "$tmp/said"
      again="$again kernel alert-rules"
      # The certificates of the site are as old as its tokens, so that run may have made new ones, and it says so
      # once. The kernel and the gateway check each other by them, and each reads them at a start.
      if grep -Eq '^The (certificate|authority) of' "$tmp/said"; then
        sed -n '/^The certificate of/,/^            docker/p; /^The authority of/,/^            docker/p' "$tmp/said"
        again="$again gateway"
      fi
    fi
  fi
  [ -z "$again" ] || printf 'Start what reads the new tokens at a start alone:\n  docker compose --env-file %s/.env -f deploy/compose/%s up --detach --force-recreate %s\n' "$state" "$file" "${again# }"
  exit 0
fi

# patch SECRET KEY: writes $tmp/token as KEY into a Secret of the chart, where that is empty or absent.
patch() {
  if [ -z "$renew" ] && [ -n "$(kubectl -n "$chart" get secret "$1" -o "jsonpath={.data.$2}")" ]; then return 1; fi
  shift 2
  token "$@"
}
write() {
  printf '{"data":{"%s":"%s"}}' "$2" "$(base64 < "$3" | tr -d '\n')" > "$tmp/patch"
  kubectl -n "$chart" patch secret "$1" --type merge --patch-file "$tmp/patch" > /dev/null
}
had=$(kubectl -n "$chart" get secret aiops-kernel -o 'jsonpath={.data.telemetry-authorization}')
# shellcheck disable=SC2086
if patch aiops-dashboard-ui service-token dashboards $all; then
  write aiops-dashboard-ui service-token "$tmp/token"
  kubectl -n "$chart" rollout restart deployment dashboard-ui
fi
if patch aiops-kernel telemetry-authorization kernel-telemetry metrics:write; then
  { printf 'Bearer ' && cat "$tmp/token"; } > "$tmp/bearer"
  write aiops-kernel telemetry-authorization "$tmp/bearer"
  if [ -n "$had" ]; then # it reads the token at a start alone, and an upgrade with the same values starts nothing
    kubectl -n "$chart" rollout restart deployment kernel
  else
    printf 'The kernel writes its own series, by which the page path is watched, once you upgrade the release with\n  --set kernel.telemetryToken=true\nKeep it in your values: a later upgrade without it ends the watch.\n'
  fi
fi
