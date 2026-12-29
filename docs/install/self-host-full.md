# Install a site

This page sets up the profile `self-host-full`: the server, the telemetry stack behind its gateway, and the
dashboards, for one organisation. Part A puts it on one virtual machine with Docker Compose, part B on a
Kubernetes cluster with Helm. What comes after is the same for both.

A site that has its own metrics, logs and dashboards takes the profile `aiops-only` instead: see
[the last section](#a-site-that-has-its-own-observability).

## What you need

Nobody can guess the following, so have it at hand. Only the first one stops an install that lacks it. Without
the others the site runs, and the set-up says what stands still.

| What | For | Without it |
|---|---|---|
| Somebody who hears that the kernel is dead: the https address of a webhook outside of this site, or a mail relay | The alert router tells it with no help of the kernel | Nothing is installed. `none` has to be said |
| An OpenID Connect issuer at an https address, an audience for its tokens, and the claim `sub` of the first administrator and of a second person who approves | People, and `aiopsctl` with the token of a person | Nobody can sign in, ask, approve or hand over a secret |
| A server of the OpenAI-compatible API, with the id of its model, its key and its price | Questions and investigations | None is answered. Incidents open all the same |
| For each Kubernetes cluster: its address, the certificate of its authority and the token of an account that only reads | What an investigation reads of a cluster | It reads the metrics, logs and traces alone |
| A web address that takes a JSON body by POST, or an incoming webhook of [a chat service](#notices-in-a-chat) | The notices of incidents, approvals and digests | They reach nobody |

And the parts of a release: the reference of the server image by digest (the first line of `images.txt`), `aiopsctl`, `bootstrap.sql`, which
lies beside it, and the files that this page names: `deploy-<version>.tar.gz` of the release, or this repository at its
tag. Run the commands from the directory where you unpacked it. The host needs `curl` and `openssl`.

## Part A: one virtual machine

The machine is the site: its loss is the loss of the site, so back up `/srv/aiops`, which has the
home and the state directory. The database and the object store are live files in it: stop the services first
(`docker compose --env-file /srv/aiops/state/.env -f deploy/compose/self-host-full.yaml stop`), copy with the owners
and modes kept, and start them again. To restore, put both back at the same paths and start.

The machine wants 8 CPUs, 16 GiB of memory, a recent Docker with Compose, and a user of its own, not root, who may
use Docker. A machine with the rootless Podman of the site user takes one other setting:
[a site on rootless Podman](#a-site-on-rootless-podman).

**1. The home and the command.** `aiopsctl` keeps what you install in the home.

```sh
sudo install -d -o "$(id -un)" -g "$(id -gn)" /srv/aiops
export AIOPS_HOME=/srv/aiops/home
mkdir -p "$AIOPS_HOME/profiles/cli"
echo 'bundles: [aiops-core, aiops-cli, aiops-stack-cli]' > "$AIOPS_HOME/profiles/cli/profile.yaml"
aiopsctl dist use <the server image, by digest>
```

**2. The clusters.** For each cluster make a directory with three files, by the name that the label `cluster` of
its alerts has:

```sh
kubectl apply -f deploy/compose/self-host-full/cluster-reader.yaml
mkdir prod
echo 'https://<the API server>:6443' > prod/server
kubectl -n aiops-reader get secret aiops-reader -o 'jsonpath={.data.ca\.crt}' | base64 -d > prod/ca.crt
kubectl -n aiops-reader get secret aiops-reader -o 'jsonpath={.data.token}' | base64 -d > prod/read-token
```

To have approved actions made there, such as the restart of a workload, add the lease issuer. It may ask for tokens
of five accounts, one for each action, and make and delete Secrets in the namespace `aiops-leases`,
which it cannot read, and nothing else. Read what the first command prints before you apply it:

```sh
aiopsctl lease accounts --namespace shop > accounts.yaml
kubectl apply -f accounts.yaml
kubectl -n aiops-leases get secret aiops-lease-issuer -o 'jsonpath={.data.token}' | base64 -d > prod/issuer-token
```

**3. The state.** This writes every secret, certificate and file that the services read. Leave out the lines that
you have nothing for yet. A later run with one of them adds it, and one with `none` takes it back.

```sh
deploy/compose/self-host-full/prepare.sh \
  --home "$AIOPS_HOME" --state /srv/aiops/state --bootstrap <release>/bootstrap.sql \
  --edge-host aiops.example.com \
  --platform-health https://pager.example.org/<token> \
  --issuer https://login.example.org/realms/it --audience aiops --admin <sub of the first administrator> --approver <sub of another person> \
  --model-url https://models.example.com/v1 --model <id> --model-price 0.5,0.05,1.5 --model-key <file> \
  --cluster prod=prod \
  --notices https://hooks.example.org/<token>
```

`--edge-host` is the name by which hosts reach the gateway. To let other machines reach it, set
`AIOPS_EDGE_ADDRESS=0.0.0.0` in the environment of this command. `--model-price` has the dollars for a million tokens
in, in from the cache, and out; `0,0,0` is for a model that costs nothing. An address that holds a token may be in a
file, whose name you give in its place. An issuer or a model with a certificate of your own authority needs
`--authorities <file>`, a file in PEM with every authority that the kernel is to trust, the public ones too where it
calls a public address. A later run keeps it.

Once a day the site asks the project for its newest version, and first after a whole day.
`AIOPS_UPDATE_CHECK=off` in the environment of this command [turns that off](#the-update-check).

It ends with `NOT SET YET` and what is missing, if anything is.

**4. Start.**

```sh
docker compose --env-file /srv/aiops/state/.env -f deploy/compose/self-host-full.yaml up --detach
```

**5. Connect.** The rows of the kernel, the dashboards and the watch over the page path need service tokens, which
only a running site can make. The first one is there five to ten minutes after the first start, and the script waits
for it. `AIOPS_API_TOKEN` is a token of the first administrator, as your issuer gives it for the audience.
Where your issuer gives tokens for a few minutes only, run it again with a new one when it says 401.

```sh
export AIOPS_API_TOKEN=<token>
deploy/helm/aiops/connect.sh --state /srv/aiops/state
```

It hands over the key of the model and the credential of the cluster too, removes them from the disk, and prints the
one command that starts what has to read a new token. Run that. The tokens live for 365 days. Thirty days before one
ends, a notice says so to whoever gets those of incidents: run `connect.sh --renew` then, and the command that it
prints. The certificates of the site are as old, so that run may make new ones, and then the command starts the gateway too.

Go on with [the check](#check-the-site).

## A site on rootless Podman

The compose files have not been started on Podman in the runs of this project: the Podman run of the S6a exit ran
its kernel in a container of `podman run`, and the internal listener of that container is the form below. Part A
wants a recent Docker with Compose. Whoever tries the same files on the rootless Podman of the site user needs one
other setting in the patch, and is the first to do so.

The setting. On Docker the internal listener has the address the kernel container has on the routed network, by
its name there, `kernel-admin:8081` (ADR-047 decision 32; ADR-067 decision 10). On rootless Podman the forwarder
of a published port dials one address of the container, of any network it is on, and takes it anew at each start,
so the name is reached by chance alone: of ten containers five could not be reached from the host at their start,
and the client then says `no-answer` after a minute. There the internal listener is `%self:8081`, every IPv4
address of the container, which closes a connection whose source is not the very address that it dialled; the
forwarder is always such a source, and an instance never is (ADR-047, the note of 2026-12-25 on decision 32).

What to edit, and when. The `prepare.sh` of step 3 writes the patch of the kernel, the file
`<state>/patch/aiops.patch.yml`, anew at each run, from the file of this directory that has the setting,
`deploy/compose/self-host-full/kernel.patch.yml`. A change of the operator survives in that file alone. Edit its
`listen` row to `internal: "%self:8081"` before the run of step 3, or edit it after and run step 3 again, which
prints the command that reads the new patch; the kernel reads the patch at a start alone.

What differs from Docker. With `%self` an instance of a plugin that dials the port is answered by the TCP of the
host and cut off, with no byte read and none written; on Docker the same instance is refused. Either way it
reaches no TLS, no token and no route, and the strict forms need a right that the kernel container does not get
(ADR-047, the note of 2026-12-25 on decision 32).

## Part B: a Kubernetes cluster

You bring a PostgreSQL 16 server with the databases `aiops` and `dashboard` and a login `dashboard` that owns the
second one.
The kernel and the dashboards connect with `sslmode=verify-full`: the server needs a certificate of a public
authority for the name in `--database`. With one of your own authority give `secrets.sh` the option
`--database-tls require`, which encrypts and does not check the server, and for a server with no TLS
`--database-tls disable`.

On the machine from which you run `kubectl`, set up `aiopsctl` as in the first step of part A, without the last command.

**1. The secrets.** Run this once and keep `secrets.yaml` like a password.

```sh
cd deploy/helm/aiops
sh secrets.sh --database db.example.com:5432 --edge-host aiops.example.com --passwords passwords.sql \
  --platform-health https://pager.example.org/<token> --notices https://hooks.example.org/<token> > secrets.yaml
kubectl apply -f secrets.yaml
```

Run `bootstrap.sql` of the release and then `passwords.sql` on the database `aiops`, as an administrator of the server.
The setting names the roles, which `passwords.sql` and the profile expect with this prefix:

```sh
PGOPTIONS='-c aiops.bootstrap_role_prefix=aiops_' psql -v ON_ERROR_STOP=1 -h db.example.com -U <administrator> -d aiops \
  -f <release>/bootstrap.sql -f passwords.sql
```

**2. The values.**

```yaml
platformHealth: {receiver: {secret: aiops-alert-router}}
networkPolicy: {clusterRanges: [<nodes>, <pods>, <services>]}
kernel:
  people: {issuer: "https://login.example.org/realms/it", audience: aiops, admins: ["<sub of the first administrator>"], approvers: ["<sub of another person>"]}
  model: {url: "https://models.example.com/v1", id: "<id>", price: {input: "0.5", cachedInput: "0.05", output: "1.5"}}
  notices: true
  # The name that the label cluster of the alerts of this cluster has, and the namespaces whose workloads an
  # approved action may change. This cluster is read without it.
  clusterName: prod
  leases: {enabled: true, namespaces: [shop]}
```

Hosts and other clusters reach the service `gateway`, port 8443, under the name of `--edge-host`, so set
`gateway.service.type: LoadBalancer` or forward TCP to it: the TLS ends in the gateway. A cluster that watches itself needs no load balancer.

**3. Start.** The archive of the release has the digest of the server image in its values.

```sh
helm install aiops aiops-0.1.1.tgz -n aiops-backends -f values.yaml
```

An issuer or a model with a certificate of your own authority needs `--set-file kernel.authorities=<file in PEM>` here and
at each later upgrade, or the text under `kernel.authorities` of the values. The public ones stay trusted beside it. The
notes name each value that is not set, and what stands still without it.

Once a day the site asks the project for its newest version, and first after a whole day. `updateCheck: "off"` under
`kernel` of the values [turns that off](#the-update-check).

**4. Connect.** As in part A, a running site makes its own tokens. The script reaches it with your `kubectl`. The key
of the model waits in a directory as `<plugin>/<name of the secret>`.

```sh
mkdir -p secrets/llm-provider-openai-compatible
cp <file with the key> secrets/llm-provider-openai-compatible/api-key
export AIOPS_API_TOKEN=<token of the first administrator>
sh connect.sh --chart aiops --secrets secrets
```

Now add `telemetryToken: true` under `kernel` in `values.yaml` and keep it there: an upgrade without it ends the watch over the page path.

```sh
helm upgrade aiops aiops-0.1.1.tgz -n aiops-backends -f values.yaml
```

Thirty days before the tokens end, `sh connect.sh --chart aiops --renew` makes the next ones, and starts the dashboards and
the kernel again, which read them. The notes have the command for the certificate of the gateway.

An uninstall leaves the volumes of the stores and of the kernel, and the Secrets. The notes of the chart say how to
list and delete the volumes.

Back up the databases `aiops` and `dashboard`, the volumes of the object store and of the kernel, and `secrets.yaml`,
whose `kek-key` opens what the database holds.

## Check the site

`AIOPS_API_URL` is where people reach the public listener. On the machine of part A it is this address; on a cluster
it is that of your ingress in front of the service `kernel`, port 8080.

```sh
export AIOPS_API_URL=http://127.0.0.1:8080
aiopsctl ask 'Which hosts do you see?'
aiopsctl incident list
```

Then prove that the platform-health receiver reaches a person, and ask that person. `prepare.sh` and the notes of the
chart print the whole command, and `--url` names the alert router:
`aiopsctl platform-health test --url http://<address>:8080/alertmanager`.

**The first host.** Its metrics, logs, traces and profiles come through the gateway.

```sh
aiopsctl agent token create
```

On the host, trust the authority of the site, `tls/ca.pem` of the state directory or the key `ca.pem` of the Secret
`aiops-authority`, and run `agent/install/install.sh --edge-url https://aiops.example.com:8443 --token-file <file>`.

**The first cluster.** To send the metrics and logs of a Kubernetes cluster, install the chart `aiops-agent` there.

```sh
aiopsctl agent token create > cluster.token
kubectl create namespace telemetry
kubectl -n telemetry create secret generic aiops-agent-token --from-file=token=cluster.token
aiopsctl agent render --profile agent-k8s --edge-url https://aiops.example.com:8443 --cluster prod --ca <ca.pem> > agent.yaml
helm install aiops-agent aiops-agent-0.1.1.tgz -n telemetry -f agent.yaml --set enrol.tokenSecret=aiops-agent-token
```

`--cluster` sets the label `cluster`, so it is the same name as in `prepare.sh --cluster <name>=...` in part A or
`kernel.clusterName` in part B. The token lives one hour and serves one enrolment by default.
The operator in the chart has administrator rights on the cluster; the chart's notes say so.

**More people.** The first administrator has the roles `tenant-admin` and `operator`, and gives others `viewer`,
`operator`, `approver` or `tenant-admin`. The subject is `<issuer>#<sub>` with each character outside of letters,
digits and `-._~` written as `%XX`, and the route is on the internal listener:

```sh
curl --cacert <certificate> -X PUT -H "Authorization: Bearer $AIOPS_API_TOKEN" \
  "https://localhost:8081/v1/admin/bindings/<subject>/operator"
```

On the machine of part A the certificate is the field `certificate` of `$AIOPS_HOME/run/admin.json`. On a cluster it
is the key `ca.pem` of the Secret `aiops-authority`, and `kubectl -n aiops port-forward deployment/kernel 8081` opens
the address.

**The dashboards** are at port 3000 of the machine, or behind the service `dashboard-ui`. The user is `admin`, and the
password is in `dashboard-ui/admin-password` of the state directory or in the Secret `aiops-dashboard-ui`. To have
incidents and changes marked on them, make a service account with the role Editor there, put its token into the file
`annotator/annotation-token` of a directory, and hand that over with `connect.sh --secrets`.

## Notices in a chat

A chat service takes a body of its own and refuses the JSON object that this product sends by default. Say what is at
the address of `--notices`:

| At the address | With Compose, beside `--notices` of `prepare.sh` | With Helm, under `kernel` of the values |
|---|---|---|
| Your own receiver | Nothing | `notices: true` |
| An incoming webhook of Discord | `--notices-preset discord` | `notices: {preset: discord}` |
| A workflow of Microsoft Teams that posts to a channel when a webhook request is received | `--notices-preset teams` | `notices: {preset: teams}` |
| Anything else that takes JSON | A row of your own, below | `notices: {template: '<JSON>'}` |

A template is JSON with places inside its strings, such as this one for a service that takes a `text`:

```yaml
kernel:
  notices: {template: '{"text": "{{severity}} {{title}}\n{{body}}\n{{fields}}"}'}
```

The places are `{{title}}`, `{{body}}`, `{{fields}}`, `{{severity}}`, `{{kind}}`, `{{class}}`, `{{pillar}}`, `{{incidentKey}}`,
`{{id}}`, `{{sentAt}}` and, for a page that the service passes on to a person, `{{recipient}}`. There are no conditions
and no loops. A long text is cut and says so; `aiopsctl incident show` has the whole of it. No text of an alert or of a
model calls anybody in the chat. In a template an invisible space stands behind each `@` and `<` for that, so type a
command that has one of them yourself.

The template stands in the values and in a ConfigMap, which are no place for a secret: a service that wants a key in the
body needs a receiver of your own between the two.

With Compose a template is a row in `deploy/compose/self-host-full/kernel.patch.yml`. The row that `--notices` writes would
take its place, also one of an earlier run: where there was one, run `prepare.sh --notices none` first. Then write the
address into the file `refs/notices-url` of the state directory, add the row, and run `prepare.sh` with no `--notices`:

```yaml
- id: notifier-webhook
  config:
    url: "${file:notices-url}"
    template: '{"text": "{{title}}\n{{body}}"}'
    receives: [incidents, approvals, digests]
```

The address is a secret: hand it over by `--notices`, and never in the values. The presets were written from the
published formats of the two services and have not been tried against them yet.

A site with no address sends no notice, and the log of the kernel says once for each class that nobody receives it.

## The update check

From the second day on, the server asks the project once a day which version is the newest, so that you hear of it in the log
and behind the output of `aiopsctl`, and the project counts its sites by a random id. Nothing is downloaded, and nothing
depends on it. [The update check](https://github.com/mutex-solutions/aiops-platform/blob/main/docs/update-check.md) says
exactly what is sent and what is kept.

| | With Compose, in the environment of the script of step 3, which keeps it in `<state>/.env` | With Helm, under `kernel` of the values |
|---|---|---|
| Off | `AIOPS_UPDATE_CHECK=off`, or `DO_NOT_TRACK=1` | `updateCheck: "off"` |
| The request goes to the log and is not sent | `AIOPS_UPDATE_CHECK=log` | `updateCheck: "log"` |
| On, the default | `AIOPS_UPDATE_CHECK=on`, and `DO_NOT_TRACK=0` where it was set | `updateCheck: "on"` |

Start the kernel with it as in the step that starts the site. On the machine of part A `aiopsctl plugin disable update-check`
turns it off at once. `aiops update-check` shows the request with every header and sends nothing:

```sh
docker compose --env-file /srv/aiops/state/.env -f deploy/compose/self-host-full.yaml exec kernel /aiops update-check
kubectl -n aiops exec deployment/kernel -- /aiops update-check
```

## A site that has its own observability

The profile `aiops-only` is the server alone. Install the chart as in part B with `-f values-aiops-only.yaml` before your
own values, and leave out `platformHealth` and `networkPolicy`. `kernel.patch` points the query rows at your stores, each with the name of a secret:

```yaml
kernel:
  patch: |
    - {id: metrics-query-http, config: {endpoint: "https://prometheus.example.internal", auth: {secret: store-token}}}
    - {id: logs-query-http, config: {endpoint: "https://logs.example.internal", auth: {secret: store-token}}}
    - {id: tool-traces-query, enabled: false}
```

The credentials are yours, so no token is made: put each into `secrets/<plugin>/store-token` and run
`sh connect.sh --chart aiops --secrets secrets --secrets-only`. `aiopsctl profile render --profile aiops-only --dump`
prints which row covers which signal.

Your alert router watches the kernel, and the kernel your alert router. This prints the rules for your ruler, the routes
for your alert router, and the rows for `kernel.patch` that go with them:

```sh
aiopsctl platform-health snippet --ingest https://aiops.example.com/v1/ingest/signal-ingest-alert-webhook \
  --platform-health https://pager.example.org/<token> \
  --metrics https://prometheus.example.internal/api/v1/otlp/v1/metrics
```

`--metrics` is where your metrics store takes OTLP over HTTP. The two rules on the page path read a series that the
kernel writes there by the row `telemetry-otlp` of the patch. Without the address they are left out, since a rule on a
series that nobody writes fires for ever. Where the store asks for a credential, the printed patch says how the row gets it.

The route reads its token from a file, which `--token-file` names. With the port-forward of
[More people](#check-the-site) this makes one:

```sh
SSL_CERT_FILE=ca.pem AIOPS_API_URL=https://localhost:8081 aiopsctl ingest-token create --name alert-router
```
