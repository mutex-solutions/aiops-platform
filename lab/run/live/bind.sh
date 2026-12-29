#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Has the site of self-host-full.yaml use one model for every tier: the one value of the lab beside the
# addresses (ADR-027 decision 2). It writes two rows at the end of the patch of the site, starts the kernel
# again and returns once that is ready. The budget of a day is the number of runs that a reading may need.
#
#   bind.sh <state directory of the site> <owner>/<name>@<commit> <base URL> <context tokens> <output tokens>
#
# A model that nobody pinned (ADR-070 decision 8) has its id at the server in place of the second one, and behind
# the tokens its three prices in dollars for a million tokens and the limit in dollars a day. Its server may need
# the two settings of the provider, answerFormat and extra:
#
#   bind.sh <state> <model> <base URL> <context tokens> <output tokens> <in,cached,out> <USD a day> [<answer format> [<extra>]]
#
# SITE_PROJECT is the name of the compose project, and SITE_HEALTH the probe of its kernel.
set -eu
case $# in
5 | 7 | 8 | 9) ;;
*) echo "usage: bind.sh <state of the site> <repository>@<revision> <base URL> <context tokens> <output tokens> [<in,cached,out> <USD a day> [<answer format> [<extra>]]]" >&2; exit 2 ;;
esac
patch=$1/patch/aiops.patch.yml model=$2 url=$3 context=$4 output=$5
project=${SITE_PROJECT:-aiops-self-host-full} health=${SITE_HEALTH:-https://127.0.0.1:8081/healthz}
# is VALUE PATTERN: VALUE is one line that the pattern matches whole.
is() { { printf '%s\n' "$1" | grep -Eqx "$2" && [ "$(printf '%s\n' "$1" | grep -c '')" = 1 ]; } || { echo "bind.sh: $1 is not of the form $2" >&2; exit 2; }; }
price=0,0,0 budget='runs: 1000' settings=
if [ $# -eq 5 ]; then
  is "$model" '[A-Za-z0-9._-]+/[A-Za-z0-9._-]+@[0-9a-f]{40,64}'
else
  is "$model" '[A-Za-z0-9._:/@+-]+'
  is "$6" '[0-9]+([.][0-9]+)?(,[0-9]+([.][0-9]+)?){2}'
  is "$7" '[0-9]+([.][0-9]+)?'
  price=$6 budget="runs: 1000, usd: \"$7\""
fi
if [ $# -gt 7 ]; then
  is "$8" 'json_schema|json_object'
  settings=", answerFormat: $8"
fi
if [ $# -gt 8 ]; then # no quote that ends the text in YAML, and no $ that names a file of the site
  is "$9" '\{[]A-Za-z0-9 _.,:/"{}[-]*\}'
  settings="$settings, extra: '$9'"
fi
cached=${price#*,}
is "$url" 'https?://[A-Za-z0-9.:/_-]+'
is "$context" '[0-9]+'
is "$output" '[0-9]+'
[ -s "$patch" ] || { echo "bind.sh: there is no $patch: run prepare.sh of the site first" >&2; exit 1; }
{
  sed '/^# The model of this reading/,$d' "$patch"
  cat <<EOF
# The model of this reading. bind.sh writes all below this line.
- id: llm-gateway
  config:
    models: [{alias: default, provider: openai-compatible, model: "$model", price: {inputPerMillion: "${price%%,*}", cachedInputPerMillion: "${cached%,*}", outputPerMillion: "${price##*,}"}, contextTokens: $context, outputTokens: $output}]
    budget: {$budget}
- {id: llm-provider-openai-compatible, enabled: true, config: {baseURL: "$url"$settings}}
EOF
} > "$patch.new"
chown --reference="$patch" "$patch.new" 2> /dev/null || :
chmod --reference="$patch" "$patch.new"
mv -f "$patch.new" "$patch"
docker restart "$project-kernel-1" > /dev/null
# The listener has a certificate that it made itself, another one after each start. The probe is on this machine,
# sends nothing and hears one word, so whose it is does not matter.
i=0
until curl -fsS --insecure -m 5 -o /dev/null "$health" 2> /dev/null; do
  i=$((i + 1))
  [ "$i" -lt 90 ] || { echo "bind.sh: the kernel is not ready: docker logs $project-kernel-1" >&2; exit 1; }
  sleep 2
done
