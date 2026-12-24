#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Installs the agent on a Linux host with systemd: enrols the host, installs the pinned
# upstream package at the SHA-256 that the enrolment answers, writes the one local
# configuration and starts the unit (04-c3-agent-fleet-gateway.md §2.1, §2.2 inst, §5.1).
# It runs from its own directory, beside facts.sh, watchdog.sh and units/. AIOPS_ROOT is
# the root of a test, under which it reads and writes every path of the host.
set -eu
export LC_ALL=C

usage() {
  cat <<'EOF'
usage: install.sh --edge-url <url> (--token <token> | --token - | --token-file <file>) [--attr <name>=<value>]... [--package-source <url>]
       install.sh --re-enrol [--attr <name>=<value>]...
       install.sh --upgrade [--package-source <url>] [--attr <name>=<value>]...
       install.sh --uninstall

  --edge-url <url>        the https address of the gateway
  --token <token>         the bootstrap token; - reads it from standard input, which
  --token-file <file>     as a file does keeps it out of the list of processes
  --attr <name>=<value>   an attribute of the host, such as env=prod; given again on a later
                          run, the attributes of that run replace all earlier ones
  --package-source <url>  a mirror that holds the package under its upstream file name
                          (https, http or file); the default is the upstream release
  --re-enrol              replaces the client secret, by the one the host has; the agent
                          goes on with no restart
  --upgrade               does that and installs the package version that the edge pins
  --uninstall             stops the agent and removes what this script wrote; the package
                          stays

A run on a host that is enrolled enrols nothing again: it finishes what an earlier run left
and writes what differs.
EOF
}

say() { printf '%s\n' "$*"; }
die() {
  printf 'install.sh: %s\n' "$*" >&2
  exit 1
}
refuse() {
  printf 'install.sh: %s\n' "$*" >&2
  usage >&2
  exit 2
}

