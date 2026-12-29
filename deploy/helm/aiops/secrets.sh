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
       secrets.sh --renew <file|-> --edge-host <name>... [--namespace <name>]

  --database <host:port>   the PostgreSQL server of the site
  --database-tls <mode>    sslmode of the connections (default: verify-full)
  --database-name <name>   the kernel database (default: aiops)
  --role-prefix <prefix>   the prefix of the kernel database roles (default: aiops_)
  --dashboards-database <name>  the dashboards database (default: dashboard)
  --dashboards-login <name>     its login (default: dashboard)
  --edge-host <name>       a host name or an address by which agents reach the gateway; repeat it,
                           and an enrolment answers the first one
  --namespace <name>       controlNamespace of the chart (default: aiops)
  --backends <name>        the namespace of the release (default: <namespace>-backends)
  --s3-endpoint <url>      an S3-compatible store of the site (default: the bundled one)
  --s3-access-key <file>   its access key, and
  --s3-secret-key <file>   its secret key, each read from a file
  --passwords <file>       write the statements that set the passwords of the five logins of
                           bootstrap.sql and of the dashboards login into this file, a new one
  --platform-health <v>    who hears that the kernel is dead: the https address of a webhook, or a file
                           with the fields of a receiver of the alert router in YAML, such as
                           email_configs. It writes the Secret aiops-alert-router for
                           platformHealth.receiver: {secret: aiops-alert-router}, once for the alert
                           router and once for the kernel
  --notices <url|file>     the web address to which the notices of incidents, approvals and digests are
                           posted, or a file that holds it: the key of the Secret for kernel.notices: true

  --renew <file|->         write the Secret aiops-gateway-tls alone, with a new certificate for the
                           gateway by the authority of the site, and change nothing else. The file
                           has the Secret aiops-authority: the output of a first run, or of
                           kubectl get secret aiops-authority -o yaml. Name every --edge-host again
EOF
}
die() {
  printf 'secrets.sh: %s\n' "$*" >&2
  exit 1
}
check_identifier() {
  case $2 in
  '' | [!a-z_]* | *[!a-z0-9_]*) die "$1 must match [a-z_][a-z0-9_]* and be at most 63 bytes" ;;
  esac
  [ "${#2}" -le 63 ] || die "$1 must match [a-z_][a-z0-9_]* and be at most 63 bytes"
}
valid_prefix() {
  [ "${#1}" -le 15 ] && [ "${1%_}" != "$1" ] || return 1
  case ${1%_} in '' | [!a-z]* | *[!a-z0-9]*) return 1 ;; esac
}

db= mode=verify-full hosts= edge= control=aiops backends= endpoint= access= secret= passwords= health= notices= renew=
database_name=aiops role_prefix=aiops_ dashboards_database=dashboard dashboards_login=dashboard named_database=
while [ $# -gt 0 ]; do
  case $1 in
  -h | --help) usage; exit 0 ;;
  esac
  [ $# -gt 1 ] || { usage >&2; exit 2; }
  case $1 in
  --database) db=$2 ;;
  --database-tls) mode=$2 ;;
  --database-name) database_name=$2 named_database=yes ;;
  --role-prefix) role_prefix=$2 named_database=yes ;;
  --dashboards-database) dashboards_database=$2 named_database=yes ;;
  --dashboards-login) dashboards_login=$2 named_database=yes ;;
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
  --platform-health) health=$2 ;;
  --notices) notices=$2 ;;
  --renew) renew=$2 ;;
  *) usage >&2; exit 2 ;;
  esac
  shift 2
done
if [ -n "$renew" ]; then
  [ -z "$db$backends$endpoint$access$secret$passwords$health$notices$named_database" ] || die "--renew makes a certificate and nothing else: it goes with --edge-host and --namespace alone"
  [ -n "$hosts" ] || die "--renew needs each --edge-host again: a name that is left out is not in the certificate"
  db=none:0 passwords=none
fi
case $db in *[!A-Za-z0-9.:-]* | '' | :*) die "--database is the host:port of the PostgreSQL server" ;; *:*) ;; *) die "--database is the host:port of the PostgreSQL server" ;; esac
case $mode in disable | allow | prefer | require | verify-ca | verify-full) ;; *) die "--database-tls $mode is no sslmode" ;; esac
check_identifier --database-name "$database_name"
valid_prefix "$role_prefix" || die "--role-prefix must match [a-z][a-z0-9]*_ and be at most 15 bytes"
check_identifier --dashboards-database "$dashboards_database"
check_identifier --dashboards-login "$dashboards_login"
backends=${backends:-$control-backends}
for n in "$control" "$backends"; do
  case $n in *[!a-z0-9-]* | '' | -* | *-) die "$n is no name of a namespace" ;; esac
