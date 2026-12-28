#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Makes the cluster of the shop beside a site that runs already: the cluster, its GitOps controller, the tree
# that this follows with the server of it, and the shop. Each upstream program is fetched at its pin and
# checked by its sum (ADR-027 decision 5), and nothing is pushed anywhere. A second run makes what is
# missing. down.sh takes it all away.
#
#   up.sh --state <directory> --ingest-token <file> [--site-network <name>]
#
# What the site needs of the cluster is in the directory afterwards: reader.kubeconfig for
# tool-kubernetes-read, and reader.token with cluster-ca.pem.
set -eu
export LC_ALL=C
umask 077

kind_url=https://github.com/kubernetes-sigs/kind/releases/download/v0.33.0/kind-linux-amd64
kind_sum=aee6151561422756b764a4ae28e7f44cda5af5a9eead3cc9985112b1de8d8e0d
node=kindest/node:v1.36.4@sha256:099e049362a1526b2db71494e1947aae99bd16290d7c895f2b7ea312e3cbfaed
controller_url=https://github.com/fluxcd/flux2/releases/download/v2.10.0/install.yaml
controller_sum=a8c838ccd9be5d30eba9df87cd229b7c4eb80c0049fba1bc3b9840829f267f28
image=shop.example/shop:2.4.0

die() { printf 'up.sh: %s\n' "$*" >&2; exit 1; }
state= token= network=aiops-self-host-full_routed
while [ $# -gt 1 ]; do
  case $1 in
  --state) state=$2 ;;
  --ingest-token) token=$2 ;;
  --site-network) network=$2 ;;
  *) die "unknown argument $1" ;;
  esac
  shift 2