case $0 in */*) here=${0%/*} ;; *) here=. ;; esac
root=${AIOPS_ROOT:-}
etc=$root/etc/aiops-agent
secret_file=$etc/client_secret
env_file=$etc/agent.env
config=$root/etc/alloy/config.alloy
systemd=$root/etc/systemd/system
libexec=$root/usr/local/libexec/aiops-agent
pending=$etc/.pending # there from the first change of a run to its restart
mark='// Written by install.sh of the aiops agent; the fleet serves everything else.'
umask 022

# is VALUE PATTERN: VALUE is one line that the extended pattern matches whole. printf is
# of the shell, so a value is in no argument of a program.
is() { [ "$(printf '%s\n' "$1" | grep -Ec "^($2)\$")" = 1 ] && [ "$(printf '%s\n' "$1" | grep -c '')" = 1 ]; }

url_pattern='[][A-Za-z0-9.:-]+(/[A-Za-z0-9._~/%-]*)?'

action=install edge= token= token_file= source= attrs= newline='
'
one_action() {
  [ "$action" = install ] || refuse "--$action and --$1 are two actions"
  action=$1
}

# attribute NAME=VALUE: one more line of attrs, "name" = "value", as the configuration
# holds it. JSON reads the same two strings, since the one escape is a backslash.
attribute() {
  name=${1%%=*} value=${1#*=}
  [ "$name" != "$1" ] || refuse "--attr: an attribute is <name>=<value>"
  is "$name" '[A-Za-z_][A-Za-z0-9_.-]*' || refuse "--attr: the name of an attribute is of letters, digits and _ . -"
  case $name in collector.* | host.*) refuse "--attr $name: the agent reports it itself" ;; esac
  [ -z "$(printf %s "$value" | tr -cd '[:cntrl:]' | tr '\n' x)" ] || refuse "--attr $name: the value holds a control character"
  case $newline$attrs in *"$newline\"$name\" = "*) refuse "--attr $name is given twice" ;; esac
  attrs=$attrs"\"$name\" = \"$(printf %s "$value" | sed 's/[\\"]/\\&/g')\",$newline"
}

given=$#
while [ $# -gt 0 ]; do
  case $1 in
  --re-enrol | --upgrade | --uninstall) one_action "${1#--}" ;;
  --token | --token-file | --edge-url | --attr | --package-source)
    [ $# -gt 1 ] || refuse "$1 needs a value"
    case $1 in
    --token) token=$2 ;;
    --token-file) token_file=$2 ;;
    --edge-url) edge=${2%/} ;;
    --attr) attribute "$2" ;;
    --package-source) source=${2%/} ;;
    esac
    shift
    ;;
  -h | --help)
    usage
    exit 0
    ;;
  # By its place alone, since the token may be in it, whole or behind an option.
  *) refuse "argument $((given - $# + 1)) is no option of this script: a value is an argument of its own" ;;
  esac
  shift
done

if [ "$action" = install ]; then
  [ -n "$edge" ] || refuse "--edge-url is required"
  [ -n "$token$token_file" ] || refuse "--token or --token-file is required"
elif [ -n "$token$token_file" ]; then
  refuse "--$action takes no token: it uses the client secret of the host"
fi
[ -z "$edge" ] || is "$edge" "https://$url_pattern" || refuse "--edge-url is not an https address"
[ -z "$source" ] || is "$source" '(https?|file)://[^" \\]+' || refuse "--package-source is not an https, http or file address"

[ "$(uname -s)" = Linux ] || die "this installer is for Linux"
[ "$(id -u)" = 0 ] || die "run it as root"
command -v systemctl > /dev/null || die "this host has no systemctl: the agent runs as a systemd unit"

ours() { [ -f "$config" ] && [ "$(head -n 1 "$config")" = "$mark" ]; }

uninstall() {
  if [ -f "$systemd/aiops-agent-watchdog.timer" ]; then
    systemctl disable --now aiops-agent-watchdog.timer || say "aiops-agent-watchdog.timer did not stop; does systemd run here?"
  fi
  if [ -f "$systemd/alloy.service.d/aiops.conf" ]; then
    systemctl disable --now alloy.service || say "alloy.service did not stop; is its package still there?"
  fi
  if ours; then rm -f "$config"; fi
  rm -f "$systemd/alloy.service.d/aiops.conf" "$systemd/aiops-agent-watchdog.service" "$systemd/aiops-agent-watchdog.timer" \
    "$libexec/facts.sh" "$libexec/watchdog.sh" "$env_file" "$secret_file" "$secret_file.new" "$pending" \
    "$root/run/aiops-agent/facts.env" "$root/run/aiops-agent/watchdog"
  for dir in "$systemd/alloy.service.d" "$libexec" "$etc" "$root/run/aiops-agent"; do
    rmdir "$dir" 2> /dev/null || : # one that holds something else stays
  done
  systemctl daemon-reload || say "systemd did not read its units again"
  say "The configuration of the agent is removed. The package alloy stays: remove it with the package manager, and revoke the agent in the fleet."
}
if [ "$action" = uninstall ]; then
  if [ -d "$etc" ] || [ -d "$libexec" ] || [ -f "$systemd/alloy.service.d/aiops.conf" ]; then
    uninstall
  else
    say "Nothing of this installer is on the host."
  fi
  exit 0
fi

for file in facts.sh watchdog.sh units/aiops.conf units/aiops-agent-watchdog.service units/aiops-agent-watchdog.timer; do
  [ -r "$here/$file" ] || die "$here/$file is missing: run install.sh from its own directory"
done
command -v curl > /dev/null || die "curl is not installed"
command -v sha256sum > /dev/null || die "sha256sum is not installed"
if [ -e "$config" ] && ! ours && [ ! -e "$pending" ]; then
  die "$config was not written by this installer: this host runs an agent of its own. Move that file away to go on"
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/aiops-agent.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

enrolled= agent= stored=
if [ -s "$secret_file" ] && [ -r "$env_file" ]; then
  enrolled=yes
  agent=$(sed -n 's/^AIOPS_AGENT_ID=//p' "$env_file")
  stored=$(sed -n 's/^AIOPS_EDGE_URL=//p' "$env_file")
fi
[ "$action" = install ] || [ -n "$enrolled" ] || die "this host is not enrolled: install with a bootstrap token first"
edge=${edge:-$stored}

# The attributes of an earlier run stand where this one gives none.
if [ -z "$attrs" ] && ours; then
  attrs=$(sed -n '/^  attributes = {$/,/^    "host.kernel" /p' "$config" | sed '1d;$d;s/^    //')
  attrs=$attrs${attrs:+$newline}
fi

# fetch FILE: runs curl on the options of $tmp/curl, a file of mode 0600, so that no
# secret and no address of a mirror is in an argument; prints the status of the answer. A
# configuration of curl on the host may name a proxy or an authority, but it does not turn the
# check of a certificate off.
fetch() { curl -sS --no-insecure --connect-timeout 15 --config "$tmp/curl" -o "$1" -w '%{http_code}'; }

# answer KEY: a string of the enrol answer, of which no two share a key. A quote or a line
# in one leaves a value that no pattern below takes.
answer() {
  tr -d '\r\n' < "$tmp/answer" | sed -n 's/.*"'"$1"'" *: *"\([^"]*\)".*/\1/p' | sed 's/\\u0026/\&/g;s/\\\//\//g'
}

