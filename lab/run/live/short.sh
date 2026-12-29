#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# The way of a user who tries a model on the platform and shares how it did (ADR-070 decisions 1 to 5): six cases
# on one machine, on a site that is made for them and taken away again. docs/leaderboard.md goes through it.
# Run it in a checkout of the tag of the release, as a user who may use Docker and sudo, and not as root.
set -eu
export LC_ALL=C
umask 077

usage() {
  cat >&2 <<'EOT'
usage: short.sh up --dir <new directory> --release <directory of the release> --url <base URL> --model <id at the server> \
         --name <public name> --served hosted|own [--key <file>] [--price <in,cached,out>] [--usd <a day>] [--tokens <context,answer>] \
         [--thinking on|off] [--quantisation <word>] [--answer-format json_object] [--extra '<JSON object>']
       short.sh run --dir <directory> [--rounds 1|2|3]
       short.sh down --dir <directory>

  up    tries the requests of an investigation on the server, makes an empty site, a cluster with a small shop and an
        issuer, and asks the model one question
  run   runs the six cases as often as they lack a round, and writes the file to share
  down  takes all of it away, and keeps the records, the results and the file to share

  --price is in dollars for a million tokens (default: 0,0,0), and --usd the limit of a day (default: 20), which holds
  where there is a price. --tokens is what the model takes and answers (default: 32768,4096). --name is what others will
  read; the id at the server, its address and the key stay in the directory.
EOT
  exit 2
}
say() { printf '\n%s %s\n' "$(date +%T)" "$*" >&2; }
die() { printf 'short.sh: %s\n' "$*" >&2; exit 1; }
# is WHAT VALUE PATTERN: VALUE is one line that the pattern matches whole.
is() { { printf '%s\n' "$2" | grep -Eqx "$3" && [ "$(printf '%s\n' "$2" | grep -c '')" = 1 ]; } || die "$1 is not of the form $3"; }

here=.
case $0 in */*) here=${0%/*} ;; esac
here=$(cd "$here" && pwd)
root=$(cd "$here/../../.." && pwd)
project=aiops-self-host-full
[ $# -gt 0 ] || usage
do=$1 dir= release= url= model= name= served= key= price=0,0,0 usd=20 tokens=32768,4096 thinking= quantisation= format= extra= rounds=1
shift
while [ $# -gt 0 ]; do
  [ $# -gt 1 ] || usage
  case $do$1 in
  up--dir | run--dir | down--dir) dir=${2%/} ;;
  up--release) release=$2 ;;
  up--url) url=$2 ;;
  up--model) model=$2 ;;
  up--name) name=$2 ;;
  up--served) served=$2 ;;
  up--key) key=$2 ;;
  up--price) price=$2 ;;
  up--usd) usd=$2 ;;
  up--tokens) tokens=$2 ;;
  up--thinking) thinking=$2 ;;
  up--quantisation) quantisation=$2 ;;
  up--answer-format) format=$2 ;;
  up--extra) extra=$2 ;;
  run--rounds) rounds=$2 ;;
  *) usage ;;
  esac
  shift 2
done
path='/[A-Za-z0-9._/@+-]+'
[ -n "$dir" ] || usage
is --dir "$dir" "$path"
[ "$(id -u)" != 0 ] || die "run it as a user who may use Docker and sudo, and not as root"
# Nothing that is set for another site holds here: Compose takes it before the .env of this one.
for one in $(env | sed -nE 's/^((AIOPS|COMPOSE|SITE)_[A-Z_]*|DO_NOT_TRACK)=.*/\1/p'); do unset "$one"; done

