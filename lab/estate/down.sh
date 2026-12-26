#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Takes away what up.sh made: the cluster, the server of the tree and the directory, which is named.
set -eu
[ $# -eq 1 ] && [ -x "$1/bin/kind" ] || { echo "usage: down.sh <the directory of up.sh>" >&2; exit 2; }
"$1/bin/kind" delete cluster --name shop-east
systemctl stop shop-git.service 2> /dev/null || :
rm -rf "$1/bin" "$1/image" "$1/git" "$1/controller.yaml" "$1/kubeconfig" "$1/reader.token" "$1/reader.kubeconfig" "$1/cluster-ca.pem" "$1/shop-db.password"