enrol() {
  if [ -n "$token_file" ]; then
    [ -r "$token_file" ] || die "cannot read the file that --token-file names"
    token=$(cat "$token_file")
  elif [ "$token" = - ]; then
    token=$(cat)
  fi
  AIOPS_ROOT=$root /bin/sh "$here/facts.sh" "$tmp/facts"
  fact() { sed -n "s/^AIOPS_$1=//p" "$tmp/facts"; }
  machine=
  if [ -r "$root/etc/machine-id" ]; then machine=$(tr -cd 'A-Za-z0-9-' < "$root/etc/machine-id"); fi
  host=$(uname -n | sed 's/[\\"]/\\&/g')
  printf '{"hostname":"%s","machineId":"%s","os":"linux","arch":"%s","distro":"%s","kernel":"%s","kind":"host","attributes":{%s}}\n' \
    "$host" "$machine" "$(fact ARCH)" "$(fact DISTRO)" "$(fact KERNEL)" \
    "$(printf %s "$attrs" | sed 's/" = "/":"/' | tr -d '\n' | sed 's/,$//')" > "$tmp/body"
  (
    umask 077
    printf 'url = "%s/v1/enrol"\nproto = "=https"\nmax-time = 60\nheader = "Content-Type: application/json"\ndata-binary = "@%s"\n' \
      "$edge" "$tmp/body"
    if [ "$action" = install ]; then
      is "$token" '[A-Za-z0-9._~+/=-]+' || die "the bootstrap token is empty or malformed"
      printf 'header = "Authorization: Bearer %s"\n' "$token"
    else
      printf 'user = "%s:%s"\n' "$agent" "$(cat "$secret_file")"
    fi
  ) > "$tmp/curl"
  : > "$tmp/answer"
  status=$(fetch "$tmp/answer") || die "$edge does not answer"
  case $status in
  200) ;;
  401)
    [ "$action" = install ] || die "the edge refused the client secret of this host (401): remove $secret_file and install again with a bootstrap token"
    die "the edge refused the bootstrap token (401)"
    ;;
  403) die "the edge refused this address: it is outside the range of the token (403)" ;;
  409)
    [ "$action" = install ] || die "a rotation of this host is under way (409): both secrets of the agent are in use, so nothing is changed; try again when the older one is not"
    die "the bootstrap token has no use left (409)"
    ;;
  429) die "the edge takes no more enrolments for now (429): try again later" ;;
  *) die "the edge answered $status to the enrolment" ;;
  esac

  id=$(answer agentId) secret=$(answer clientSecret) edge=$(answer edgeUrl)
  version=$(answer version) format=$(answer format) url=$(answer url) sum=$(answer sha256)
  edge=${edge%/}
  is "$id" '[A-Za-z0-9][A-Za-z0-9._-]*' && is "$secret" '[A-Za-z0-9_-]{43,}' && is "$edge" "https://$url_pattern" &&
    is "$version" '[0-9][A-Za-z0-9.+~-]*' && is "$format" 'deb|rpm' && is "$url" 'https://[^" \\]+' && is "$sum" '[0-9a-f]{64}' ||
    die "the edge answered no enrolment that this installer reads"
  [ -z "$enrolled" ] || [ "$id" = "$agent" ] || die "the edge answered the agent $id for this host, which is $agent: nothing is changed"
}

# running: the version of the installed package, or nothing.
running() {
  case $format in
  deb) dpkg-query -W -f '${Status} ${Version}' alloy 2> /dev/null | sed -n 's/^install ok installed //p' ;;
  rpm) rpm -q --qf '%{VERSION}' alloy 2> /dev/null || : ;;
  esac
}