compose() { docker compose -p "$project" --env-file "$dir/site/.env" -f "$root/deploy/compose/self-host-full.yaml" "$@"; }
prepare() { "$root/deploy/compose/self-host-full/prepare.sh" --home "$dir/aiops" --state "$dir/site" "$@" >> "$dir/lab/up.txt"; }
connect() { "$root/deploy/helm/aiops/connect.sh" --state "$dir/site" >> "$dir/lab/up.txt"; }
kubectl() { "$root/lab/estate/bin/kubectl" "$@" >> "$dir/lab/up.txt"; }
# person takes a new token of the administrator, which holds for twelve hours.
person() {
  AIOPS_API_TOKEN=$("$dir/people/people" token "$dir/people" admin)
  export AIOPS_API_TOKEN
  printf 'Authorization: Bearer %s\n' "$AIOPS_API_TOKEN" > "$dir/lab/header"
}
# answers CURL ARGUMENTS: waits until the site answers with a success, for five minutes.
answers() {
  i=0
  until curl -fsS --noproxy '*' -m 5 -o /dev/null "$@" 2> /dev/null; do
    i=$((i + 1))
    [ "$i" -lt 150 ] || die "the site does not answer: docker logs $project-kernel-1"
    sleep 2
  done
}

# tagged: the checkout is that of the release $version, whose cases, scripts and grader a result says that it is of.
tagged() {
  commit=$(git -C "$root" rev-parse HEAD) || die "$root is no checkout"
  [ "$commit" = "$(git -C "$root" rev-parse --verify --quiet "v$version^{commit}")" ] || die "the checkout is not at the tag of the release: git checkout v$version"
  [ -z "$(git -C "$root" status --porcelain --untracked-files=no)$(git -C "$root" status --porcelain --untracked-files=normal -- lab)" ] ||
    die "the checkout has a file that was changed or added, so it is not v$version: git status"
}
# estate makes the cluster and its shop, or what is missing of them.
estate() { sudo env "PATH=$PATH" HOME=/root GOFLAGS=-mod=readonly "$root/lab/estate/up.sh" --state "$dir/estate" --ingest-token "$dir/lab/shop-deploy.token" >&2; }
# server QUESTION FIELDS: the server of the model answers a request with these fields, sent as the site sends it. The key
# goes in on standard input, and in no argument.
server() {
  most=${tokens#*,} more=${extra#?}
  [ $((most * 2)) -le "${tokens%,*}" ] || most=$((${tokens%,*} / 2)) # a server refuses more than both have room for
  more=${more%?}
  case $more in *[!\ ]*) more=,$more ;; esac
  body="{\"model\":\"$model\",\"messages\":[{\"role\":\"user\",\"content\":\"$1\"}],\"max_tokens\":$most,\"stream\":true,\"stream_options\":{\"include_usage\":true},$2$more}"
  said=$({ [ -z "$key" ] || printf 'Authorization: Bearer %s\n' "$(tr -d '\r\n' < "$key")"; } |
    curl -sS --noproxy '*' -m 300 -H @- -H 'Content-Type: application/json' -d "$body" -w '\n%{http_code}' "${url%/}/chat/completions" 2>&1) || :
  case $said in *'"choices"'*200) ;; *) die "the server refuses a request that every investigation may need, or does not answer. Nothing was made yet.
It was asked for $2
It said: $(printf '%.600s' "$said")
Where it does not know the answer format, use --answer-format json_object, and --extra for a field that it wants" ;; esac
}

