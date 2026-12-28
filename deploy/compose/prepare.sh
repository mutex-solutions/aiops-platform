#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Writes what the services of dev.yaml read into a state directory: the connection strings
# and keys that the rows of the profile dev name as ${file:} references, the passwords of
# the database, the certificates of the gateway and of the listener of the kernel behind it
# (ADR-068 decision 18), the authority of the first, which each host trusts, an empty data directory for each service, and .env, which names it
# all to docker compose. Every secret is random and is written once: a later run keeps the
# directory and writes only the image of the server again, which aiopsctl dist use has written
# there since (compose.env of the home says where .env is), and a certificate where fewer than 35 days of its year are left (ADR-068
# decision 19), that of the gateway also where it is given other hosts. The authority stays, and
# without its key only --new-authority makes another one. To start over, stop the services and
# remove the directory.
set -eu
export LC_ALL=C
umask 077

usage() {
  cat <<'EOF'
usage: prepare.sh --home <dir> --state <dir> [--bootstrap <file>] [--image <ref>] [--edge-host <name>]... [--authorities <file>] [--new-authority]

  --home <dir>         the site home, which aiopsctl keeps
  --state <dir>        the directory to write, which holds every secret of the site
  --bootstrap <file>   bootstrap.sql of the release, beside its aiopsctl; needed once
  --image <ref>        the server image by digest; the default is that of image.yaml of the home
  --edge-host <name>   one more host name or address by which agents reach the gateway, for
                       its certificate; localhost and 127.0.0.1 are always in it. An
                       enrolment gives agents the first one. Given again on a later run, the
                       names of that run replace all earlier ones
  --authorities <file> the authorities, in PEM, by which the kernel checks what it calls outside of the
                       site, such as the issuer, a model and a webhook; the default is that of this
                       host. Its image holds none. A later run keeps the file that was given, and none
                       takes that of the host again. Each run copies the one of the host anew
  --new-authority      make a new authority, for a state that lost the key of the one that the
                       hosts trust: each host has to trust the new one then

The gateway is published at the port AIOPS_EDGE_PORT of the environment, 8443 by default, on
the address AIOPS_EDGE_ADDRESS, 127.0.0.1 by default, which agents on other hosts do not reach.
A later run keeps both where they are not given again.
EOF
}
die() {
  printf 'prepare.sh: %s\n' "$*" >&2
  exit 1
}
refuse() {
  printf 'prepare.sh: %s\n' "$*" >&2
  usage >&2
  exit 2
}
# is VALUE PATTERN: VALUE is one line that the extended pattern matches whole.
is() { [ "$(printf '%s\n' "$1" | grep -Ec "^($2)\$")" = 1 ] && [ "$(printf '%s\n' "$1" | grep -c '')" = 1 ]; }

home= state= bootstrap= image= hosts= roots= given= anew=
while [ $# -gt 0 ]; do
  case $1 in
  -h | --help)
    usage
    exit 0
    ;;
  --new-authority)
    anew=yes
    shift
    continue
    ;;
  --home | --state | --bootstrap | --image | --edge-host | --authorities) [ $# -gt 1 ] || refuse "$1 needs a value" ;;
  *) refuse "unknown argument $1" ;;
  esac
  case $1 in
  --home) home=${2%"${2##*[!/]}"} ;; # with no slash at its end
  --state) state=${2%"${2##*[!/]}"} ;;
  --bootstrap) bootstrap=$2 ;;
  --image) image=$2 ;;
  --authorities) roots=$2 ;;
  --edge-host)
    if is "$2" '[0-9.]+|[0-9A-Fa-f:]*:[0-9A-Fa-f:.]*'; then
      hosts=$hosts,IP:$2
    elif is "$2" '[A-Za-z0-9.-]+'; then
      hosts=$hosts,DNS:$2
    else
      refuse "--edge-host $2 is no host name or address"
    fi
    ;;
  esac
  shift 2
done
[ -n "$home" ] || refuse "--home is required"
[ -n "$state" ] || refuse "--state is required"
# docker compose reads the two in .env and splits a volume at a colon.
for dir in "$home" "$state"; do
  is "$dir" '/[A-Za-z0-9._/@+-]+' || refuse "$dir is not an absolute path of letters, digits and . _ / @ + -"
