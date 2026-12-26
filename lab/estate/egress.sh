#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# The way out of the site to public addresses (ADR-027 decision 11), for the networks of its compose file.
# It needs root on the machine.
#
#   egress.sh deny|allow    closes or opens it
#   egress.sh probe         exits with 0 where the site reaches no public address, while this machine does
#
# SITE_PROJECT is the name of the compose project, PUBLIC_ADDRESS what the probe tries, <address>:<port>.
set -eu
project=${SITE_PROJECT:-aiops-self-host-full} public=${PUBLIC_ADDRESS:-1.1.1.1:443}
bridges() {
  for n in $(docker network ls -q --filter "label=com.docker.compose.project=$project"); do echo "br-$n"; done
}
# hook ACTION: the chain of the site, SITE-OUT, on or off the one that the runtime leaves to the machine, for
# each bridge of the site.
hook() {
  for b in $(bridges); do
    if iptables -C DOCKER-USER -i "$b" -j SITE-OUT 2> /dev/null; then there=-I; else there=-D; fi
    [ "$1" = "$there" ] || iptables "$1" DOCKER-USER -i "$b" -j SITE-OUT
  done
}
tries() { "$@" timeout 5 bash -c "exec 3<>/dev/tcp/${public%:*}/${public##*:}" 2> /dev/null; }
case ${1:-} in
deny)
  iptables -N SITE-OUT 2> /dev/null || iptables -F SITE-OUT
  # What goes to a private address stays allowed: the model server and the cluster are there. The ranges are
  # those of RFC 1918, RFC 6598, loopback and link-local, each as its first numbers and its length.
  for range in 10/8 172.16/12 192.168/16 100.64/10 127/8 169.254/16; do
    net=${range%/*}
    while [ "$(printf %s "$net" | tr -cd . | wc -c)" -lt 3 ]; do net=$net.0; done
    iptables -A SITE-OUT -d "$net/${range#*/}" -j RETURN
  done
  iptables -A SITE-OUT -j DROP
  hook -I
  ;;
allow) hook -D ;;
probe)
  pid=$(docker inspect -f '{{.State.Pid}}' "$project-kernel-1")
  tries || { echo "this machine does not reach $public either, so the probe shows nothing" >&2; exit 2; }
  if tries nsenter --net="/proc/$pid/ns/net"; then
    echo "the site reaches $public" >&2
    exit 1
  fi
  ;;
*) echo "usage: egress.sh deny|allow|probe" >&2; exit 2 ;;
esac
