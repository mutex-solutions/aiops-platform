#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Installs the two charts on a cluster of its own and removes it (ADR-005, "What the chart run
# confirms"). make charts-install runs it, with the pinned container runtime, kind, Helm and chart
# archives, and with the image layout of a release that make builder-image built. It pushes to a
# registry of its own alone.
#
#   install-check.sh <runtime directory> <image layout of the release> <bootstrap.sql>
set -eu
export LC_ALL=C
[ $# -eq 3 ] || { echo "usage: install-check.sh <runtime directory> <image layout> <bootstrap.sql>" >&2; exit 2; }
run=$(cd "$1" && pwd) layout=$(cd "$2" && pwd) bootstrap=$3
name=aiops-charts registry=aiops-charts-registry
node=kindest/node:v1.36.4@sha256:099e049362a1526b2db71494e1947aae99bd16290d7c895f2b7ea312e3cbfaed
store=registry:3.1.2@sha256:82f6ff4a7f982960c8aa51617fea3aabc485df6e55cce80d22deb1de36f1bc3c
database=postgres:16.15-trixie@sha256:43f9275df91e012c3da3d86bea5d7bb5e67a473296cc906c5f9e80b8176b1a37
kind=$run/kind
tmp=$(mktemp -d)
export KUBECONFIG="$tmp/kubeconfig" HELM_CACHE_HOME="$tmp" HELM_CONFIG_HOME="$tmp" HELM_DATA_HOME="$tmp"
k() { docker exec -i "$name-control-plane" kubectl --kubeconfig /etc/kubernetes/admin.conf "$@"; }
helm() { "$run/charts/helm" "$@"; }
end() {
  s=$?
  if [ "$s" -ne 0 ]; then
    k get pods -A -o wide || :
    k get events -A --sort-by=.lastTimestamp | tail -n 80 || :
    for p in $(k get pods -A --no-headers 2> /dev/null | awk '$4 != "Running" && $4 != "Completed" { print $1 "/" $2 }'); do
      echo "== $p"
      k -n "${p%%/*}" logs "${p#*/}" --all-containers --tail=60 || :
    done
  fi
  "$kind" delete cluster --name "$name" || :
  docker rm -f -v "$registry" > /dev/null 2>&1 || :
  rm -rf "$tmp"
  exit "$s"
}
trap end EXIT
trap 'exit 1' HUP INT TERM

# The registry of the site, on the network of the cluster and under one name inside and outside.
cat > "$tmp/kind.yaml" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
containerdConfigPatches:
  - |-
    [plugins."io.containerd.cri.v1.images".registry]
      config_path = "/etc/containerd/certs.d"
EOF
"$kind" create cluster --name "$name" --image "$node" --config "$tmp/kind.yaml" --wait 180s
docker run --detach --name "$registry" --network kind --publish 127.0.0.1:5001:5000 "$store" > /dev/null
docker exec "$name-control-plane" sh -c "mkdir -p /etc/containerd/certs.d/localhost:5001 && printf '[host.\"http://$registry:5000\"]\n' > /etc/containerd/certs.d/localhost:5001/hosts.toml"

# push TAG: the image that the layout holds under the tag, by the digest that the registry gave it.
push() {
  mkdir "$tmp/$1"
  cp -R "$layout/." "$tmp/$1"
  digest=$(tr -d '\n' < "$layout/index.json" | sed 's/{"mediaType"/\n&/g' | sed -n "s/^.*\"digest\":\"\\(sha256:[0-9a-f]*\\)\".*\"org.opencontainers.image.ref.name\":\"$1\".*\$/\\1/p" | head -n 1)
  [ -n "$digest" ] || { echo "the layout has no image $1" >&2; exit 1; }
  size=$(wc -c < "$layout/blobs/sha256/${digest#sha256:}" | tr -d ' ')
  printf '{"schemaVersion":2,"manifests":[{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"%s","size":%s,"annotations":{"io.containerd.image.name":"localhost:5001/aiops/%s:check","org.opencontainers.image.ref.name":"check"}}]}' \
    "$digest" "$size" "$1" > "$tmp/$1/index.json"
  tar -C "$tmp/$1" -cf - . | docker load > /dev/null
  rm -rf "${tmp:?}/$1"
  docker push "localhost:5001/aiops/$1:check" | sed -n 's/^check: digest: \(sha256:[0-9a-f]*\) .*$/\1/p'
}
server=localhost:5001/aiops/latest@$(push latest)
ctl=localhost:5001/aiops/aiopsctl@$(push aiopsctl)
deploy/helm/package.sh "$run/charts" "$tmp/out" "$server" "$ctl"

# The chart patches rows of aiops-stack, and a patch of a row that no bundle has ends the boot.
if grep -Eq '^bundles:.*[[ ]aiops-stack[],]' dist/profiles/self-host-full/profile.yaml; then
  # The database of the site, which the chart does not bring.
  k create namespace database
  k -n database create configmap bootstrap --from-file=10-bootstrap.sql=/dev/stdin < "$bootstrap"
  # The receiver as the guide has it, in a Secret, at an address that nobody serves.
  deploy/helm/aiops/secrets.sh --database db.database.svc:5432 --database-tls disable --edge-host gateway.aiops.svc --passwords "$tmp/passwords.sql" \
    --platform-health https://pager.example.org/x > "$tmp/secrets.yaml"
  { echo "CREATE ROLE dashboard LOGIN; CREATE DATABASE dashboard OWNER dashboard;" && cat "$tmp/passwords.sql"; } |
    k -n database create secret generic passwords --from-file=20-passwords.sql=/dev/stdin
  k apply -f - <<EOF
apiVersion: v1
kind: Pod
metadata: {name: db, namespace: database, labels: {app: db}}
spec:
  containers:
    - name: db
      image: $database
      env: [{name: POSTGRES_DB, value: aiops}, {name: POSTGRES_HOST_AUTH_METHOD, value: scram-sha-256}, {name: POSTGRES_PASSWORD, value: of-this-job-alone}, {name: PGOPTIONS, value: "-c aiops.bootstrap_role_prefix=aiops_"}]
      readinessProbe: {exec: {command: [pg_isready, -h, 127.0.0.1, -U, postgres, -d, aiops]}, periodSeconds: 3}
      volumeMounts: [{name: init, mountPath: /docker-entrypoint-initdb.d}]
  volumes: [{name: init, projected: {sources: [{configMap: {name: bootstrap}}, {secret: {name: passwords}}]}}]
---
apiVersion: v1
kind: Service
metadata: {name: db, namespace: database}
spec: {selector: {app: db}, ports: [{port: 5432}]}
EOF
  k -n database wait --for=condition=Ready pod/db --timeout=300s
  k apply -f - < "$tmp/secrets.yaml"
  ranges=$(k get nodes -o 'jsonpath={.items[0].spec.podCIDR},{.items[0].status.addresses[?(@.type=="InternalIP")].address}/32'),$(k get service kubernetes -o 'jsonpath={.spec.clusterIP}')/32
  server() { helm "$@" "$tmp"/out/aiops-0.2.0.tgz -n aiops-backends -f deploy/helm/install-check.yaml --set "networkPolicy.clusterRanges={$ranges}" --timeout 15m --wait; }
  # Ready is said of the rows that the profile requires; here each row is ACTIVE.
  rows() {
    docker exec "$name-control-plane" sh -c 'cat /var/local-path-provisioner/*_aiops_kernel-home/*/run/status.json' > "$tmp/status.json"
    n=$(grep -c '"state": "ACTIVE"' "$tmp/status.json") all=$(grep -c '"state":' "$tmp/status.json")
    echo "$n of $all rows are ACTIVE"
    [ "$n" -eq "$all" ] || { cat "$tmp/status.json" >&2; exit 1; }
  }
  files() { k -n aiops get configmap gateway-files -o 'jsonpath={.data}'; }
  server install aiops
  k -n aiops get deployments,statefulsets
  # What waits for another part waits, and does not end: an operator who watches the first start would take a
  # restart for an install that failed.
  again=$(for n in aiops aiops-backends; do
    k -n "$n" get pods -o 'jsonpath={range .items[*]}{.metadata.name}{" "}{.status.initContainerStatuses[*].restartCount}{" "}{.status.containerStatuses[*].restartCount}{"\n"}{end}'
  done | awk '{ for (i = 2; i <= NF; i++) if ($i > 0) { print; break } }')
  [ -z "$again" ] || { printf 'started again at the first start, each with its counts:\n%s\n' "$again" >&2; exit 1; }
  rows
  # The first tenant is made once the kernel has a token of a key that signs five minutes after the
  # gateway serves it, and has asked each store for its data through the gateway (ADR-068 decision 30).
  i=0
  until k -n aiops logs deployment/kernel -c kernel | grep 'a tenant is made' | grep 'tenant=default'; do
    i=$((i + 1))
    [ "$i" -lt 60 ] || { echo "no first tenant" >&2; k -n aiops logs deployment/kernel -c kernel --tail=200 >&2; exit 1; }
    sleep 10
  done
  # An upgrade that starts the kernel again finds its home, and leaves the listeners that are served.
  files > "$tmp/files"
  grep -q 'lds\.json' "$tmp/files" || { echo "the gateway has no files" >&2; exit 1; }
  server upgrade aiops --set kernel.telemetryDisabled=true
  rows
  files | cmp - "$tmp/files"
  helm uninstall aiops -n aiops-backends --wait --timeout 5m
  # The home of the site outlives the release.
  k -n aiops get persistentvolumeclaim kernel-home
else
  echo "NOT INSTALLED: the profile self-host-full lists no aiops-stack yet, whose rows the server chart configures"
fi

# The agent chart, with a client that no site gave: the operator makes the three collectors of a
# cluster with no eBPF, each takes its configuration and mounts the client, and an uninstall leaves
# the Secret alone, beside the definition of the resource of the operator, which Helm never removes.
helm template aiops-agent "$tmp"/out/aiops-agent-0.2.0.tgz > /dev/null 2>&1 && { echo "the archive's own values install" >&2; exit 1; }
k create namespace telemetry
printf %s nobody | k -n telemetry create secret generic aiops-agent-client --from-literal=client_id=default.nobody --from-literal=edge_url=https://gateway.example.com --from-file=client_secret=/dev/stdin
awk '/^# The values of the chart aiops-agent, written by/ { on = 1 } on' test/agent/testdata/cluster/default.yaml | sed 's#https://edge\.example\.com#https://gateway.example.com#g' > "$tmp/agent.yaml"
helm install aiops-agent "$tmp"/out/aiops-agent-0.2.0.tgz -n telemetry -f "$tmp/agent.yaml" --no-hooks --timeout 10m --wait
for w in statefulset/aiops-agent-metrics daemonset/aiops-agent-node daemonset/aiops-agent-receiver; do
  i=0
  until k -n telemetry get "$w" > /dev/null 2>&1; do
    i=$((i + 1))
    [ "$i" -lt 60 ] || { echo "the operator made no $w" >&2; exit 1; }
    sleep 5
  done
  k -n telemetry rollout status "$w" --timeout=300s
done
helm uninstall aiops-agent -n telemetry --wait --timeout 10m
# Helm waits for what it made and not for the pods below it, which have their time to end.
k -n telemetry wait --for=delete pod --all --timeout=180s
left=$(k -n telemetry get all,configmaps,secrets,serviceaccounts,roles,rolebindings -o name | grep -v -e '^configmap/kube-root-ca.crt$' -e '^serviceaccount/default$' -e '^secret/aiops-agent-client$' || :
  k get clusterroles,clusterrolebindings,validatingwebhookconfigurations,mutatingwebhookconfigurations -o name | grep aiops-agent || :)
[ -z "$left" ] || { echo "helm uninstall leaves $left" >&2; exit 1; }
echo "both charts install and leave what they say"
