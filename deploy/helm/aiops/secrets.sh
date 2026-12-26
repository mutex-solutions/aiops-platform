#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Writes the namespaces and the Secrets that the chart aiops expects, as one file of manifests on the
# standard output. Every secret is random and new on each run, so run it once for a site and keep the
# file like a password: the key-encryption key in it opens what the database holds.
set -eu
export LC_ALL=C
umask 077

usage() {
  cat <<'EOF'
usage: secrets.sh --database <host:port> [options] > secrets.yaml

  --database <host:port>   the PostgreSQL server of the site, with the databases aiops and dashboard
  --database-tls <mode>    sslmode of the connections (default: verify-full)
  --edge-host <name>       a host name or an address by which agents reach the gateway; repeat it,
                           and an enrolment answers the first one
  --namespace <name>       controlNamespace of the chart (default: aiops)
  --backends <name>        the namespace of the release (default: <namespace>-backends)
  --s3-endpoint <url>      an S3-compatible store of the site (default: the bundled one)
  --s3-access-key <file>   its access key, and
  --s3-secret-key <file>   its secret key, each read from a file
  --passwords <file>       write the statements that set the passwords of the four logins of
                           bootstrap.sql and of the login dashboard into this file
EOF
}
die() {
  printf 'secrets.sh: %s\n' "$*" >&2
  exit 1
}

db= mode=verify-full hosts= edge= control=aiops backends= endpoint= access= secret= passwords=
while [ $# -gt 0 ]; do
  case $1 in
  -h | --help) usage; exit 0 ;;
  esac
  [ $# -gt 1 ] || { usage >&2; exit 2; }
  case $1 in
  --database) db=$2 ;;
  --database-tls) mode=$2 ;;
  --edge-host)
    case $2 in
    *[!A-Za-z0-9.:-]* | '') die "--edge-host $2 is no host name or address" ;;
    *:* | *[!0-9.]*) case $2 in *:*) hosts="$hosts,IP:$2" ;; *) hosts="$hosts,DNS:$2" ;; esac ;;
    *) hosts="$hosts,IP:$2" ;;
    esac
    [ -n "$edge" ] || case $2 in *:*) edge="[$2]" ;; *) edge=$2 ;; esac
    ;;
  --namespace) control=$2 ;;
  --backends) backends=$2 ;;
  --s3-endpoint) endpoint=$2 ;;
  --s3-access-key) access=$(cat "$2") ;;
  --s3-secret-key) secret=$(cat "$2") ;;
  --passwords) passwords=$2 ;;
  *) usage >&2; exit 2 ;;
  esac
  shift 2
done
case $db in *[!A-Za-z0-9.:-]* | '' | :*) die "--database is the host:port of the PostgreSQL server" ;; *:*) ;; *) die "--database is the host:port of the PostgreSQL server" ;; esac
case $mode in disable | allow | prefer | require | verify-ca | verify-full) ;; *) die "--database-tls $mode is no sslmode" ;; esac
backends=${backends:-$control-backends}
for n in "$control" "$backends"; do
  case $n in *[!a-z0-9-]* | '' | -* | *-) die "$n is no name of a namespace" ;; esac
