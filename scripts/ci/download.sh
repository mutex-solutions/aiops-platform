#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# download.sh FILE URL: how each recipe of the Makefile and each job loads a file. The SHA-256 that the caller holds
# the file to judges what came.
#
# A try ends when the connection is cut, when less than 100 kB a second come for half a minute, and after five
# minutes, and the next one goes on where it ended. --retry of curl does not: it throws away what the try before had
# written, also with --continue-at. After ten tries or a quarter of an hour no other one begins, so a job says what it
# lacks before its own time is over.
set -u
[ $# -eq 2 ] || { echo "usage: download.sh FILE URL" >&2; exit 2; }
file=$1 url=$2 part=$1.part try=1 began=$(date +%s)
rm -f "$part"
echo "download: $url" >&2
while :; do
  curl -fsSL --connect-timeout 30 --speed-limit 100000 --speed-time 30 --max-time 300 --continue-at - -o "$part" \
    -w "download: try $try, %{size_download} bytes in %{time_total} s\n" "$url" >&2
  s=$?
  [ $s -ne 0 ] || break
  [ $s -ne 33 ] || rm -f "$part" # the server knows no part of a file, so the next try begins at the start
  if [ $try -ge 10 ] || [ $(($(date +%s) - began)) -ge 900 ]; then
    echo "download: gave up after $try tries: $url" >&2
    exit $s
  fi
  sleep $((try * 2))
  try=$((try + 1))
done
mv -f "$part" "$file"
