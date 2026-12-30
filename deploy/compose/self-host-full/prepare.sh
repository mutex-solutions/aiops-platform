#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Writes what the services of self-host-full.yaml read. The script of dev.yaml writes what the two
# have in common, the secrets and the certificates, and takes every option but those below; this
# one adds who hears of a dead kernel, the rule files of the release, the database of the dashboards
# and the patch of the profile, with what nobody can guess of a site: its people, its model, its
# clusters, registries and where its notices go. docs/install/self-host-full.md goes through a new site with it. A later
# run keeps every secret and every answer that it is not given again, and says what is not set.
set -eu
export LC_ALL=C
umask 077

usage() {
  cat <<'EOF'
usage: prepare.sh --platform-health <url|file|none> [options below] <options of ../prepare.sh>

  --platform-health <v>      who hears that the kernel is dead or that no page can leave it: the
                             https address of a webhook, a file with the fields of a receiver of the
                             alert router in YAML, such as email_configs, or none for nobody
  --telemetry-token <file>   a service token of the scope metrics:write, by which the kernel writes
                             its own series; until it is given, the page path is not watched.
                             connect.sh makes it and gives it

What this site has:

  --issuer <url> --admin <subject>... [--approver <subject>]... [--viewer <subject>]... [--platform-admin <subject>]... [--audience <name>]
                             the OpenID Connect issuer of your people, as its tokens name it, the
                             claim sub of each person who gets the roles tenant-admin and operator, and
                             of each one with the role approver, since nobody approves what he asked for,
                             or viewer, who only reads, and the audience of the tokens (default: aiops).
                             Only --platform-admin names people who may manage plugins, which is to
                             install code: by default nobody.
                             These and the approvers are the confirmers in trust.yaml of the home
      [--group <kind>=<name>]... [--groups-claim <name>] [--client-id <id>] [--scopes "<a> <b>"]
                             in the same line: the groups of that issuer, by the whole name that its tokens
                             have. The kind is admin, for the roles of --admin and in its place too,
                             operator, approver or viewer. Then the claim that lists the groups (default:
                             groups), the public client by which aiopsctl login signs a person in, and what
                             it asks for (default: openid)
  --model-url <url> --model <id> --model-price <input,cached,output> [--model-key <file>] [--model-tokens <context,answer>]
                             a server of the OpenAI-compatible API, with its version, such as
                             https://models.example.com/v1; the id of the model there; its price in
                             dollars for a million tokens, 0,0,0 for one that costs nothing; its key;
                             and the tokens that it takes and answers (default: 32768,4096)
  --cluster <name>=<dir>...  a Kubernetes cluster by the name that the label cluster of its alerts has.
                             The directory holds server, the https address of its API, ca.crt, and
                             read-token, the token of an account that only reads (cluster-reader.yaml).
                             With issuer-token, that of the lease issuer (aiopsctl lease accounts),
                             approved actions are offered on it. The runs of an agent read the first one
  --registry <host>[=<file>]...
                             a registry the server may reach. The optional Docker config.json holds a
                             credential that can only pull. Give all hosts again to replace the list;
                             a run without --registry keeps it
  --notices <url|file>       the web address to which notifier-webhook posts the notices of incidents,
                             approvals and digests, or a file that holds it, since many hold a token
  --notices-preset <name>    with --notices: discord or teams, where the address is an incoming webhook of
                             that service, which refuses the JSON object of this product

Give none for the issuer, model URL, cluster or notices to take that answer back.

Once a day the server asks the project for its newest version, and first after a whole day of running.
AIOPS_UPDATE_CHECK=off in the environment turns that off, log shows the request in the log and sends nothing, and on
turns it on again. DO_NOT_TRACK=1 turns it off whatever the other says. A later run keeps both.

EOF
  "$here/../prepare.sh" --help
}
die() {
  printf 'prepare.sh: %s\n' "$*" >&2
  exit 1
}
here=.
case $0 in */*) here=${0%/*} ;; esac
nl='
'

health= token= home= state= last= n=$#
issuer= audience= admins= approvers= viewers= platform_admins= groups= claim= client= scopes= model_url= model= price= key= tokens= clusters= registries= notices= preset=
# plain VALUE CLASS: VALUE has characters of the pattern CLASS alone.
plain() { case $1 in '' | *[!$2]*) return 1 ;; esac; }
while [ "$n" -gt 0 ]; do
  one=$1
  shift
  n=$((n - 1))
  case $one in
  -h | --help) usage; exit 0 ;;
  --platform-health | --telemetry-token | --issuer | --audience | --admin | --approver | --viewer | --platform-admin | --group | --groups-claim | --client-id | --scopes | --model-url | --model | --model-price | --model-key | --model-tokens | --cluster | --registry | --notices | --notices-preset)
    [ "$n" -gt 0 ] && [ -n "$1" ] || die "$one needs a value"
    case $one in
    --platform-health) health=$1 ;;
    --telemetry-token) token=$1 ;;
    --issuer) issuer=$1 ;;
    --audience) audience=$1 ;;
    --admin) admins=$admins$1$nl ;;
    --approver) approvers=$approvers$1$nl ;;
    --group)
      case $1 in
      *[[:cntrl:]\"\\\$]*) die "--group $1 has a quote, a backslash, a \$ or a line end" ;;
      admin=?* | operator=?* | approver=?* | viewer=?*) case $nl$groups in *"$nl$1$nl"*) ;; *) groups=$groups$1$nl ;; esac ;;
      *) die "--group $1 is no admin=, operator=, approver= or viewer= with the name of a group" ;;
      esac
      ;;
    --groups-claim) claim=$1 ;;
    --client-id) client=$1 ;;
    --scopes) scopes=$1 ;;
    --viewer | --platform-admin)
      plain "$1" 'A-Za-z0-9._~:/@|+=-' || die "$one needs a claim sub"
      [ "$one" = --viewer ] && named=$viewers || named=$platform_admins
      case "$nl$named" in *"$nl$1$nl"*) die "$one names a subject twice" ;; esac
      [ "$one" = --viewer ] && viewers=$named$1$nl || platform_admins=$named$1$nl
      ;;
    --model-url) model_url=$1 ;;
    --model) model=$1 ;;
    --model-price) price=$1 ;;
    --model-key) key=$1 ;;
    --model-tokens) tokens=$1 ;;
    --cluster) clusters=$clusters$1$nl ;;
    --registry)
      case $1 in *[[:cntrl:]]*) die "--registry needs a host and an optional file on one line" ;; esac
      registries=$registries$1$nl
      ;;
    --notices) notices=$1 ;;
    --notices-preset) preset=$1 ;;
    esac
    shift
    n=$((n - 1))
    continue
    ;;
  esac
  case $last in
  --home) home=${one%"${one##*[!/]}"} ;;
  --state) state=${one%"${one##*[!/]}"} ;;
  esac
  last=$one
  set -- "$@" "$one"
done
[ -n "$state" ] || die "--state is required"
# Each answer goes into YAML between double quotes, so none holds a quote, a backslash, a $ or a line end.
address() { # address OPTION VALUE
  case $2 in http://?* | https://?*) ;; *) return 1 ;; esac
  case $2 in *[!A-Za-z0-9._~:/?#@!\&\'\(\)*+,\;=%-]*) die "$1 is no address" ;; esac
}
router=$state/alert-router.yaml
[ -n "$health" ] || { [ -s "$router" ] && [ -s "$state/refs/platform-health" ]; } || die "--platform-health says who hears of a dead kernel: an https address, a file or none (ADR-021)"
case $health in
'' | none) ;;
https://kernel | https://kernel[:/]* | https://gateway | https://gateway[:/]* | https://alert-path | https://alert-path[:/]*) die "--platform-health $health is an address of the kernel, which cannot say that it is dead" ;;
https://*) address "--platform-health $health" "$health" ;;
*) [ -r "$health" ] || die "--platform-health $health is no https address and no file that can be read" ;;
esac
[ -z "$token" ] || [ -s "$token" ] || die "cannot read a token in $token"

if [ -n "$platform_admins" ]; then
  [ -n "$issuer" ] && [ "$issuer" != none ] || die "--platform-admin goes with --issuer"
  case $issuer in *\?* | *\#*) die "--issuer must have no query or fragment" ;; esac
fi
if [ "$issuer" != none ] && [ -n "$issuer$audience$admins$approvers$viewers$groups$claim$client$scopes" ]; then
  case $issuer in https://?*) address "--issuer $issuer" "$issuer" ;; *) die "--issuer is the https address of the issuer of your people, as its tokens name it, and goes with --admin and --audience" ;; esac
  [ -n "$admins" ] || case $nl$groups in
  *"${nl}admin="*) ;;
  *) die "--issuer goes with --admin, the claim sub of the first person, or with --group admin=<name>: with none nobody may do anything on the site" ;;
  esac
  audience=${audience:-aiops}
  plain "$audience" 'A-Za-z0-9._~:/@+-' || die "--audience $audience is no audience"
  printf %s "$admins$approvers" | while IFS= read -r one; do
    plain "$one" 'A-Za-z0-9._~:/@|+=-' || die "$one of --admin or --approver is no claim sub"
  done || exit 1
  [ -z "$claim" ] || plain "$claim" 'A-Za-z0-9._~:/@+-' || die "--groups-claim $claim is no name of a claim"
  if [ -n "$client$scopes" ]; then
    plain "$client" 'A-Za-z0-9._~:/@|+=-' || die "--client-id \"$client\" is no id of a client, and --scopes goes with one"
    scopes=${scopes:-openid}
    plain "$scopes" 'A-Za-z0-9._~:/@+ -' || die "--scopes $scopes is no list of scopes"
    case " $scopes " in *" openid "*) ;; *) [ "$client" != "$audience" ] || die "--scopes lacks openid: the client is the audience too, so a person signs in with an ID token, and the issuer gives none without it" ;; esac
  fi
fi
if [ "$model_url" != none ] && [ -n "$model_url$model$price$key$tokens" ]; then
  [ -n "$model_url" ] && [ -n "$model" ] && [ -n "$price" ] || die "--model-url, --model and --model-price go together: a model with no price does not start"
  address "--model-url $model_url" "$model_url" || die "--model-url $model_url is no http or https address"
  plain "$model" 'A-Za-z0-9._:/@+-' || die "--model $model is no id of a model"
  printf '%s\n' "$price" | grep -Eqx '[0-9]+([.][0-9]+)?(,[0-9]+([.][0-9]+)?){2}' || die "--model-price $price is no three prices such as 0.5,0.05,1.5"
  tokens=${tokens:-32768,4096}
  printf '%s\n' "$tokens" | grep -Eqx '[1-9][0-9]*,[1-9][0-9]*' || die "--model-tokens $tokens is no two counts such as 32768,4096"
  [ -z "$key" ] || [ -s "$key" ] || die "cannot read a key in $key"
fi
if [ "$clusters" != "none$nl" ]; then
  printf %s "$clusters" | while IFS= read -r one; do
    name=${one%%=*} dir=${one#*=}
    case $one in *=*) ;; *) die "--cluster $one is no <name>=<directory>" ;; esac
    printf '%s\n' "$name" | grep -Eqx '[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?' || die "--cluster $name is no name of a cluster"
    [ "$(printf %s "$clusters" | grep -c "^$(printf %s "$name" | sed 's/[.]/[.]/g')=")" = 1 ] || die "--cluster $name is given twice"
    for f in server ca.crt read-token; do [ -s "$dir/$f" ] || die "--cluster $name: $dir has no $f"; done
    case $(tr -d ' \r\n' < "$dir/server") in https://?*) address "$dir/server" "$(tr -d ' \r\n' < "$dir/server")" ;; *) die "--cluster $name: $dir/server holds no https address" ;; esac
    grep -q 'BEGIN CERTIFICATE' "$dir/ca.crt" || die "--cluster $name: $dir/ca.crt holds no certificate in PEM"
  done || exit 1
fi

# The row checks the exact authority when it starts; these hosts must also be safe directory names.
if [ -n "$registries" ]; then
  seen=
  printf %s "$registries" | while IFS= read -r one; do
    host=${one%%=*}
    printf '%s\n' "$host" | grep -Eqx '([A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?|\[[A-Fa-f0-9:.]+\])(:[0-9]+)?' || die "--registry needs an OCI host with no scheme, path, wildcard, white space or quotes"
    case $nl$seen in *"$nl$host$nl"*) die "--registry names $host twice" ;; esac
    seen=$seen$host$nl
    case $one in
    *=*) f=${one#*=}; [ -f "$f" ] && [ -r "$f" ] || die "cannot read the registry credentials for $host" ;;
    esac
  done || exit 1
fi
case $preset in '' | discord | teams) ;; *) die "--notices-preset is discord or teams" ;; esac
[ -z "$preset" ] || { [ -n "$notices" ] && [ "$notices" != none ]; } || die "--notices-preset goes with the address of --notices: give both"
if [ -n "$notices" ] && [ "$notices" != none ]; then
  case $notices in
  http://* | https://*) ;;
  *) [ -s "$notices" ] || die "--notices is no address and no file that holds one"; notices=$(tr -d ' \r\n' < "$notices") ;;
  esac
  address "what --notices says" "$notices" || die "--notices says no http or https address"
fi

old= # the patch that the kernel was started with
[ ! -s "$state/patch/aiops.patch.yml" ] || old=$(cat "$state/patch/aiops.patch.yml")
registry_env= # the shared prepare.sh rewrites .env
[ ! -r "$state/.env" ] || registry_env=$(sed -n '/^AIOPS_REGISTRIES=/p' "$state/.env" | tail -n 1)
said=$("$here/../prepare.sh" "$@")

put() { cat > "$1.new" && mv -f "$1.new" "$1"; }

# A new file takes the site's mode, and a reader never sees a partly copied credential.
registry_file() (
  mkdir -p "${2%/*}" && [ ! -d "$2" ] && tmp=$(mktemp "${2%/*}/config.XXXXXX") || exit 1
  if cat < "$1" > "$tmp" && mv -f "$tmp" "$2"; then exit 0; fi
  rm -f "$tmp"
  exit 1
)

# Who may agree to a new publisher stands in trust.yaml of the home (ADR-073 decision 17), which trust add edits
# too. This script owns one line there, which ends in its mark, and leaves everything else as it is.
confirmers() {
  trust=$home/trust.yaml mark='# prepare.sh writes this line' names=
  [ "$issuer" = none ] || names=$(printf %s "$approvers$platform_admins" | sort -u | while IFS= read -r one; do printf ', "%s#%s"' "$issuer" "$one"; done)
  if [ -L "$trust" ] || grep -s '^["'\'']*confirmers' "$trust" | grep -qv "^confirmers: .*$mark\$" || grep -qs '^\({\|[.][.][.]\)' "$trust"; then
    echo "$trust says itself who may agree to a new publisher, or is no file that this script can add a line to: it stays as it is."
    return
  fi
  {
    grep -sv "^confirmers: .*$mark\$" "$trust" || :
    [ -z "$names" ] || printf 'confirmers: [%s] %s\n' "${names#, }" "$mark"
  } | put "$trust"
  grep -q '^[^#]' "$trust" || rm "$trust" # nothing is left that says anything
}

# The answers, each a part of the patch, which a later run without the option keeps. What the kernel
# keeps encrypted for a tenant waits in secrets/<plugin>/<name> until connect.sh hands it over.
mkdir -p "$state/site" "$state/secrets"
secret() { mkdir -p "$state/secrets/$1" && tr -d '\r\n' | put "$state/secrets/$1/$2"; }
case $issuer in
'') ;;
none) rm -f "$state/site/people.yml" ;;
*)
  {
    echo "# The people of the site and the first of them (--issuer, --admin)."
    more= list= # nothing for what is not given, so the rows of a site without groups stay as they are
    case $claim in '' | groups) ;; *) more=", groupsClaim: \"$claim\"" ;; esac
    for one in $scopes; do list="$list, \"$one\""; done
    [ -z "$client" ] || more="$more, login: {clientID: \"$client\", scopes: [${list#, }]}"
    printf -- '- {id: identity-oidc, enabled: true, config: {issuer: "%s", audience: "%s", tenant: default%s}}\n' "$issuer" "$audience" "$more"
    printf -- '- id: tenant-directory\n  config:\n'
    [ -z "$admins$approvers$viewers$platform_admins" ] || printf '    admins:\n'
    printf %s "$admins" | while IFS= read -r one; do
      printf '      - {subject: "%s#%s", role: tenant-admin}\n      - {subject: "%s#%s", role: operator}\n' "$issuer" "$one" "$issuer" "$one"
    done
    printf %s "$approvers" | while IFS= read -r one; do printf '      - {subject: "%s#%s", role: approver}\n' "$issuer" "$one"; done
    printf %s "$viewers" | while IFS= read -r one; do printf '      - {subject: "%s#%s", role: viewer}\n' "$issuer" "$one"; done
    printf %s "$platform_admins" | while IFS= read -r one; do printf '      - {subject: "%s#%s", role: platform-admin}\n' "$issuer" "$one"; done
    [ -z "$groups" ] || printf '    groups:\n'
    printf %s "$groups" | while IFS= read -r one; do
      role=${one%%=*} name=${one#*=}
      if [ "$role" = admin ]; then
        printf '      - {group: "%s#%s", role: tenant-admin}\n' "$issuer" "$name"
        role=operator
      elif [ "$role" = operator ]; then
        case $nl$groups in *"${nl}admin=$name$nl"*) continue ;; esac # which has it already
      fi
      printf '      - {group: "%s#%s", role: %s}\n' "$issuer" "$name" "$role"
    done
  } | put "$state/site/people.yml"
  ;;
esac
[ -z "$issuer" ] || confirmers
case $model_url in
'') ;;
none) rm -rf "$state/site/model.yml" "$state/secrets/llm-provider-openai-compatible" ;;
*)
  {
    echo "# The model (--model-url). The key, where the server asks for one, is the secret api-key of the row."
    printf -- '- {id: llm-provider-openai-compatible, enabled: true, config: {baseURL: "%s"}}\n' "$model_url"
    printf -- '- id: llm-gateway\n  config:\n    models:\n      - {alias: default, provider: openai-compatible, model: "%s", contextTokens: %s, outputTokens: %s,\n' "$model" "${tokens%,*}" "${tokens#*,}"
    printf '         price: {inputPerMillion: "%s", cachedInputPerMillion: "%s", outputPerMillion: "%s"}}\n' "${price%%,*}" "$(printf %s "$price" | cut -d, -f2)" "${price##*,}"
  } | put "$state/site/model.yml"
  [ -z "$key" ] || secret llm-provider-openai-compatible api-key < "$key"
  ;;
esac
case $clusters in
'') ;;
"none$nl") rm -rf "$state/site/clusters.yml" "$state/refs/clusters" "$state/secrets/tool-kubernetes-read" ;;
*)
  rm -rf "$state/refs/clusters.new"
  mkdir "$state/refs/clusters.new"
  : > "$state/site/executor.new"
  : > "$state/site/leases.new"
  printf %s "$clusters" | while IFS= read -r one; do
    name=${one%%=*} dir=${one#*=}
    server=$(tr -d ' \r\n' < "$dir/server") at=$state/refs/clusters.new/$name
    mkdir -p "$at/read"
    cat "$dir/ca.crt" > "$at/read/ca.crt"
    tr -d ' \r\n' < "$dir/read-token" > "$at/read/token"
    if [ -s "$dir/issuer-token" ]; then
      mkdir "$at/issuer"
      cat "$dir/ca.crt" > "$at/issuer/ca.crt"
      tr -d ' \r\n' < "$dir/issuer-token" > "$at/issuer/token"
      printf '      "%s": {address: "%s", account: "%s"}\n' "$name" "$server" "$state/refs/clusters/$name/read" >> "$state/site/executor.new"
      printf '      "%s": {address: "%s", account: "%s"}\n' "$name" "$server" "$state/refs/clusters/$name/issuer" >> "$state/site/leases.new"
    fi
    [ ! -e "$at/../first" ] || continue
    : > "$at/../first"
    mkdir -p "$state/secrets/tool-kubernetes-read"
    {
      printf 'apiVersion: v1\nkind: Config\ncurrent-context: site\ncontexts: [{name: site, context: {cluster: site, user: reader}}]\n'
      printf 'clusters: [{name: site, cluster: {server: "%s", certificate-authority-data: %s}}]\n' "$server" "$(base64 < "$dir/ca.crt" | tr -d '\n')"
      printf 'users: [{name: reader, user: {token: "' && cat "$at/read/token" && printf '"}}]\n'
    } | put "$state/secrets/tool-kubernetes-read/cluster"
  done
  rm -rf "$state/refs/clusters" "$state/refs/clusters.new/first"
  mv "$state/refs/clusters.new" "$state/refs/clusters"
  {
    echo "# The clusters (--cluster). The read tool reads the first one, by the secret cluster of the row."
    printf -- '- {id: "pillar-incident:tool-kubernetes-read", config: {kubeconfig: cluster}}\n'
    if [ -s "$state/site/leases.new" ]; then
      printf -- '- id: "pillar-incident:remediation-executor-kubernetes"\n  config:\n    clusters:\n' && cat "$state/site/executor.new"
      printf -- '- id: "pillar-incident:lease-kubernetes"\n  config:\n    clusters:\n' && cat "$state/site/leases.new"
    fi
  } | put "$state/site/clusters.yml"
  rm -f "$state/site/executor.new" "$state/site/leases.new"
  ;;
esac
case $notices in
'') ;;
none) rm -f "$state/site/notices.yml" "$state/refs/notices-url" ;;
*)
  printf %s "$notices" | put "$state/refs/notices-url"
  {
    echo "# Where the notices go (--notices). The classes are those of aiops-base, whose config this one replaces."
    printf -- '- {id: notifier-webhook, config: {url: "${file:notices-url}", %sreceives: [incidents, approvals, digests, pages]}}\n' "${preset:+preset: $preset, }"
  } | put "$state/site/notices.yml"
  ;;
esac
if [ -n "$registries" ]; then
  # The shared script checks the state path, and the host check excludes JSON and .env quotes.
  registry_env=$(
    printf "AIOPS_REGISTRIES='["
    sep=
    printf %s "$registries" | while IFS= read -r one; do
      host=${one%%=*} credentials=
      case $one in
      *=*)
        credentials=$state/patch/registries/$host/config.json # a mount that each site has had since 0.1.0
        registry_file "${one#*=}" "$credentials" 2>/dev/null || die "cannot copy the registry credentials for $host"
        ;;
      esac
      printf '%s{"host":"%s","credentials":"%s"}' "$sep" "$host" "$credentials"
      sep=,
    done || exit 1
    printf "]'"
  )
fi
before= # what the alert router was started with
[ ! -s "$router" ] || before=$(cat "$router")
if [ -n "$health" ]; then
  # The kernel reads it too: the alert router of a tenant has a configuration of its own, which keeps the
  # route. An address of alert-path would be one of the kernel.
  case $health in none | https://*) printf '%s\n' "$health" ;; *) cat "$health" ;; esac | put "$state/refs/platform-health"
  {
    printf 'route:\n  receiver: nobody\n  routes:\n    - receiver: %s\n' "$([ "$health" = none ] && echo nobody || echo platform-health)"
    printf '      matchers: [%s]\n' "'rule_group=\"platform-page-path\"'"
    printf '      group_by: [alertname, key]\n      group_wait: 30s\n      group_interval: 5m\n      repeat_interval: 1h\nreceivers:\n  - name: nobody\n'
    case $health in
    none) ;;
    https://*) printf '  - name: platform-health\n    webhook_configs: [{url: "%s", send_resolved: true, max_alerts: 50}]\n' "$health" ;;
    *)
      printf '  - name: platform-health\n'
      sed 's/^/    /' "$health"
      ;;
    esac
  } | put "$router"
fi

if [ ! -s "$state/db/dashboard-password" ]; then
  [ ! -e "$state/data/kernel-db/PG_VERSION" ] || die "$state has a database that was made with no database for the dashboards: it is the state of another compose file"
  od -An -v -tx1 -N 24 /dev/urandom | tr -d ' \n' | put "$state/db/dashboard-password"
fi
{ printf 'postgres://dashboard:' && cat "$state/db/dashboard-password" && printf '@kernel-db:5432/dashboard?sslmode=disable'; } | put "$state/dashboard-ui/database-url"

if [ -n "$token" ]; then { printf 'Bearer ' && tr -d ' \r\n' < "$token"; } | put "$state/refs/telemetry-authorization"; fi
patch=$here/kernel.patch.yml files=
for f in "$here"/../../../dist/bundles/aiops-stack/rules/*.yaml; do [ ! -f "$f" ] || files="$files $f"; done
rows=
if [ -s "$state/refs/telemetry-authorization" ]; then
  rows=$here/telemetry.patch.yml
  files="$files $here/../../helm/aiops/files/platform-page-path.yaml"
fi
{
  cat "$patch"
  [ -z "$rows" ] || cat "$rows"
  grep -q 'receiver: platform-health' "$router" || cat "$here/nobody.patch.yml"
  for f in people model clusters notices; do [ ! -s "$state/site/$f.yml" ] || cat "$state/site/$f.yml"; done
} | put "$state/patch/aiops.patch.yml"

# One file for each group of a rule file, <file>.<group>, which is what the ruler takes.
rm -rf "$state/rules.new"
mkdir "$state/rules.new"
for f in $files; do
  name=${f##*/}
  awk -v at="$state/rules.new/${name%.yaml}." '
    /^  - name: / { out = at $3; print substr($0, 5) > out; next }
    /^    / && out { print substr($0, 5) > out; next }
    /^[^ #]/ { out = "" }' "$f"
done
rm -rf "$state/rules"
mv "$state/rules.new" "$state/rules"

printf 'AIOPS_ALERT_ROUTER=%s\n' "$router" >> "$state/.env"
if grep -qs 'role: platform-admin' "$state/site/people.yml"; then echo 'AIOPS_ADMINISTRATION=on' >> "$state/.env"; fi
[ -z "$registry_env" ] || printf '%s\n' "$registry_env" >> "$state/.env"
printf '%s\n' "$said" | sed "s|$here/\.\./dev\.yaml|$here/../self-host-full.yaml|g"
if [ -n "$before" ] && [ "$before" != "$(cat "$router")" ]; then
  echo "The receiver of --platform-health is another one, and metrics-store reads it at a start alone:"
  echo "            docker compose --env-file $state/.env -f $here/../self-host-full.yaml up --detach --force-recreate metrics-store"
fi
if ! grep -q 'receiver: platform-health' "$router"; then
  echo "NOBODY HEARS that the kernel is dead or that no page can leave it: --platform-health is none."
elif [ ! -s "$state/refs/telemetry-authorization" ]; then
  echo "THE PAGE PATH IS NOT WATCHED YET: connect.sh, below, makes the token that the kernel needs for it."
else
  cat <<'EOF'
Prove that the platform-health receiver reaches a person, with an aiopsctl whose profile cli lists
            aiops-stack-cli. The alert router has no port on this host, so take an address of its container:
            docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' aiops-self-host-full-metrics-store-1
            aiopsctl platform-health test --url http://<address>:8080/alertmanager
EOF
fi
check=$(grep -E '^(AIOPS_UPDATE_CHECK|DO_NOT_TRACK)=.' "$state/.env" | tr '\n' ' ')
echo "Update check: ${check:-once a day, and first after a whole day, the server asks for the newest version. AIOPS_UPDATE_CHECK=off in front of this script turns it off }(https://github.com/mutex-solutions/aiops-platform/blob/main/docs/update-check.md)"
echo "Both watchers of the page path run on this machine, so its loss tells nobody: a receiver or a monitor outside of it does."
if [ -n "$old" ] && [ "$old" != "$(cat "$state/patch/aiops.patch.yml")" ]; then
  echo "The patch of the kernel is another one, which it reads at a start alone:"
  echo "            docker compose --env-file $state/.env -f $here/../self-host-full.yaml up --detach --force-recreate kernel"
fi
if [ -n "$old" ]; then
  cat <<'EOF'
An upgrade does not turn a tenant-admin into a platform-admin. To grant that role, give --platform-admin
in the line of --issuer. A run with --issuer and without a name that was there takes the role from that person at
the next start, but the last platform-admin stays until there is another one.
EOF
fi

lacks= # what nobody can guess of a site, and what stands still without it
if [ ! -s "$state/site/people.yml" ]; then
  lacks="$lacks
  --issuer, --admin                      nobody can sign in, so nobody asks, approves or hands over a secret"
elif ! grep -q 'role: approver' "$state/site/people.yml"; then
  lacks="$lacks
  --approver, with --issuer and --admin  nobody approves an action, unless the first administrator names one"
fi
if [ ! -s "$state/site/people.yml" ] || ! grep -q 'role: platform-admin' "$state/site/people.yml"; then
  lacks="$lacks
  --platform-admin, with --issuer        no platform-admin is named to manage plugins"
fi
[ -s "$state/site/model.yml" ] || lacks="$lacks
  --model-url, --model, --model-price    no question is answered and no incident is investigated"
if [ ! -s "$state/site/clusters.yml" ]; then
  lacks="$lacks
  --cluster                              no run reads a Kubernetes cluster, and no action is offered"
elif ! grep -q 'lease-kubernetes' "$state/site/clusters.yml"; then
  lacks="$lacks
  --cluster with issuer-token            the clusters are read, and no action is offered"
fi
[ -s "$state/site/notices.yml" ] || lacks="$lacks
  --notices                              the notices of incidents, approvals and digests reach nobody"
[ -z "$lacks" ] || printf 'NOT SET YET, and a later run of this script takes each:%s\n' "$lacks"
who="with the token of an administrator of the site in AIOPS_API_TOKEN"
[ ! -s "$state/site/people.yml" ] || ! grep -q ', login: ' "$state/site/people.yml" || who="as an administrator who signed in before with aiopsctl login http://127.0.0.1:${AIOPS_API_PORT:-8080}"
cat <<EOF
Once the site is up, connect.sh makes the service tokens that the rows of the kernel and the dashboards read the stores with, and
            hands over the secrets of this run, $who:
            $here/../../helm/aiops/connect.sh --state $state
EOF