done
[ "$control" != "$backends" ] || die "the backends have a namespace of their own"
[ -z "$endpoint" ] || { [ -n "$access" ] && [ -n "$secret" ]; } || die "--s3-endpoint needs --s3-access-key and --s3-secret-key"
[ -n "$passwords" ] || die "--passwords is required: the statements in it make the passwords of this file those of the database"
[ -n "$renew" ] || [ ! -e "$passwords" ] || die "$passwords is there: a run for a site that exists would replace its passwords and the key that opens its database. For the certificate of the gateway see --renew"
case $health in
'') ;;
https://kernel | https://kernel[.:/]* | https://gateway | https://gateway[.:/]*) die "--platform-health $health is an address of the kernel, which cannot say that it is dead" ;;
https://*) case $health in *[!A-Za-z0-9._~:/?#@!\&\'\(\)*+,\;=%-]*) die "--platform-health $health is no address" ;; esac ;;
*) [ -r "$health" ] || die "--platform-health $health is no https address and no file that can be read" ;;
esac
case $notices in
'' | http://* | https://*) ;;
*) [ -s "$notices" ] || die "--notices is no address and no file that holds one"; notices=$(tr -d ' \r\n' < "$notices") ;;
esac
case $notices in '' | http://?* | https://?*) ;; *) die "--notices says no http or https address" ;; esac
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

item() { printf '  %s: "%s"\n' "$1" "$(b64)"; } # quoted: an empty one is a key, and nothing is none
head_of() { # head_of NAME NAMESPACE
  printf -- '---\napiVersion: v1\nkind: Secret\nmetadata: {name: %s, namespace: %s}\ntype: Opaque\ndata:\n' "$1" "$2"
}
in_cluster() { printf 'DNS:%s,DNS:%s.%s,DNS:%s.%s.svc,DNS:%s.%s.svc.cluster.local' "$1" "$1" "$control" "$1" "$control" "$1" "$control"; }
gateway() { # its certificate and its Secret
  signed gateway "aiops gateway" "$(in_cluster gateway),$(in_cluster gateway-replicas)$hosts" 365
  head_of aiops-gateway-tls "$control" > "$tmp/gateway.yaml"
  { item cert.pem < "$tmp/gateway.pem" && item key.pem < "$tmp/gateway.key" && item edge-ca.pem < "$tmp/ca.pem"; } >> "$tmp/gateway.yaml"
}

if [ -n "$renew" ]; then
  if [ "$renew" = - ]; then cat; else cat -- "$renew"; fi > "$tmp/from" || die "cannot read $renew"
  for n in ca.pem ca.key; do
    sed -n "s/^.*[^-a-z]${n%.*}\\.${n#*.}\"\\{0,1\\}: *\"\\{0,1\\}\\([A-Za-z0-9+\\/=]\\{40,\\}\\).*\$/\\1/p" "$tmp/from" | head -n 1 | base64 -d > "$tmp/$n" 2> "$tmp/log" || :
    [ -s "$tmp/$n" ] || die "$renew has no Secret aiops-authority with the key $n"
  done
  [ "$(openssl x509 -in "$tmp/ca.pem" -noout -pubkey 2> "$tmp/log")" = "$(openssl pkey -in "$tmp/ca.key" -pubout 2> "$tmp/log")" ] || die "the certificate and the key of the authority in $renew are no pair"
  openssl x509 -in "$tmp/ca.pem" -noout -checkend 31536000 > /dev/null 2>&1 || die "the authority itself ends within a year: the site needs a new one, which each agent has to trust"
  gateway
  cat "$tmp/gateway.yaml"
  printf 'secrets.sh: a certificate for the gateway in the cluster and%s, which ends on %s\n' "$(printf %s "$hosts" | sed 's/,[A-Z]*:/ /g')" "$(openssl x509 -in "$tmp/gateway.pem" -noout -enddate | cut -d= -f2)" >&2
  exit
fi