done
case $state in /*) ;; *) die "--state is an absolute directory" ;; esac
[ "$(id -u)" = 0 ] || die "run this as root: it starts a service, and the tree belongs to who made it"
[ -s "$token" ] || die "--ingest-token names no file with a token: aiopsctl ingest-token create --name shop-deploy"
here=$(cd "${0%/*}" && pwd)
root=$(cd "$here/../.." && pwd)
PATH=$here/bin:$PATH
mkdir -p "$state/bin" "$state/image" "$state/git"

# get URL SUM FILE: FILE is what URL has at the sum.
get() {
  if ! echo "$2  $3" | sha256sum --check --status 2> /dev/null; then
    curl -fsSL --retry 3 -o "$3.new" "$1"
    echo "$2  $3.new" | sha256sum --check --status || die "$1 has another SHA-256"
    mv -f "$3.new" "$3"
  fi
}
get "$kind_url" "$kind_sum" "$state/bin/kind"
chmod 0755 "$state/bin/kind"
get "$controller_url" "$controller_sum" "$state/controller.yaml"

if ! "$state/bin/kind" get clusters 2> /dev/null | grep -qx shop-east; then
  "$state/bin/kind" create cluster --config "$here/cluster.yaml" --image "$node" --kubeconfig "$state/kubeconfig" --wait 300s
fi
# The controller posts to the site by the name that the kernel has there, and the site reads the cluster by
# that of its node.
docker network inspect "$network" -f '{{range .Containers}}{{.Name}}{{"\n"}}{{end}}' | grep -qx shop-east-control-plane ||
  docker network connect "$network" shop-east-control-plane

# The shop: one static program, built from this checkout.
(cd "$root" && CGO_ENABLED=0 go build -trimpath -o "$state/image/shop" ./lab/app && go build -trimpath -o "$state/bin/gitserver" ./lab/estate/gitserver)
chmod 0755 "$state/image/shop"
docker build -q -t "$image" -f "$root/lab/app/Containerfile" "$state/image" > /dev/null
"$state/bin/kind" load docker-image "$image" --name shop-east

# The tree, whose one writer is shop-deploy. as-installed is what each repair goes back to.
if [ ! -d "$state/git/shop.git" ]; then
  export GIT_CONFIG_GLOBAL=/dev/null GIT_AUTHOR_NAME=shop-deploy GIT_AUTHOR_EMAIL=shop-deploy@shop.example GIT_COMMITTER_NAME=shop-deploy GIT_COMMITTER_EMAIL=shop-deploy@shop.example
  work=$(mktemp -d)
  git init -q -b main "$work"
  cp -R "$here/apps" "$work/apps"
  git -C "$work" add apps
  git -C "$work" commit -qm 'shop: release 2.4.0'
  git -C "$work" tag as-installed
  git clone -q --bare "$work" "$state/git/shop.git"
  rm -rf "$work"
fi
address=$(docker network inspect kind -f '{{range .IPAM.Config}}{{.Gateway}}{{"\n"}}{{end}}' | grep -m1 -E '^[0-9.]+$') || die "the network of the cluster has no IPv4 gateway"
if ! systemctl is-active --quiet shop-git.service; then
  systemd-run --quiet --collect --unit=shop-git --description='The tree of the shop' "$state/bin/gitserver" --root "$state/git" --listen "$address:9418"
fi

# Of the controllers of the release three are used, each at its digest.
sed -e 's|\(fluxcd/kustomize-controller:v1.10.1\)$|\1@sha256:37db29b25dae35b881a5e064acedb0cc954442da453a39eaa0eab7a90dbecc4e|' \
  -e 's|\(fluxcd/notification-controller:v1.10.0\)$|\1@sha256:9f58b9532ec9d3ccf539cd3ccdf283477a5dcb7777b922db5477d8bbd4d3767c|' \
  -e 's|\(fluxcd/source-controller:v1.10.1\)$|\1@sha256:611b6bca3eae95bcff471414d1fb14a4ab83d7f14e609cccef2bd389c121f37e|' "$state/controller.yaml" |
  kubectl apply --server-side -f - > /dev/null
kubectl -n flux-system delete deployment --ignore-not-found helm-controller image-automation-controller image-reflector-controller source-watcher
for d in source-controller kustomize-controller notification-controller; do kubectl -n flux-system rollout status "deployment/$d" --timeout=5m; done

kubectl create namespace shop --dry-run=client -o yaml | kubectl apply -f -
[ -s "$state/shop-db.password" ] || od -An -v -tx1 -N 24 /dev/urandom | tr -d ' \n' > "$state/shop-db.password"
# secret NAMESPACE NAME KEY FILE: the text goes in on standard input, and in no argument.
secret() {
  printf 'apiVersion: v1\nkind: Secret\nmetadata: {name: %s, namespace: %s}\ndata: {%s: %s}\n' "$2" "$1" "$3" "$(tr -d '\r\n' < "$4" | base64 -w 0)" | kubectl apply -f -
}
secret shop shop-db password "$state/shop-db.password"
# The provider generic of the controller sends the headers of its Secret, and no key token of it.
printf 'Authorization: Bearer %s' "$(tr -d '\r\n' < "$token")" > "$state/controller.headers"
secret flux-system aiops headers "$state/controller.headers"
rm -f "$state/controller.headers"
sed "s|@GIT_ADDRESS@|$address|" "$here/controller/shop.yaml" | kubectl apply -f -

i=0
until kubectl -n shop get deployment/visitors > /dev/null 2>&1; do
  i=$((i + 1))
  [ "$i" -lt 60 ] || die "the controller does not apply the tree: kubectl -n flux-system get gitrepositories,kustomizations"
  sleep 5
done
kubectl -n shop rollout status statefulset/shop-db --timeout=5m
for d in checkout orders worker visitors; do kubectl -n shop rollout status "deployment/$d" --timeout=5m; done

kubectl -n shop-tools get secret cluster-reader -o 'jsonpath={.data.token}' | base64 -d > "$state/reader.token"
kubectl -n shop-tools get secret cluster-reader -o 'jsonpath={.data.ca\.crt}' | base64 -d > "$state/cluster-ca.pem"
cat > "$state/reader.kubeconfig" <<EOF
apiVersion: v1
kind: Config
current-context: shop-east
contexts: [{name: shop-east, context: {cluster: shop-east, user: cluster-reader}}]
clusters: [{name: shop-east, cluster: {server: "https://shop-east-control-plane:6443", certificate-authority-data: $(base64 -w 0 < "$state/cluster-ca.pem")}}]
users: [{name: cluster-reader, user: {token: $(cat "$state/reader.token")}}]
EOF
echo "the shop is open; $state/reader.kubeconfig is for tool-kubernetes-read"
