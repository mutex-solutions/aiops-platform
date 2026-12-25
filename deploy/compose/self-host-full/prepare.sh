#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Writes what the services of self-host-full.yaml read. The script of dev.yaml writes what the two
# have in common, the secrets and the certificates, and takes every option but the two below; this
# one adds who hears of a dead kernel, the rule files of the release, the database of the dashboards
# and the patch of the profile. A later run keeps every secret.
set -eu
export LC_ALL=C
umask 077

usage() {
  cat <<'EOF'
usage: prepare.sh --platform-health <url|file|none> [--telemetry-token <file>] <options of ../prepare.sh>

  --platform-health <v>      who hears that the kernel is dead or that no page can leave it: the
                             https address of a webhook, a file with the fields of a receiver of the
                             alert router in YAML, such as email_configs, or none for nobody
  --telemetry-token <file>   a service token of the scope metrics:write, by which the kernel writes
                             its own series; until it is given, the page path is not watched

EOF
  "$here/../prepare.sh" --help
}
die() {
  printf 'prepare.sh: %s\n' "$*" >&2
  exit 1
}
here=.
case $0 in */*) here=${0%/*} ;; esac

health= token= state= last= n=$#
while [ "$n" -gt 0 ]; do
  one=$1
  shift
  n=$((n - 1))
  case $one in
  -h | --help) usage; exit 0 ;;
  --platform-health | --telemetry-token)
    [ "$n" -gt 0 ] || die "$one needs a value"
    if [ "$one" = --platform-health ]; then health=$1; else token=$1; fi
    shift
    n=$((n - 1))
    continue
    ;;
  esac
  [ "$last" != --state ] || state=${one%"${one##*[!/]}"}
  last=$one
  set -- "$@" "$one"
done
[ -n "$state" ] || die "--state is required"
router=$state/alert-router.yaml
[ -n "$health" ] || [ -s "$router" ] || die "--platform-health says who hears of a dead kernel: an https address, a file or none (ADR-021)"
case $health in
'' | none) ;;
https://kernel | https://kernel[:/]* | https://gateway | https://gateway[:/]*) die "--platform-health $health is an address of the kernel, which cannot say that it is dead" ;;
https://*) case $health in *[!A-Za-z0-9._~:/?#@!\&\'\(\)*+,\;=%-]*) die "--platform-health $health is no address" ;; esac ;;
*) [ -r "$health" ] || die "--platform-health $health is no https address and no file that can be read" ;;
esac
[ -z "$token" ] || [ -s "$token" ] || die "cannot read a token in $token"

said=$("$here/../prepare.sh" "$@")

put() { cat > "$1.new" && mv -f "$1.new" "$1"; }
if [ -n "$health" ]; then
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
if [ -s "$state/refs/telemetry-authorization" ]; then
  { cat "$patch" && cat "$here/telemetry.patch.yml"; } | put "$state/patch/aiops.patch.yml"
  files="$files $here/../../helm/aiops/files/platform-page-path.yaml"
else
  put "$state/patch/aiops.patch.yml" < "$patch"
fi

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
printf '%s\n' "$said" | sed "s|$here/\.\./dev\.yaml|$here/../self-host-full.yaml|g"
if ! grep -q 'receiver: platform-health' "$router"; then
  echo "NOBODY HEARS that the kernel is dead or that no page can leave it: --platform-health is none."
elif [ ! -s "$state/refs/telemetry-authorization" ]; then
  cat <<EOF
THE PAGE PATH IS NOT WATCHED YET: once the site is up, make a token with
            aiopsctl service-token create --name kernel-telemetry --scope metrics:write
            and give it to this script by --telemetry-token, then start kernel and alert-rules again
EOF
else
  echo "Prove that the platform-health receiver reaches a person: aiopsctl platform-health test"
fi
echo "Both watchers of the page path run on this machine, so its loss tells nobody: a receiver or a monitor outside of it does."