# The authority of the site, which each agent trusts once. Its key is in the manifests under a Secret
# that no pod mounts, for the next certificate (--renew).
key "$tmp/ca.key"
openssl req -x509 -new -key "$tmp/ca.key" -days 3650 -subj "/CN=aiops authority" -addext basicConstraints=critical,CA:TRUE,pathlen:0 \
  -addext keyUsage=critical,keyCertSign -out "$tmp/ca.pem" 2> "$tmp/log" || die "$(cat "$tmp/log")"
gateway
# The kernel reads its certificate at a start alone and the gateway checks it, so it lives as long as
# the authority.
signed edge "aiops kernel" "$(in_cluster kernel-edge)" 3650
# The one of the internal listener, which connect.sh reaches as localhost.
signed internal "aiops internal listener" DNS:localhost,IP:127.0.0.1 3650

: > "$passwords"
set_password() { # set_password LOGIN
  password=$(hex 24)
  printf "ALTER ROLE \"%s\" PASSWORD '%s';\n" "$1" "$password" >> "$passwords"
}
login() { # login NAME REFERENCE
  set_password "${role_prefix}s_$1"
  printf 'postgres://%ss_%s:%s@%s/%s?sslmode=%s' "$role_prefix" "$1" "$password" "$db" "$database_name" "$mode" | item "$2"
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
item internal-cert < "$tmp/internal.pem"
item internal-key < "$tmp/internal.key"
[ -z "$notices" ] || printf %s "$notices" | item notices-url
printf 'https://%s:8443' "${edge:-gateway.$control.svc}" | item edge-url
printf 'https://gateway:8443/prometheus' | item metrics-query-url
printf 'https://gateway:8443' | item logs-query-url
printf 'https://gateway:8443' | item traces-query-url

cat "$tmp/gateway.yaml"

head_of aiops-authority "$control"
item ca.pem < "$tmp/ca.pem"
item ca.key < "$tmp/ca.key"

for n in "$control" "$backends"; do
  head_of aiops-object-store "$n"
  printf %s "$access" | item AWS_ACCESS_KEY_ID
  printf %s "$secret" | item AWS_SECRET_ACCESS_KEY
done

if [ -n "$health" ]; then
  head_of aiops-alert-router "$backends"
  {
    printf 'route:\n  receiver: nobody\n  routes:\n    - receiver: platform-health\n'
    printf '      matchers: [%s]\n' "'rule_group=\"platform-page-path\"'"
    printf '      group_by: [alertname, key]\n      group_wait: 30s\n      group_interval: 5m\n      repeat_interval: 1h\nreceivers:\n  - name: nobody\n  - name: platform-health\n'
    case $health in
    https://*) printf '    webhook_configs: [{url: "%s", send_resolved: true, max_alerts: 50}]\n' "$health" ;;
    *) sed 's/^/    /' "$health" ;;
    esac
  } | item alert-router.yaml
  # The kernel keeps the route in the configuration of each tenant, and makes no tenant without it.
  head_of aiops-alert-router "$control"
  case $health in https://*) printf %s "$health" ;; *) cat "$health" ;; esac | item platform-health
fi

set_password "$dashboards_login"
head_of aiops-dashboard-ui "$control"
printf admin | item admin-user
hex 12 | item admin-password
printf 'postgres://%s:%s@%s/%s?sslmode=%s' "$dashboards_login" "$password" "$db" "$dashboards_database" "$mode" | item GF_DATABASE_URL
printf '' | item service-token
item ca.pem < "$tmp/ca.pem"
set_password "${role_prefix}s_reader_login"
printf %s "$password" | item kernel-db-password
printf %s "$db" | item kernel-db-address
printf %s "$mode" | item kernel-db-sslmode
{
  printf 'secrets.sh: wrote the statements of the passwords to %s. Run bootstrap.sql of the release and then them, as an administrator of the server:\n' "$passwords"
  printf "  PGOPTIONS='-c aiops.bootstrap_role_prefix=%s' psql -v ON_ERROR_STOP=1 -h %s -p %s -U <administrator> -d %s -f bootstrap.sql -f %s\n" "$role_prefix" "${db%:*}" "${db##*:}" "$database_name" "$passwords"
  if [ "$database_name" != aiops ] || [ "$role_prefix" != aiops_ ]; then
    printf 'secrets.sh: set these chart values:\nglobal:\n  database:\n    name: "%s"\n    rolePrefix: "%s"\n' "$database_name" "$role_prefix"
  fi
} >&2
