#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# The remotecfg watchdog, run every 5 minutes by aiops-agent-watchdog.timer
# (04-c3-agent-fleet-gateway.md §2.2 wd). The agent counts each poll of its configuration,
# one a minute, a failed one too. A count that is the same at two checks of one process
# says that its remotecfg service has exited, after which it takes no new configuration,
# and a restart is what brings it back. One restart in 30 minutes at most, so that a long
# outage is no restart loop. An agent that does not answer is systemd's to restart, or was
# stopped by an operator. AIOPS_ROOT is the root of a test, AIOPS_METRICS_URL its endpoint.
set -eu
export LC_ALL=C
state=${AIOPS_ROOT:-}/run/aiops-agent/watchdog
url=${AIOPS_METRICS_URL:-http://127.0.0.1:12345/metrics}

# The count and the start time of the process, or nothing.
now=$(curl -sf --noproxy '*' --max-time 20 "$url" | awk '
  $1 ~ /^(alloy_)?remotecfg_load_attempts_total$/ { count = $2 }
  $1 == "process_start_time_seconds" { start = $2 }
  END { if (count != "") print count, start }') || now=
seconds=$(date +%s)

last= restarted=0
if [ -r "$state" ]; then
  { read -r last; read -r restarted; } < "$state" || :
fi
case $restarted in '' | *[!0-9]*) restarted=0 ;; esac

# save LAST RESTARTED: the state of the next check.
save() {
  mkdir -p "${state%/*}"
  printf '%s\n%s\n' "$1" "$2" > "$state.new"
  mv -f "$state.new" "$state"
}

age=$((seconds - restarted))
if [ -z "$now" ] || [ "$now" != "$last" ]; then
  save "$now" "$restarted"
elif [ "$age" -ge 0 ] && [ "$age" -lt 1800 ]; then
  echo "remotecfg has stopped; the agent was restarted $((age / 60)) minutes ago, and is again after 30"
else
  save "" "$seconds" # first, so that a restart that fails is not tried again for 30 minutes
  echo "remotecfg has stopped: the count of its polls stands at ${now% *}; the agent is restarted"
  systemctl restart alloy.service
fi