up() {
  for one in "$release" "$url" "$model" "$name" "$served"; do [ -n "$one" ] || die "up needs --dir, --release, --url, --model, --name and --served"; done
  word='[A-Za-z0-9][A-Za-z0-9._-]*'
  is --url "$url" 'https?://[A-Za-z0-9.:/_-]+'
  case $url in *://localhost* | *://127.*) die "--url: the site runs in containers, which do not reach the loopback address: give another one of this machine, and have the server listen there" ;; esac
  is --model "$model" '[A-Za-z0-9._:/@+-]+'
  is --name "$name" "$word(/$word)?(:$word)?"
  [ ${#name} -le 80 ] || die "--name has more than 80 characters"
  if printf '%s\n' "$name" | grep -Eq '[0-9]+([.][0-9]+){3}'; then die "--name holds an address, and everybody will read it"; fi
  if printf '%s\n' "$name" | grep -Eq ':[0-9]+$|[.][A-Za-z]+/'; then die "--name holds a port or the name of a machine, and everybody will read it"; fi
  is --served "$served" 'hosted|own'
  is --price "$price" '[0-9]+([.][0-9]+)?(,[0-9]+([.][0-9]+)?){2}'
  is --usd "$usd" '[0-9]+([.][0-9]+)?'
  is --tokens "$tokens" '[1-9][0-9]{0,6},[1-9][0-9]{0,6}'
  is --thinking "$thinking" '(on|off)?'
  is --quantisation "$quantisation" '([A-Za-z0-9][A-Za-z0-9._-]{0,23})?'
  is --answer-format "$format" '(json_schema|json_object)?'
  is --extra "$extra" '(\{[]A-Za-z0-9 _.,:/"{}[-]*\})?'
  [ -z "$key" ] || [ -s "$key" ] || die "--key names no file with a key"

  for one in docker sudo go git helm curl openssl systemctl; do command -v "$one" > /dev/null || die "$one is not installed"; done
  release=$(cd "$release" && pwd) || die "--release is no directory"
  is --release "$release" "$path"
  is "the path of the checkout" "$root" "$path"
  set -- "$release"/aiops-agent-*.tgz
  [ $# -eq 1 ] && [ -s "$1" ] || die "$release does not have the one file aiops-agent-<version>.tgz"
  chart=$1 version=${1##*/aiops-agent-}
  version=${version%.tgz}
  is "the version of $chart" "$version" '(0|[1-9][0-9]*)([.](0|[1-9][0-9]*)){2}'
  for one in images.txt aiopsctl/aiopsctl aiopsctl/bootstrap.sql; do [ -s "$release/$one" ] || die "$release has no $one"; done
  image=$(head -n 1 "$release/images.txt")
  is "the first line of images.txt" "$image" '[a-z0-9][A-Za-z0-9._:/-]*@sha256:[0-9a-f]{64}'
  tagged
  case $dir/ in "$root"/*) die "--dir is in the checkout, which stays as it is" ;; esac
  [ ! -e "$dir" ] || { [ -d "$dir" ] && [ -z "$(ls -A "$dir")" ]; } || die "$dir is there and is not empty"
  there=$(docker ps --all --filter "label=com.docker.compose.project=$project" --format '{{.Names}}') || die "Docker does not answer"
  [ -z "$there" ] || die "this machine has a site of $project already, and up touches no other site"
  there=$(docker ps --all --format '{{.Names}}') || die "Docker does not answer"
  if printf '%s\n' "$there" | grep -Eqx 'shop-east-control-plane|shop-people'; then die "this machine has a cluster shop-east or an issuer shop-people already, and up touches no other one"; fi
  if systemctl is-active --quiet shop-git.service; then die "this machine runs the service shop-git of another cluster already: systemctl stop shop-git.service"; fi
  for one in 3000 6443 8080 8081 8443; do # of the site and the cluster, on the loopback address. 7 is that nobody listens
    there=0
    curl -s --noproxy '*' -m 2 -o /dev/null "http://127.0.0.1:$one" || there=$?
    [ "$there" = 7 ] || die "a program of this machine listens on the port $one, which the site or the cluster needs"
  done
  # A question of a person has no form for its answer, so the one that the site asks below does not show this.
  server 'Call the function look.' '"tools":[{"type":"function","function":{"name":"look","description":"Looks at the shop.","parameters":{"type":"object","properties":{}}}}]'
  if [ "$format" = json_object ]; then
    server 'Answer with the JSON object {}.' '"response_format":{"type":"json_object"}'
  else
    server 'Answer with a JSON object whose field ok is true.' '"response_format":{"type":"json_schema","json_schema":{"name":"answer","schema":{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}}}'
  fi

  # From here on there is something to take away, and down does so with no more than the first file.
  mkdir -p "$dir"
  printf '%s\n' "$version" "$name" > "$dir/.short"
  ended=
  trap '[ "$ended" = yes ] || printf "\nshort.sh: up did not end. What it made stays until: %s down --dir %s\n" "$0" "$dir" >&2' EXIT
  trap 'exit 1' HUP INT TERM
  mkdir -p "$dir/aiops/profiles/cli" "$dir/lab/cluster" "$dir/people" "$dir/bin"
  export AIOPS_HOME="$dir/aiops" AIOPS_UPDATE_CHECK=off AIOPS_API_URL=http://127.0.0.1:8080 PATH="$release/aiopsctl:$PATH"

  say "1 of 5: the programs, some minutes"
  echo 'bundles: [aiops-core, aiops-cli, aiops-stack-cli]' > "$dir/aiops/profiles/cli/profile.yaml"
  aiopsctl dist use "$image" >&2
  (cd "$root" && go build -trimpath -o "$dir/bin/live" ./lab/run/live && CGO_ENABLED=0 go build -trimpath -o "$dir/people/people" ./lab/estate/people)
  "$dir/people/people" make "$dir/people"
  {
    for one in /etc/ssl/certs/ca-certificates.crt /etc/pki/tls/certs/ca-bundle.crt /etc/ssl/ca-bundle.pem /etc/ssl/cert.pem; do
      if [ -s "$one" ]; then cat "$one" && echo && break; fi
    done
    cat "$dir/people/cert.pem"
  } > "$dir/lab/authorities.pem"

  say "2 of 5: the site, 5 to 10 minutes"
  prepare --bootstrap "$release/aiopsctl/bootstrap.sql" --edge-host gateway --platform-health none \
    --issuer https://people:9443 --admin admin --authorities "$dir/lab/authorities.pem" \
    --model-url "$url" --model "$model" --model-price "$price" --model-tokens "$tokens" ${key:+--model-key "$key"}
  compose up --detach
  # The image of the database is there already, and the program needs nothing of it.
  docker run --detach --name shop-people --restart unless-stopped --network "${project}_routed" --network-alias people \
    --user "$(id -u):$(id -g)" --cap-drop ALL --security-opt no-new-privileges:true --volume "$dir/people:/people:ro" \
    --entrypoint /people/people "$(docker inspect -f '{{.Config.Image}}' "$project-kernel-db-1")" serve /people > /dev/null
  person
  connect
  sed -n 's/.*"certificate": *"\([^"]*\)".*/\1/p' "$dir/aiops"/run/admin.json | sed 's/\\n/\
/g' > "$dir/lab/admin.pem"
  aiopsctl service-token create --name desk --scope metrics:read --scope logs:read --scope traces:read > "$dir/lab/desk.token"
  curl -fsS --noproxy '*' --cacert "$dir/lab/admin.pem" -H "@$dir/lab/header" -X PUT "https://127.0.0.1:8081/v1/admin/bindings/aiops-service%23desk/viewer"
  SSL_CERT_FILE="$dir/lab/admin.pem" AIOPS_API_URL=https://127.0.0.1:8081 aiopsctl ingest-token create --name shop-deploy > "$dir/lab/shop-deploy.token"
  aiopsctl agent token create --ttl 24h --uses 1 > "$dir/lab/shop-east.token"

  say "3 of 5: the cluster and its shop, some 10 minutes. sudo may ask for your password"
  estate
  echo https://shop-east-control-plane:6443 > "$dir/lab/cluster/server"
  sudo cat "$dir/estate/cluster-ca.pem" > "$dir/lab/cluster/ca.crt"
  sudo cat "$dir/estate/reader.token" > "$dir/lab/cluster/read-token"
  sudo cat "$dir/estate/kubeconfig" > "$dir/lab/kubeconfig"
  prepare --cluster "shop-east=$dir/lab/cluster"
  person
  connect
  compose up --detach --force-recreate kernel alert-rules dashboard-ui
  answers --insecure https://127.0.0.1:8081/healthz # the certificate is another one after each start

  say "4 of 5: the agent of the cluster"
  aiopsctl agent render --profile agent-k8s --edge-url https://gateway:8443 --cluster shop-east --ca "$dir/site/tls/ca.pem" > "$dir/lab/agent.yaml"
  kubectl create namespace telemetry
  printf 'apiVersion: v1\nkind: Secret\nmetadata: {name: aiops-agent-token, namespace: telemetry}\ndata: {token: %s}\n' "$(tr -d '\r\n' < "$dir/lab/shop-east.token" | base64 -w 0)" | kubectl apply -f -
  KUBECONFIG=$dir/lab/kubeconfig helm install aiops-agent "$chart" -n telemetry -f "$dir/lab/agent.yaml" --set enrol.tokenSecret=aiops-agent-token >> "$dir/lab/up.txt"

  say "5 of 5: the model"
  set -- "$here/bind.sh" "$dir/site" "$model" "$url" "${tokens%,*}" "${tokens#*,}" "$price" "$usd"
  [ -z "$format$extra" ] || set -- "$@" "${format:-json_schema}"
  [ -z "$extra" ] || set -- "$@" "$extra"
  bind=$(printf ", '%s'" "$@") # none of them holds a quote of this kind
  more=false
  [ -z "$extra" ] || more=true
  cat > "$dir/lab/site.yaml" <<EOT
# Written by short.sh. bind is how the site takes the model. Behind the prices it has the limit in dollars a day, which may
# change at any time. What else changes there changes in model too, before the first case: a result has one of each.
version: 1
product:
  commit: "$commit"
  digest: "${image#*@}"
  harness: {id: aiops/harness-native, version: $(sed -n 's/^version: //p' "$root/plugins/harness-native/plugin.yaml")}
api: {url: "http://127.0.0.1:8080", token: "$dir/lab/desk.token"}
stores: {url: "https://127.0.0.1:8443", ca: "$dir/site/tls/ca.pem", token: "$dir/lab/desk.token", metrics: /prometheus}
database: "$dir/lab/database"
cluster:
  url: https://127.0.0.1:6443
  ca: "$dir/estate/cluster-ca.pem"
  token: "$dir/estate/reader.token"
  tree: "$dir/estate/git/shop.git"
  path: "$root/lab/estate/bin"
arms:
  - name: mine
    bind: [${bind#, }]
    model: {unpinned: true, repository: "$name", server: $served, quantisation: "$quantisation", thinking: "$thinking", contextTokens: ${tokens%,*}, answerTokens: ${tokens#*,}, answerFormat: ${format:-json_schema}, extraFields: $more}
waits: {alert: 25m}
EOT
  ended=yes
  person
  if ! { "$@" && answers -H "@$dir/lab/header" http://127.0.0.1:8080/v1/incidents && aiopsctl ask 'Which workloads run in the namespace shop?'; }; then
    die "the site stands and the model gave no answer, for the reason above or in: docker logs $project-kernel-1
Take all away with down, and begin again."
  fi
  say "the site stands and the model has answered. Next, about 1 hour 45 for a round:
  $0 run --dir $dir"
}

# measured CASE: how many runs of it the board counts, as Measured in lab/eval/table.go says.
measured() {
  grep "^{\"reading\":\"try\",\"case\":\"$1\"," "$dir/results.jsonl" | grep -E '"outcome":"(right|wrong|unresolved|unread|no-answer)"' | grep -v '"stoppedBy":"budget"' |
    sed -e '/"stoppedBy":"running"/b' -e '/"outcome":"no-answer".*"usage":{"steps":0,/d' | grep -c '' || :
}
grade() { (cd "$root" && go run ./lab/eval/cmd/grade run lab) < "$dir/records.jsonl" > "$dir/results.jsonl" || die "$dir/records.jsonl cannot be graded, for the reason above"; }

rounds() {
  is --rounds "$rounds" '[1-3]'
  [ -s "$dir/.short" ] && [ -s "$dir/lab/site.yaml" ] || die "$dir is no directory in which up came to its end"
  { read -r version && read -r name; } < "$dir/.short"
  again="What there is is kept, and the same command goes on: $0 run --dir $dir --rounds $rounds"
  tagged
  address=$(docker inspect -f "{{(index .NetworkSettings.Networks \"${project}_store\").IPAddress}}" "$project-kernel-db-1") && [ -n "$address" ] || die "the site does not run"
  printf 'postgres://postgres:%s@%s:5432/aiops?sslmode=disable' "$(cat "$dir/site/db/superuser-password")" "$address" > "$dir/lab/database"

  [ "$(docker inspect -f '{{.State.Running}}' shop-east-control-plane)" = true ] || die "the cluster does not run: docker start shop-east-control-plane, and a minute later the same command"
  # A restart of the machine takes away the server of the tree that the cluster follows.
  systemctl is-active --quiet shop-git.service || { say "the server of the tree is gone, so the cluster is looked after, some minutes"; estate; }

  : >> "$dir/records.jsonl"
  grade
  cases=$(cd "$root/lab/eval/cases" && grep -lE '^tags: \[([a-z0-9-]+, )*short(, [a-z0-9-]+)*\]' ./*/case.yaml | sed 's|^\./||; s|/case.yaml$||')
  # Every case comes as often, so one that has more rounds than were asked for sets how many the others get.
  for id in $cases; do [ "$(measured "$id")" -le "$rounds" ] || rounds=$(measured "$id"); done
  list= round=1
  while [ "$round" -le "$rounds" ]; do
    for id in $cases; do [ "$(measured "$id")" -ge "$round" ] || list="$list $id"; done
    round=$((round + 1))
  done
  if [ -n "$list" ]; then
    say "these run now, each some 15 to 20 minutes:$list"
    # The words of the list are one argument each. The runner has the directory of eval.yaml, from which it finds the lab.
    # shellcheck disable=SC2086
    (cd "$here" && sudo "$dir/bin/live" try "$dir/lab/site.yaml" mine $list) >> "$dir/records.jsonl" || die "the runner ended early, for the reason above. $again
Where the budget of the day is spent, raise the limit in dollars in the line bind of $dir/lab/site.yaml, or wait for midnight UTC"
    grade
  fi

  mkdir -p "$dir/share"
  (cd "$root" && go run ./lab/board share lab) < "$dir/results.jsonl" > "$dir/share/new" || { rm -f "$dir/share/new"; die "there is no file to share yet. $again
Where the server of the model answered no request, the reason is in: docker logs $project-kernel-1"; }
  # Another result of the same model on the same day has another name: 70 characters, the day and 8 of its sum.
  file=$(printf '%.70s' "$name" | tr 'A-Z' 'a-z' | sed 's|[/:_]|-|g')-$(date -u +%F)-$(sha256sum < "$dir/share/new" | cut -c 1-8).json
  mv -f "$dir/share/new" "$dir/share/$file"
  cat <<EOT
The file to share: $dir/share/$file
Read it before you share it: everybody will read it, with the name $name. Nothing was sent. To share it, paste it here and open the pull request:
https://github.com/mutex-solutions/aiops-platform/new/main?filename=lab/board/results/$version/$file
EOT
}

down() {
  [ -s "$dir/.short" ] || die "$dir is no directory of up, and nothing is taken away"
  if [ -d "$dir/estate" ]; then # its node is on the network of the site, so it goes first
    if sudo test -x "$dir/estate/bin/kind"; then sudo "$root/lab/estate/down.sh" "$dir/estate"; fi
    sudo rm -rf "$dir/estate"
  fi
  docker rm --force --volumes shop-people > /dev/null 2>&1 || :
  [ ! -s "$dir/site/.env" ] || compose down --volumes
  rm -rf "$dir/aiops" "$dir/site" "$dir/lab" "$dir/people" "$dir/bin"
  rm -f "$dir/.short"
  echo "$dir keeps the records, the results and what is to share, where there are any"
}

case $do in
up) up ;;
run) rounds ;;
down) down ;;
*) usage ;;
esac