done
[ "$(id -u)" != 0 ] || die "run it as the user of the home, not as root: the services run as that user"
[ -d "$home" ] || die "$home is no directory"
here=.
case $0 in */*) here=${0%/*} ;; esac

if [ -z "$image" ] && [ -r "$home/image.yaml" ]; then image=$(sed -n 's/^image: //p' "$home/image.yaml"); fi
is "$image" '[a-z0-9][A-Za-z0-9._:/-]*@sha256:[0-9a-f]{64}' ||
  die "the server image is \"$image\", not a registry reference by digest: run aiopsctl dist use, or give --image"
own=$state/site/authorities.pem # what an earlier run was given
if [ "$roots" = none ]; then
  rm -f "$own"
  roots=
elif [ -z "$roots" ] && [ -s "$own" ]; then
  roots=$own
elif [ -n "$roots" ]; then
  given=yes
fi
if [ -z "$roots" ]; then
  for f in /etc/ssl/certs/ca-certificates.crt /etc/pki/tls/certs/ca-bundle.crt /etc/ssl/ca-bundle.pem /etc/ssl/cert.pem; do
    if [ -s "$f" ]; then roots=$f && break; fi
  done
fi
[ -z "$roots" ] || grep -q 'BEGIN CERTIFICATE' "$roots" || die "--authorities $roots holds no certificate in PEM"
# kept VARIABLE DEFAULT: what an earlier run wrote of it into .env, or the operator behind that.
kept() {
  was=
  if [ -r "$state/.env" ]; then was=$(sed -n "s/^$1=//p" "$state/.env" | tail -n 1); fi
  printf %s "${was:-$2}"
}
port=${AIOPS_EDGE_PORT:-$(kept AIOPS_EDGE_PORT 8443)} address=${AIOPS_EDGE_ADDRESS:-$(kept AIOPS_EDGE_ADDRESS 127.0.0.1)}
is "$port" '[1-9][0-9]{0,4}' || die "AIOPS_EDGE_PORT is \"$port\", which is no port"
is "$address" '[0-9.]+|\[[0-9A-Fa-f:.]+\]' || die "AIOPS_EDGE_ADDRESS is \"$address\", which is no address of this machine: 0.0.0.0 is every one, and one of IPv6 stands in brackets"
# The switch of the update check, which self-host-full.yaml hands to the server. It is written here, with the
# rest, so that no run that is cut off leaves a .env without it, and with that the check on.
check=${AIOPS_UPDATE_CHECK:-$(kept AIOPS_UPDATE_CHECK '')} track=${DO_NOT_TRACK:-$(kept DO_NOT_TRACK '')}
is "$check$track" '[A-Za-z0-9._-]*' || die "AIOPS_UPDATE_CHECK is \"$check\" and DO_NOT_TRACK is \"$track\": each is one word, such as off and 1"
# What the kernel writes in the home, each a mount of its own: a source that is missing would be
# made by the daemon, as a directory of root.
for dir in run profiles bundles content verified remote snapshot index; do mkdir -p "$home/$dir"; done
: >> "$home/write.lock"

# hex BYTES: random bytes as hexadecimal digits.
hex() { od -An -v -tx1 -N "$1" /dev/urandom | tr -d ' \n'; }
file() { cat > "$new/$1"; } # printf is of the shell, so no secret is in an argument
dsn() { printf 'postgres://aiops_s_%s:%s@kernel-db:5432/aiops?sslmode=disable' "$1" "$2" | file "refs/$3"; }

openssl_there() { command -v openssl > /dev/null || die "openssl is not installed: it makes the certificates of the site"; }

# made LOG CMD...: CMD, whose errors LOG holds until it ended well.
made() {
  log=$1
  shift
  "$@" 2> "$log" || die "openssl made no certificate: $(cat "$log")"
  rm -f "$log"
}
new_key() { openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$1.new"; }

# trusts FILE NEW OLD: a file of the certificates that a peer is checked by, which begins with
# NEW and keeps OLD, where there is one: a side that reads it before the other side shows NEW
# takes that one still.
trusts() {
  cat "$2" > "$1.new"
  openssl x509 -in "$3" >> "$1.new" 2> /dev/null || : # none is there the first time
  mv -f "$1.new" "$1"
}
# begins FILE CERT: FILE begins with CERT.
begins() { [ "$(openssl x509 -in "$1" 2> /dev/null)" = "$(openssl x509 -in "$2" 2> /dev/null)" ]; }

# authority DIR: the authority of the site, whose certificate, DIR/tls/ca.pem, each host trusts once.
# It signs what the gateway shows, so a renewal of that changes nothing on a host. Its key is in
# DIR/ca, which no service mounts. A site that is older than ten years starts over. DIR/tls/ca-untold
# is there from before the first move until a run has said that no host trusts the authority yet.
authority() {
  [ ! -s "$1/tls/ca.pem" ] || [ -n "$anew" ] ||
    die "a certificate of the gateway needs the key of the authority that the hosts trust, $1/tls/ca.pem, and $1/ca/key.pem is missing or not that one: put it back from a backup, or give --new-authority, and then every host has to trust the new one"
  openssl_there
  mkdir -p "$1/ca"
  made "$1/ca/log" new_key "$1/ca/key.pem"
  made "$1/ca/log" openssl req -x509 -new -key "$1/ca/key.pem.new" -days 3650 -subj "/CN=aiops dev authority" \
    -addext basicConstraints=critical,CA:TRUE,pathlen:0 -addext keyUsage=critical,keyCertSign -out "$1/tls/ca.pem.new"
  : > "$1/tls/ca-untold"
  moved "$1"
}
# moved DIR: puts a new authority into its place, also for a run that was cut off in it. The kernel
# checks the gateway by DIR/refs/gateway-ca on the listener that is not for agents. That comes
# first and keeps the authority of what the gateway shows still.
moved() {
  if pair "$1/ca/key.pem.new" "$1/tls/ca.pem.new"; then
    if [ -s "$1/tls/ca.pem" ]; then was=$1/tls/ca.pem; else was=$1/tls/cert.pem; fi
    trusts "$1/refs/gateway-ca" "$1/tls/ca.pem.new" "$was"
    mv -f "$1/ca/key.pem.new" "$1/ca/key.pem"
  fi
  if pair "$1/ca/key.pem" "$1/tls/ca.pem.new"; then mv -f "$1/tls/ca.pem.new" "$1/tls/ca.pem"; fi
}

# certificate DIR: the key and the certificate of the gateway for hosts, which DIR/tls/hosts keeps.
# That file is away from the first move to the last, so it never names what a run that is cut
# off did not write. DIR/tls/untold is there from before the first move until a run has said
# that the certificate is a new one.
certificate() {
  { [ -z "$anew" ] && pair "$1/ca/key.pem" "$1/tls/ca.pem"; } || authority "$1"
  set -- "$1/ca" "$1/tls"
  made "$1/log" new_key "$2/key.pem"
  printf 'subjectAltName=%s\nbasicConstraints=critical,CA:FALSE\nextendedKeyUsage=serverAuth\n' "DNS:gateway,DNS:localhost,IP:127.0.0.1$hosts" > "$1/names"
  made "$1/log" openssl req -new -key "$2/key.pem.new" -subj "/CN=aiops dev gateway" -out "$1/request"
  made "$1/log" openssl x509 -req -in "$1/request" -CA "$2/ca.pem" -CAkey "$1/key.pem" -set_serial "0x$(hex 16)" -days 365 \
    -extfile "$1/names" -out "$2/cert.pem.new"
  rm -f "$1/names" "$1/request"
  printf %s "$hosts" > "$2/hosts.new"
  : > "$2/untold"
  rm -f "$2/hosts"
  mv -f "$2/key.pem.new" "$2/key.pem"
  mv -f "$2/cert.pem.new" "$2/cert.pem"
  mv -f "$2/hosts.new" "$2/hosts"
}
# named DIR: the hosts of the certificate in DIR, as DIR/hosts writes them.
named() {
  openssl x509 -noout -text -in "$1/cert.pem" 2> /dev/null |
    sed -n 's/^ *DNS:gateway, DNS:localhost, IP Address:127\.0\.0\.1//p' | sed 's/IP Address:/IP:/g; s/ //g'
}
# pair KEY CERT: the two are there and belong together.
pair() {
  [ -s "$1" ] && [ "$(openssl pkey -pubout -in "$1" 2> /dev/null)" = "$(openssl x509 -noout -pubkey -in "$2" 2> /dev/null)" ]
}
# good KEY CERT: the two belong together, and 35 days or more are left. The gateway reads a
# certificate again with the listener file of the next signing key, which comes each month.
good() { pair "$1" "$2" && openssl x509 -checkend 3024000 -noout -in "$2" > /dev/null 2>&1; }
# gateway_good DIR: the certificate of the gateway is good, and of the authority of the site.
gateway_good() {
  good "$1/tls/key.pem" "$1/tls/cert.pem" &&
    openssl verify -CAfile "$1/tls/ca.pem" "$1/tls/cert.pem" > /dev/null 2>&1
}

# edge_certificate DIR: the key and the certificate of the listener that the kernel opens for
# the gateway, two references that the kernel alone reads, and tls/edge-ca.pem, by which the
# gateway checks it. The authority comes first and keeps the certificate that is there, so a
# gateway that reads it before the kernel starts again still takes the kernel, and so does one
# after a run that was cut off. A kernel that starts again before the gateway has read it is
# refused until then, so the notice names both. DIR/tls/edge-untold is as DIR/tls/untold.
edge_certificate() {
  openssl_there
  made "$1/tls/log" new_key "$1/refs/edge-key"
  made "$1/tls/log" openssl req -x509 -new -key "$1/refs/edge-key.new" -days 365 -subj "/CN=aiops dev kernel" \
    -addext subjectAltName=DNS:kernel -addext basicConstraints=critical,CA:FALSE -out "$1/refs/edge-cert.new"
  : > "$1/tls/edge-untold"
  trusts "$1/tls/edge-ca.pem" "$1/refs/edge-cert.new" "$1/refs/edge-cert"
  mv -f "$1/refs/edge-key.new" "$1/refs/edge-key"
  mv -f "$1/refs/edge-cert.new" "$1/refs/edge-cert"
}
# edge_good DIR: the certificate of the kernel is good, and the authority begins with it.
edge_good() {
  good "$1/refs/edge-key" "$1/refs/edge-cert" && begins "$1/tls/edge-ca.pem" "$1/refs/edge-cert"
}

if [ ! -d "$state" ]; then
  [ -n "$bootstrap" ] || refuse "--bootstrap is required the first time"
  [ -r "$bootstrap" ] || die "cannot read $bootstrap"
  # Under another name until it is whole, so that a run that dies leaves no half of it.
  new=$state.new
  rm -rf "$new"
  mkdir -p "$new/refs" "$new/db" "$new/patch" "$new/gateway" "$new/tls" "$new/dashboard-ui"
  for service in kernel-db object-store metrics-store logs-store traces-store profiles-store dashboard-ui; do
    mkdir -p "$new/data/$service"
  done

  cat "$bootstrap" | file db/bootstrap.sql
  hex 24 | file db/superuser-password
  : | file db/passwords.sql
  for login in runtime_login:sql-runtime-dsn platform_login:sql-platform-dsn migration_login:sql-migration-dsn role_admin:sql-role-admin-dsn; do
    password=$(hex 24)
    dsn "${login%%:*}" "$password" "${login#*:}"
    printf "ALTER ROLE aiops_s_%s PASSWORD '%s';\n" "${login%%:*}" "$password" >> "$new/db/passwords.sql"
  done

  # The dashboards read the views of the kernel by a login of their own.
  password=$(hex 24)
  printf "ALTER ROLE aiops_s_reader_login PASSWORD '%s';\n" "$password" >> "$new/db/passwords.sql"
  printf %s "$password" | file dashboard-ui/kernel-db-password
  printf 'kernel-db:5432' | file dashboard-ui/kernel-db-address
  printf disable | file dashboard-ui/kernel-db-sslmode

  head -c 32 /dev/urandom | file refs/kek-key
  key=$(hex 10) secret=$(hex 24)
  printf 'http://object-store:8333' | file refs/s3-endpoint
  printf kernel | file refs/s3-bucket
  printf %s "$key" | file refs/s3-access-key
  printf %s "$secret" | file refs/s3-secret-key
  printf 'AWS_ACCESS_KEY_ID=%s\nAWS_SECRET_ACCESS_KEY=%s\n' "$key" "$secret" | file object-store.env

  hex 12 | file dashboard-ui/admin-password
  : | file dashboard-ui/service-token
  certificate "$new"
  edge_certificate "$new"
  rm -f "$new/tls/ca-untold" "$new/tls/untold" "$new/tls/edge-untold" # nothing has read an earlier one
  mv "$new" "$state"
elif [ ! -s "$state/refs/kek-key" ]; then
  die "$state is there and this script did not write it"
else
  if [ -f "$state/tls/hosts" ]; then had=$(cat "$state/tls/hosts"); else had=$(named "$state/tls"); fi
  hosts=${hosts:-$had}
  openssl_there
  if [ -e "$state/tls/ca-untold" ]; then
    moved "$state"
    if pair "$state/ca/key.pem" "$state/tls/ca.pem"; then anew=; fi # it is made, and nobody was told
  fi
  if [ "$hosts" != "$had" ] || [ -n "$anew" ] || ! gateway_good "$state"; then certificate "$state"; fi
  begins "$state/refs/gateway-ca" "$state/tls/ca.pem" || trusts "$state/refs/gateway-ca" "$state/tls/ca.pem" /dev/null
  edge_good "$state" || edge_certificate "$state"
fi

if [ -n "$given" ]; then
  mkdir -p "$state/site"
  cat "$roots" > "$own.new"
  mv -f "$own.new" "$own"
fi
if [ -n "$roots" ]; then cat "$roots"; fi > "$state/authorities.pem.new"
mv -f "$state/authorities.pem.new" "$state/authorities.pem"

# The address that an enrolment gives an agent: the first host of --edge-host, or this machine,
# at the port that the compose file publishes, which .env names.
edge=${hosts#,*:}
edge=${edge%%,*}
case $edge in *:*) edge="[$edge]" ;; esac
edge=https://${edge:-localhost}:$port
printf %s "$edge" > "$state/refs/edge-url.new"
mv -f "$state/refs/edge-url.new" "$state/refs/edge-url"

# Where the rows of aiops-datasources read: the public listener of the gateway, which takes a service
# token with the read scope of the signal (ADR-028 decisions 1 and 2).
for one in metrics-query-url:/prometheus logs-query-url: traces-query-url:; do
  printf 'https://gateway:8443%s' "${one#*:}" > "$state/refs/${one%%:*}.new"
  mv -f "$state/refs/${one%%:*}.new" "$state/refs/${one%%:*}"
done

cp "$here/config/kernel.patch.yml" "$state/patch/aiops.patch.yml.new"
mv -f "$state/patch/aiops.patch.yml.new" "$state/patch/aiops.patch.yml"
cat > "$state/.env.new" <<EOF
AIOPS_HOME=$home
AIOPS_STATE=$state
AIOPS_IMAGE=$image
AIOPS_UID=$(id -u)
AIOPS_GID=$(id -g)
AIOPS_EDGE_ADDRESS=$address
AIOPS_EDGE_PORT=$port
AIOPS_UPDATE_CHECK=$check
DO_NOT_TRACK=$track
EOF
mv -f "$state/.env.new" "$state/.env"
printf '%s\n' "$state/.env" > "$home/.compose.env.new"
mv -f "$home/.compose.env.new" "$home/compose.env"
cat <<EOF
Start:      docker compose --env-file $state/.env -f $here/dev.yaml up --detach
Dashboards: http://127.0.0.1:3000, the user admin, the password in $state/dashboard-ui/admin-password
Annotations: until the secret annotation-token of the row annotator has the token of a service account of the
            dashboards with the role Editor, no incident and no change is marked on them (PUT /v1/admin/secrets/aiops%2Fannotator/annotation-token)
Agents:     trust $state/tls/ca.pem on a host before it enrols at $edge
EOF
[ -s "$state/authorities.pem" ] || echo "            This host has no file of authorities that this script knows: until --authorities names one, the kernel reaches no https address outside of the site"
case $address in 127.* | '[::1]') echo "            The gateway is published on $address, so to this machine alone: give AIOPS_EDGE_ADDRESS for agents on other hosts" ;; esac
if [ -e "$state/tls/ca-untold" ]; then
  cat <<EOF
The authority of the site is a new one, which no host trusts yet, and the gateway shows a certificate of it. Every host has to
            trust $state/tls/ca.pem before the gateway reads that one with its next configuration, or after
            docker compose --env-file $state/.env -f $here/dev.yaml up --detach --force-recreate gateway kernel dashboard-ui
EOF
  rm -f "$state/tls/hosts.new" "$state/tls/untold"
  rm -f "$state/tls/ca-untold"
elif [ -e "$state/tls/untold" ]; then
  cat <<EOF
The certificate of the gateway is a new one of the authority that the hosts trust, so nothing changes there. The gateway
            reads it with its next configuration, or after
            docker compose --env-file $state/.env -f $here/dev.yaml up --detach --force-recreate gateway
EOF
  rm -f "$state/tls/hosts.new" "$state/tls/untold"
fi
if [ -e "$state/tls/edge-untold" ]; then
  cat <<EOF
The certificate of the kernel is a new one, which the kernel and the gateway read after
            docker compose --env-file $state/.env -f $here/dev.yaml up --detach --force-recreate kernel gateway
EOF
  rm -f "$state/tls/edge-untold"
fi
if ! pair "$state/ca/key.pem" "$state/tls/ca.pem"; then
  printf '%s\n' "$state/ca/key.pem is missing, or not the key of the authority that the hosts trust: put it back from a backup before the certificate of the gateway has to be renewed"
fi