done
[ "$control" != "$backends" ] || die "the backends have a namespace of their own"
[ -z "$endpoint" ] || { [ -n "$access" ] && [ -n "$secret" ]; } || die "--s3-endpoint needs --s3-access-key and --s3-secret-key"
[ -n "$passwords" ] || die "--passwords is required: the statements in it make the passwords of this file those of the database"
command -v openssl > /dev/null || die "openssl is not installed: it makes the certificates of the site"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
hex() { od -An -v -tx1 -N "$1" /dev/urandom | tr -d ' \n'; }
b64() { base64 | tr -d '\n'; } # its standard input, so no secret is in an argument
key() { openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$1" 2> "$tmp/log" || die "$(cat "$tmp/log")"; }
signed() { # signed NAME SUBJECT ALTNAMES DAYS
  key "$tmp/$1.key"
  printf 'subjectAltName=%s\nbasicConstraints=critical,CA:FALSE\nextendedKeyUsage=serverAuth\n' "$3" > "$tmp/names"
  { openssl req -new -key "$tmp/$1.key" -subj "/CN=$2" -out "$tmp/request" &&
    openssl x509 -req -in "$tmp/request" -CA "$tmp/ca.pem" -CAkey "$tmp/ca.key" -set_serial "0x$(hex 16)" -days "$4" -extfile "$tmp/names" -out "$tmp/$1.pem"; } 2> "$tmp/log" || die "$(cat "$tmp/log")"
}

# The authority of the site, which each agent trusts once. Its key is in the manifests under a Secret
# that no pod mounts, for the next certificate.
key "$tmp/ca.key"
openssl req -x509 -new -key "$tmp/ca.key" -days 3650 -subj "/CN=aiops authority" -addext basicConstraints=critical,CA:TRUE,pathlen:0 \
  -addext keyUsage=critical,keyCertSign -out "$tmp/ca.pem" 2> "$tmp/log" || die "$(cat "$tmp/log")"
in_cluster() { printf 'DNS:%s,DNS:%s.%s,DNS:%s.%s.svc,DNS:%s.%s.svc.cluster.local' "$1" "$1" "$control" "$1" "$control" "$1" "$control"; }
signed gateway "aiops gateway" "$(in_cluster gateway),$(in_cluster gateway-replicas)$hosts" 365
# The kernel reads its certificate at a start alone and the gateway checks it, so it lives as long as
# the authority.
signed edge "aiops kernel" "$(in_cluster kernel-edge)" 3650

item() { printf '  %s: "%s"\n' "$1" "$(b64)"; } # quoted: an empty one is a key, and nothing is none
head_of() { # head_of NAME NAMESPACE
  printf -- '---\napiVersion: v1\nkind: Secret\nmetadata: {name: %s, namespace: %s}\ntype: Opaque\ndata:\n' "$1" "$2"
}
: > "$passwords"
login() { # login NAME REFERENCE
  password=$(hex 24)
  printf "ALTER ROLE aiops_s_%s PASSWORD '%s';\n" "$1" "$password" >> "$passwords"
  printf 'postgres://aiops_s_%s:%s@%s/aiops?sslmode=%s' "$1" "$password" "$db" "$mode" | item "$2"
}

printf '# The namespaces and the Secrets of the chart aiops. Keep this file like a password.\n'
printf -- '---\napiVersion: v1\nkind: Namespace\nmetadata: {name: %s}\n' "$control" "$backends"
[ -n "$access" ] || access=$(hex 10)
[ -n "$secret" ] || secret=$(hex 24)

head_of aiops-kernel "$control"
login runtime_login sql-runtime-dsn
login platform_login sql-platform-dsn
login migration_login sql-migration-dsn
login role_admin sql-role-admin-dsn
head -c 32 /dev/urandom | item kek-key
printf %s "${endpoint:-http://object-store.$control.svc:8333}" | item s3-endpoint
printf kernel | item s3-bucket
printf %s "$access" | item s3-access-key
printf %s "$secret" | item s3-secret-key
item gateway-ca < "$tmp/ca.pem"
item edge-cert < "$tmp/edge.pem"
item edge-key < "$tmp/edge.key"
printf 'https://%s:8443' "${edge:-gateway.$control.svc}" | item edge-url

head_of aiops-gateway-tls "$control"
item cert.pem < "$tmp/gateway.pem"
item key.pem < "$tmp/gateway.key"
item edge-ca.pem < "$tmp/ca.pem"

head_of aiops-authority "$control"
item ca.pem < "$tmp/ca.pem"
item ca.key < "$tmp/ca.key"

for n in "$control" "$backends"; do
  head_of aiops-object-store "$n"
  printf %s "$access" | item AWS_ACCESS_KEY_ID
  printf %s "$secret" | item AWS_SECRET_ACCESS_KEY
done

password=$(hex 24)
printf "ALTER ROLE dashboard PASSWORD '%s';\n" "$password" >> "$passwords"
head_of aiops-dashboard-ui "$control"
printf admin | item admin-user
hex 12 | item admin-password
printf 'postgres://dashboard:%s@%s/dashboard?sslmode=%s' "$password" "$db" "$mode" | item GF_DATABASE_URL
printf '' | item service-token
item ca.pem < "$tmp/ca.pem"
printf 'secrets.sh: wrote the statements of the passwords to %s. Run bootstrap.sql of the release and then them, as an administrator of the database.\n' "$passwords" >&2