# package: fetches the package of the answer and installs it, unless the host runs it. The
# sum came over TLS from the edge, so it is what a mirror, a redirect and a signature that
# the host has no key for are held against; nothing reads the file before it is checked.
package() {
  case $format in deb) manager=dpkg ;; *) manager=rpm ;; esac
  command -v "$manager" > /dev/null || die "the edge answered a package of the format $format and this host has no $manager"
  case $(running) in "$version" | "$version"-*) return ;; esac
  name=${url%%[?#]*} name=${name##*/}
  from=${source:+$source/$name}
  from=${from:-$url}
  case $from in
  https:*) proto='=https' ;;
  http:*) proto='=http,https' ;;
  *) proto='=file' ;;
  esac
  printf 'url = "%s"\nproto = "%s"\nproto-redir = "=http,https"\nlocation\nfail\nmax-time = 1800\n' "$from" "$proto" > "$tmp/curl"
  fetch "$tmp/agent.$format" > /dev/null || die "cannot fetch the package $name"
  got=$(sha256sum "$tmp/agent.$format" | cut -d ' ' -f 1)
  [ "$got" = "$sum" ] || die "the package $name has the sha256 $got, and the edge pins $sum: nothing is installed"
  begin
  case $format in
  deb) DEBIAN_FRONTEND=noninteractive dpkg --force-confold -i "$tmp/agent.deb" ;;
  rpm) rpm -U --oldpackage --nosignature "$tmp/agent.rpm" ;;
  esac
}

# begin marks the host as changed until the restart, which a run that finds the mark owes.
begin() {
  mkdir -p "$etc"
  chmod 700 "$etc"
  : > "$pending"
}

# put FILE: replaces FILE by standard input, by a rename, where the two differ.
put() {
  mkdir -p "${1%/*}"
  cat > "$1.new"
  if cmp -s "$1.new" "$1"; then
    rm -f "$1.new"
  else
    begin
    mv -f "$1.new" "$1"
  fi
}

configuration() {
  cat <<EOF
$mark
remotecfg {
  url            = sys.env("AIOPS_EDGE_URL") + "/fleet"
  id             = sys.env("AIOPS_AGENT_ID")
  name           = constants.hostname
  poll_frequency = "1m"
  attributes = {
$(printf %s "$attrs" | sed 's/^/    /')
    "host.kernel" = sys.env("AIOPS_KERNEL"),
    "host.btf"    = sys.env("AIOPS_BTF"),
    "host.distro" = sys.env("AIOPS_DISTRO"),
    "host.arch"   = sys.env("AIOPS_ARCH"),
    "host.cgroup" = sys.env("AIOPS_CGROUP"),
  }
  oauth2 {
    client_id          = sys.env("AIOPS_AGENT_ID")
    client_secret_file = "/etc/aiops-agent/client_secret"
    token_url          = sys.env("AIOPS_EDGE_URL") + "/oauth2/token"
    scopes             = ["fleet"]
  }
}
EOF
}

secret=
if [ "$action" != install ] || [ -z "$enrolled" ]; then
  enrol
  if [ "$action" != re-enrol ]; then package; fi
  agent=$id
else
  edge=$stored
  say "This host is enrolled as $agent at $edge."
fi

put "$libexec/facts.sh" < "$here/facts.sh"
put "$libexec/watchdog.sh" < "$here/watchdog.sh"
put "$systemd/alloy.service.d/aiops.conf" < "$here/units/aiops.conf"
put "$systemd/aiops-agent-watchdog.service" < "$here/units/aiops-agent-watchdog.service"
put "$systemd/aiops-agent-watchdog.timer" < "$here/units/aiops-agent-watchdog.timer"
configuration | sed '/^$/d' | put "$config"
printf 'AIOPS_AGENT_ID=%s\nAIOPS_EDGE_URL=%s\n' "$agent" "$edge" | put "$env_file"
if [ -n "$secret" ]; then
  # The secret last, whole on disk before its name: a run that dies before the rename
  # leaves the one that the edge still takes. An agent that runs reads the file again by
  # itself, so a new secret alone needs no restart (ADR-001 decision 4).
  [ "$action" = re-enrol ] || begin
  rm -f "$secret_file.new"
  (
    umask 077
    printf %s "$secret" > "$secret_file.new"
  )
  sync
  mv -f "$secret_file.new" "$secret_file"
fi

if [ -e "$pending" ]; then
  systemctl daemon-reload
  systemctl enable alloy.service aiops-agent-watchdog.timer
  systemctl restart alloy.service
  systemctl start aiops-agent-watchdog.timer
  rm -f "$pending"
else
  systemctl enable --now alloy.service aiops-agent-watchdog.timer
fi
say "The agent $agent runs and reports to $edge."
