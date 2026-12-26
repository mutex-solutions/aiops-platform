#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# The facts hook: writes the facts of the host that the agent sends as attributes, at each
# start of its unit, so a new kernel is reported at the start after its reboot
# (04-c3-agent-fleet-gateway.md §2.1 and §2.2 facts; A2). The file is that of the
# argument, or /run/aiops-agent/facts.env. AIOPS_ROOT is the root of a test.
set -eu
export LC_ALL=C
root=${AIOPS_ROOT:-}
out=${1:-$root/run/aiops-agent/facts.env}

# release NAME: a field of os-release with its quotes and anything else that an
# environment file or a string of the configuration would read as more than text left out.
release() {
  for file in "$root/etc/os-release" "$root/usr/lib/os-release"; do
    if [ -r "$file" ]; then
      sed -n "s/^$1=//p" "$file" | head -n 1 | tr -cd 'A-Za-z0-9._+~-'
      return
    fi
  done
}

btf=false
if [ -r "$root/sys/kernel/btf/vmlinux" ]; then btf=true; fi
cgroup=v1
if [ -r "$root/sys/fs/cgroup/cgroup.controllers" ]; then cgroup=v2; fi
arch=$(uname -m)
case $arch in
x86_64) arch=amd64 ;;
aarch64) arch=arm64 ;;
esac
distro=$(release ID)
number=$(release VERSION_ID)

mkdir -p "${out%/*}"
cat > "$out.new" <<EOF
AIOPS_KERNEL=$(uname -r)
AIOPS_BTF=$btf
AIOPS_DISTRO=${distro:-unknown}${number:+-$number}
AIOPS_ARCH=$arch
AIOPS_CGROUP=$cgroup
EOF
mv -f "$out.new" "$out"
