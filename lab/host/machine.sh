#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# The web host of the shop, a virtual machine of the pinned image of the register entry fedora-cloud-base
# under the pinned QEMU, on a disk of its own above the image. It needs /dev/kvm: the clock of the host comes
# from there.
#
#   machine.sh create --state <directory> --edge-host <name> --edge-ca <ca.pem> [--edge-address <address>]
#   machine.sh start|stop|remove --state <directory>
#   machine.sh enrol --state <directory> --edge-url <url> --token-file <file>     installs the agent of this checkout
#   machine.sh run --state <directory> <command>...                               as root, by the login service
#
# The directory has the key of the runner, id, and known_hosts afterwards.
set -eu
export LC_ALL=C
umask 077
image=Fedora-Cloud-Base-Generic-45-1.4.x86_64.qcow2
image_sum=50bdc5e70f6a24f540932d15411c1c6ae9fcfa40fb990d876d83c5cc823b2ad0
image_url=https://dl.fedoraproject.org/pub/fedora/linux/releases/45/Cloud/x86_64/images/$image
port=${DESK_PORT:-2222}

die() { printf 'machine.sh: %s\n' "$*" >&2; exit 1; }
[ $# -ge 1 ] || die "usage: machine.sh create|start|stop|remove|enrol|run --state <directory> ..."
what=$1 state= edge= ca= address= url= token=
shift
while [ $# -gt 1 ]; do
  case $1 in
  --state) state=$2 ;;
  --edge-host) edge=$2 ;;
  --edge-ca) ca=$2 ;;
  --edge-address) address=$2 ;;
  --edge-url) url=$2 ;;
  --token-file) token=$2 ;;
  *) break ;;
  esac
  shift 2
done
case $state in /*) ;; *) die "--state is an absolute directory" ;; esac
here=$(cd "${0%/*}" && pwd)

login() {
  ssh -F /dev/null -i "$state/id" -p "$port" -o BatchMode=yes -o ConnectTimeout=5 -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$state/known_hosts" -o LogLevel=ERROR aiops-lab-runner@127.0.0.1 "$@"
}
running() { [ -s "$state/pid" ] && kill -0 "$(cat "$state/pid")" 2> /dev/null; }
start() {
  running && return
  qemu-system-x86_64 -machine q35,accel=kvm -cpu host -smp 2 -m 3072 -display none -daemonize -pidfile "$state/pid" -serial "file:$state/console.log" \
    -drive "if=none,id=root,file=$state/root.qcow2" -device virtio-blk,drive=root,bootindex=1 \
    -drive "if=none,id=srv,file=$state/srv.qcow2" -device virtio-blk,drive=srv,serial=srv \
    -drive "if=virtio,format=raw,readonly=on,file.driver=vvfat,file.dir=$state/seed,file.label=CIDATA" -smbios type=1,serial=ds=nocloud \
    -netdev user,id=site -device virtio-net,netdev=site,mac=52:54:00:5e:00:01,romfile= \
    -netdev "user,id=desk,net=192.0.2.0/24,restrict=on,hostfwd=tcp:127.0.0.1:$port-:22" -device virtio-net,netdev=desk,mac=52:54:00:5e:00:02,romfile=
  i=0
  until login test -d /run/site-login 2> /dev/null; do
    i=$((i + 1))
    [ "$i" -lt 120 ] || die "the host does not answer: $state/console.log"
    sleep 5
  done
}
stop() {
  running || return 0
  login sudo -n systemctl poweroff 2> /dev/null || :
  i=0
  while running; do
    i=$((i + 1))
    if [ "$i" -gt 60 ]; then kill "$(cat "$state/pid")"; fi
    sleep 1
  done
  rm -f "$state/pid"
}

case $what in
create)
  [ -r "$ca" ] && [ -n "$edge" ] || die "--edge-host and --edge-ca say what the host is to trust"
  [ -r /dev/kvm ] && [ -w /dev/kvm ] || die "/dev/kvm cannot be opened"
  mkdir -p "$state/seed"
  [ ! -e "$state/root.qcow2" ] || die "$state holds a host already: start it, or remove it first"
  if ! echo "$image_sum  $state/$image" | sha256sum --check --status 2> /dev/null; then
    curl -fsSL --retry 3 -o "$state/$image.new" "$image_url"
    echo "$image_sum  $state/$image.new" | sha256sum --check --status || die "the image has another SHA-256"
    mv -f "$state/$image.new" "$state/$image"
  fi
  [ -s "$state/id" ] || ssh-keygen -q -t ed25519 -N '' -C '' -f "$state/id"
  rm -f "$state/known_hosts"
  printf 'instance-id: web-1\nlocal-hostname: web-1\n' > "$state/seed/meta-data"
  cp "$here/network-config.yaml" "$state/seed/network-config"
  sed -e "s|@RUNNER_KEY@|$(tr -d '\n' < "$state/id.pub")|" -e "s|@EDGE_CA@|$(base64 -w 0 < "$ca")|" -e "s|@EDGE_ADDRESS@|$address|g" -e "s|@EDGE_HOST@|$edge|g" "$here/user-data.yaml" > "$state/seed/user-data"
  qemu-img create -q -f qcow2 -F qcow2 -b "$state/$image" "$state/root.qcow2" 20G
  qemu-img create -q -f qcow2 "$state/srv.qcow2" 4G
  start
  ;;
start) start ;;
stop) stop ;;
remove)
  stop
  rm -rf "$state/seed" "$state/root.qcow2" "$state/srv.qcow2" "$state/console.log" "$state/known_hosts" "$state/id" "$state/id.pub"
  ;;
enrol)
  [ -s "$token" ] && [ -n "$url" ] || die "enrol needs --edge-url and --token-file, a token of aiopsctl agent token create"
  tar -C "$here/../../agent" -cf - install | login "sudo -n tar -C /root --no-same-owner -xf -"
  login "sudo -n sh -c 'umask 077; cat > /root/install/token'" < "$token"
  # By the neutral unit, as every change on this host.
  login "sudo -n systemd-run --quiet --collect --wait --pipe --unit=config-apply --description='Apply the configuration of the site' sh -c 'sh /root/install/install.sh --edge-url $url --token-file /root/install/token; s=\$?; rm -f /root/install/token; exit \$s'"
  ;;
run) login "$@" ;;
*) die "unknown command $what" ;;
esac
