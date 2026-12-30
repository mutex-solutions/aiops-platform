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
| An OpenID Connect issuer at an https address, with [a client for this site](#the-people-and-their-issuer), and the names of the groups that administer and approve, or the claim `sub` of one person for each | People, and `aiopsctl` as a person | Nobody can sign in, ask, approve or hand over a secret |
| A server of the OpenAI-compatible API, with the id of its model, its key and its price | Questions and investigations | None is answered. Incidents open all the same |
| For each Kubernetes cluster: its address, the certificate of its authority and the token of an account that only reads | What an investigation reads of a cluster | It reads the metrics, logs and traces alone |
| A web address that takes a JSON body by POST, or an incoming webhook of [a chat service](#notices-in-a-chat) | The notices of incidents, approvals and digests | They reach nobody |

And the parts of a release: the reference of the server image by digest (the first line of `images.txt`),
`aiopsctl-<version>-linux-amd64.tar.gz`, whose directory `aiopsctl` holds the command `aiopsctl` and `bootstrap.sql`, and the
files that this page names: `deploy-<version>.tar.gz` of the release, or this repository at its tag. Where a command says
`<release>/bootstrap.sql`, it means the file in that directory. Run the commands from the directory where you unpacked the
`deploy` archive. The host needs `curl` and `openssl`.

## The people and their issuer

A person signs in at your OpenID Connect issuer, and the groups that the issuer names in the token say what he may do
here. Each site needs a client of its own, since two sites with one audience take each other's tokens. For Keycloak,
import this one into the realm. It is public, so it has no secret, and the device grant is the one way to sign in with
it.

```json
{
  "clientId": "aiops",
  "name": "aiopsctl",
  "protocol": "openid-connect",
  "publicClient": true,
  "standardFlowEnabled": false,
  "implicitFlowEnabled": false,
  "directAccessGrantsEnabled": false,
  "serviceAccountsEnabled": false,
  "attributes": {"oauth2.device.authorization.grant.enabled": "true"},
  "protocolMappers": [{
    "name": "groups",
    "protocol": "openid-connect",
    "protocolMapper": "oidc-group-membership-mapper",
    "config": {"claim.name": "groups", "full.path": "true", "id.token.claim": "true", "access.token.claim": "true", "userinfo.token.claim": "false"}
  }]
}
```

Any other issuer needs the same: a public client with the device grant (RFC 8628), tokens signed with RS256, ES256 or
EdDSA, a refresh token, and the groups in the token as a list of texts under one claim. An issuer that gives each client
another `sub`, as Entra ID does, makes two people of one who also signs in by a second client, such as that of a chat
link, and he could then approve what he asked for. There set `subjectClaim` of the row `identity-oidc` to a claim that
is the same for all, such as `oid`.

| A group of the kind | Its people may |
|---|---|
| `admin` | administer the tenant and hand over its secrets (`tenant-admin`), and ask and act (`operator`) |
| `operator` | ask, and act on incidents |
| `approver` | approve what somebody else asked for |
| `viewer` | read incidents, changes, findings and the fleet, and no ticket of an approval |

These roles count in the platform and not in the dashboards: see
[the people of the dashboards](#the-people-of-the-dashboards).

A role by group and one that is bound to a person by his `sub` add up. Who leaves a group loses its role with his next
token; what he set in motion before, such as a vote on an open ticket, goes on for a day at most. **Who works from Slack
is bound by `sub`**, as [More people](#check-the-site) has it: a Slack account brings no token, so it has no groups.

Five things to know:

- **A group is its full path.** With the mapper above a group at the top is `/platform-admins`, with the slash, and the
  name is compared as it stands. Do not turn full paths off: with short names `/guests/platform-admins` is
  `platform-admins` too, and whoever may make a group below `/guests` could then make administrators.
- **No claim that a person can edit.** Whoever may name groups at the issuer gives out these roles. A mapper that writes
  an attribute of a person's own profile into the claim gives him each role that he types.
- **A long list of groups.** The token goes into a header, and many proxies take 8 KiB of one and answer 400 for more.
  Some issuers leave out a claim that is too long, and then the person has no group here. Have the issuer send what this
  site needs alone. At Keycloak: make roles of the client, give them to the groups, and take the mapper
  `oidc-usermodel-client-role-mapper` with the claim name `groups` in place of the one above. The name of a group is
  then that of the role.
- **Each client whose tokens the site takes sends the claim.** A token without it says that the person is in no group,
  so his next ticket or run goes on without his roles.
- **Finish only a sign-in that you began.** Whoever talks you into opening his address and confirming his code acts as
  you then, and can approve as you. Leave `offline_access` out of the scopes where people approve: it makes a sign-in
  last for weeks.

An administrator can bind people by `sub` and make service tokens. Those stay when he leaves the group: look for what he
did in the chain (`aiopsctl audit export`).

**When somebody leaves.** A role by group ends at the issuer. One that `--admin`, `--approver`, `--viewer`,
`--platform-admin` or a list of `kernel.people` gave ends with the next start of the server whose settings name the person
no more, also where an administrator bound him to the same role by hand. The last platform-admin alone stays until there
is another one. One that was only bound by hand ends by `DELETE` in place of `PUT` on the route under
[More people](#check-the-site). That route keeps the last person who is bound as `tenant-admin`, also where a group has
administrators, so that a site whose issuer stops sending groups still has one: bind another person first, such as
yourself, and then delete.

**To sign in**, once the site is up, on any machine that has `aiopsctl`:

```sh
aiopsctl login https://aiops.example.com
aiopsctl whoami
```

`login` prints an https address and a code. Open the address in any browser, on this machine or on a phone, and confirm
the code; over ssh it is the same. The command keeps the sign-in in `~/.config/aiops`, for you alone, and renews it by
itself until the session at the issuer ends. `whoami` prints your subject, `<issuer>#<sub>`, and your groups as the
token has them, which is the first thing to look at where a role is missing. `aiopsctl token` prints the token, for a
script and for `curl`, and `aiopsctl logout` ends the sign-in. A site whose rules forbid the device grant leaves the
client out, and people put a token of the issuer into `AIOPS_API_TOKEN`, which goes before a sign-in everywhere.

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
which it cannot read, and nothing else. One of the five cordons a node, in whatever namespace its workloads are:
`--no-nodes` leaves it out, and `actions` of the row `remediation-executor-kubernetes` then names the four other actions, so
that this one is not offered. Read what the first command prints before you apply it:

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
  --issuer https://login.example.org/realms/it --audience aiops --client-id aiops --group admin=/platform-admins --group approver=/change-approvers \
  --platform-admin '<sub of the first administrator>' \
  --model-url https://models.example.com/v1 --model <id> --model-price 0.5,0.05,1.5 --model-key <file> \
  --cluster prod=prod \
  --notices https://hooks.example.org/<token>
```

`--group` is there as often as needed, with `admin=`, `operator=`, `approver=` or `viewer=` and the name of a group.
Where your issuer has no groups, name people by their claim `sub`: `--admin <sub>`, `--approver <sub>` and `--viewer <sub>`. Each run with
`--issuer` replaces what the one before said of the people, and whom it names no more has no role by it from the next
start of the server on. `--groups-claim` is for a claim of another name than
`groups`, and `--scopes` for other scopes than `openid`.

`--edge-host` is the name by which hosts reach the gateway. To let other machines reach it, set
`AIOPS_EDGE_ADDRESS=0.0.0.0` in the environment of this command. `--model-price` has the dollars for a million tokens
in, in from the cache, and out; `0,0,0` is for a model that costs nothing. An address that holds a token may be in a
file, whose name you give in its place. An issuer or a model with a certificate of your own authority needs
`--authorities <file>`, a file in PEM with every authority that the kernel is to trust, the public ones too where it
calls a public address. A later run keeps it.

Once a day the site asks the project for its newest version, and first after a whole day.
`AIOPS_UPDATE_CHECK=off` in the environment of this command [turns that off](#the-update-check).

`--platform-admin` names who may manage plugins, which is to install code. Give it once for each subject, with
`--issuer`. It names nobody by default, and no group gives it. On an installed site, run step 3 again with the issuer,
the audience and all the people and groups, the new `--platform-admin` among them, and then the command that it prints,
which starts the kernel again. A run without the options of people keeps the old answers and gives no new role.

Which publishers the site trusts stands in `$AIOPS_HOME/trust.yaml`, to which `aiopsctl trust add` adds a key. A run with
`--issuer` writes the people of `--approver` and `--platform-admin` into it as `confirmers`, in one line of its own: those who may
later agree when somebody adds a publisher in the web interface. Nothing reads that line today. If you write `confirmers`
yourself, the script leaves the file alone.

It ends with `NOT SET YET` and what is missing, if anything is.

**4. Start.**

```sh
docker compose --env-file /srv/aiops/state/.env -f deploy/compose/self-host-full.yaml up --detach
```

**5. Connect.** The rows of the kernel, the dashboards and the watch over the page path need service tokens, which
only a running site can make. The first one is there five to ten minutes after the first start, and the script waits
for it. Sign in as an administrator first. Until the site has started, `login` says that it is not there: try again.

```sh
aiopsctl login http://127.0.0.1:8080
deploy/helm/aiops/connect.sh --state /srv/aiops/state
```

The script asks `aiopsctl token` before each call, so a token of a few minutes does. It takes the sign-in to
`http://127.0.0.1:8080`; if you signed in at another address of this site, set `AIOPS_API_URL` to that. With a token in `AIOPS_API_TOKEN` it takes that one, and says
so when it ends.

It hands over the key of the model and the credential of the cluster too, removes them from the disk, and prints the
one command that starts what has to read a new token. Run that. The tokens live for 365 days. Thirty days before one
ends, a notice says so to whoever gets those of incidents: run `connect.sh --renew` then, and the command that it
prints. The certificates of the site are as old, so that run may make new ones, and then the command starts the gateway too.
The same people get a notice 30 days before the certificate of the gateway ends, unless it was renewed by then.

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

You bring a PostgreSQL server with two databases and a login that owns the one of the dashboards. By default the databases
are `aiops` and `dashboard`, the role prefix is `aiops_`, and the login of the dashboards is `dashboard`. The tests of the
project run on PostgreSQL 16, and those of the kernel and of the bootstrap on 18.7 too. Other versions are untested. For
a server that is not 16 set `global.database.majorVersion` in the values below, by which the dashboards write their queries.
The kernel and the dashboards connect with `sslmode=verify-full`: the server needs a certificate of a public
authority for the name in `--database`. With one of your own authority give `secrets.sh` the option
`--database-tls require`, which encrypts and does not check the server, and for a server with no TLS
`--database-tls disable`.

On the machine from which you run `kubectl`, set up `aiopsctl` as in the first step of part A, without the last command.

**1. The secrets.** Run this once and keep `secrets.yaml` like a password. A site whose Secrets come from GitOps or an
external store applies no file: see [its section](#secrets-from-gitops-or-an-external-store).

```sh
cd deploy/helm/aiops
sh secrets.sh --database db.example.com:5432 --edge-host aiops.example.com --passwords passwords.sql \
  --platform-health https://pager.example.org/<token> --notices https://hooks.example.org/<token> > secrets.yaml
kubectl apply -f secrets.yaml
kubectl -n aiops create secret generic aiops-model --from-file=api-key=<file with the key of the model>
```

Run `bootstrap.sql` of the release and then `passwords.sql` on the database `aiops`, as an administrator of the server.
The setting names the roles, which the profile and the passwords file expect with this prefix:

```sh
PGOPTIONS='-c aiops.bootstrap_role_prefix=aiops_' psql -v ON_ERROR_STOP=1 -h db.example.com -U <administrator> -d aiops \
  -f <release>/bootstrap.sql -f passwords.sql
```

**Two sites on one server.** Give each site its own databases, role prefix and dashboards login. For the second site, run
these statements as a PostgreSQL administrator:

```sql
CREATE DATABASE aiops_west;
CREATE ROLE dashboard_west LOGIN;
CREATE DATABASE dashboard_west OWNER dashboard_west;
REVOKE CONNECT ON DATABASE dashboard_west FROM PUBLIC;
```

Give `secrets.sh` the options `--database-name aiops_west`, `--role-prefix west_`, `--dashboards-database dashboard_west`
and `--dashboards-login dashboard_west`. Write a separate file with `--passwords passwords-west.sql`.
Run the bootstrap and passwords files on the second kernel database:

```sh
PGOPTIONS='-c aiops.bootstrap_role_prefix=west_' psql -v ON_ERROR_STOP=1 -h db.example.com -U <administrator> -d aiops_west \
  -f <release>/bootstrap.sql -f passwords-west.sql
```

Use `global.database.name: aiops_west` and `global.database.rolePrefix: west_` in the second site's values. `secrets.sh`
prints these values on standard error. The dashboards database name and login are in `GF_DATABASE_URL` in its Secret alone;
the chart has no value for either. Each site has its own two namespaces: the kernel goes in `controlNamespace`, and the
release goes in the namespace of the backends. Pass the matching `--namespace` and `--backends` to `secrets.sh`. Set
`dashboardUi.namespaceOverride` to `controlNamespace` and the bundled store's `global.objectStore.endpoint` to
`object-store.<controlNamespace>.svc:8333`. In one cluster one site alone may have `kernel.leases`, since the namespace
`aiops-leases` has a fixed name.

**2. The values.**

```yaml
platformHealth: {receiver: {secret: aiops-alert-router}}
networkPolicy: {clusterRanges: [<nodes>, <pods>, <services>]}
kernel:
  people:
    issuer: "https://login.example.org/realms/it"
    audience: aiops
    login: {clientID: aiops}
    # Or people by their claim sub, beside the groups or in their place: admins, approvers and viewers: [<sub>].
    # platformAdmins may manage plugins. No group gives that, so each is named by the claim sub.
    platformAdmins: ["<sub of the first administrator>"]
    groups: {admins: [/platform-admins], approvers: [/change-approvers]}
  model: {url: "https://models.example.com/v1", id: "<id>", price: {input: "0.5", cachedInput: "0.05", output: "1.5"}, apiKey: {secret: aiops-model, key: api-key}}
  notices: true
  # The name that the label cluster of the alerts of this cluster has, and the namespaces whose workloads an
  # approved action may change. This cluster is read without it. nodes: true beside the namespaces lets an approved
  # action cordon a node, and refuseManaged: true refuses what a GitOps controller would undo.
  clusterName: prod
  leases: {enabled: true, namespaces: [shop]}
```

`kernel.model.apiKey` names the Secret of the namespace `aiops` with the key of the model, and the key in it. For a model
that asks for none leave out both this and the Secret. The kernel reads it at a start, so after a change run
`kubectl -n aiops rollout restart deployment/kernel`. The value counts before a key that `connect.sh --secrets` handed
over, so a site that did that may set it at any time.

Hosts and other clusters reach the service `gateway`, port 8443, under the name of `--edge-host`, so set
`gateway.service.type: LoadBalancer` or forward TCP to it: the TLS ends in the gateway. A cluster that watches itself needs no load balancer.

`podAnnotations` puts annotations of yours on every pod, such as those of a service mesh. The comment at the value
in `values.yaml` of the chart shows how the three packaged charts get them.

**One limit of a row.** In `kernel.patch`, `config` replaces everything in a row's config. Use `set` to replace
one top-level field and leave the rest, such as the people of the row below, alone. This gives an investigation
60 steps. It replaces the whole `limits`, so write there each other limit that an earlier patch of yours has set.

```yaml
kernel:
  patch: |
    - id: tenant-directory
      set:
        limits: {runBudgets: {incident/investigate: {steps: 60}}}
```

**3. Start.** The chart has the digest of the server image in its values. Use the chart version of your release. The
version in these commands matches `Chart.yaml`. Charts are published to OCI only for final releases from `0.2.0` on.
For earlier releases or candidates, skip the OCI commands.

```sh
helm install aiops oci://ghcr.io/mutex-solutions/charts/aiops --version 0.1.1 -n aiops-backends -f values.yaml
```

For an older release or a site without a network, use the `.tgz` from the release instead:

```sh
helm install aiops aiops-0.1.1.tgz -n aiops-backends -f values.yaml
```

To check the signature of a chart in the registry before you install it, save the project's
[`docs/release.pub`](https://github.com/mutex-solutions/aiops-platform/blob/main/docs/release.pub) as `release.pub`:

```sh
cosign verify --key release.pub --insecure-ignore-tlog=true ghcr.io/mutex-solutions/charts/aiops:0.1.1
```

Omit `--version` to see the newest chart, or give a range to see the newest one that matches it:

```sh
helm show chart oci://ghcr.io/mutex-solutions/charts/aiops
helm show chart oci://ghcr.io/mutex-solutions/charts/aiops --version '~0.2.0'
```

Use the OCI address directly with `helm pull` and `helm install`. For a chart dependency, use the parent address
`oci://ghcr.io/mutex-solutions/charts` as its repository, and `aiops` or `aiops-agent` as its name. There is no index:
`helm repo add` and `helm search repo` are for the older kind of repository and do not work with an OCI address.

An issuer or a model with a certificate of your own authority needs `--set-file kernel.authorities=<file in PEM>` here and
at each later upgrade, or the text under `kernel.authorities` of the values. The public ones stay trusted beside it. The
notes name each value that is not set, and what stands still without it.

`kernel.people.platformAdmins` names who may manage plugins, which is to install code. It is empty by default, and no
group gives it. On an existing release, add the subjects you choose to the values of the site and run `helm upgrade`. An
upgrade does not turn anyone in `admins`, `approvers` or a group into a `platform-admin`.

Once a day the site asks the project for its newest version, and first after a whole day. `updateCheck: "off"` under
`kernel` of the values [turns that off](#the-update-check).

**4. Connect.** As in part A, a running site makes its own tokens. The script reaches it with your `kubectl`. The key
of the model waits in a directory as `<plugin>/<name of the secret>`. Sign in as an administrator first, at the address
where people reach the site, or at `http://127.0.0.1:8080` beside `kubectl -n aiops port-forward service/kernel 8080`.
`AIOPS_API_URL` is that address, by which the script knows which of your sign-ins is the one of this site.

```sh
mkdir -p secrets/llm-provider-openai-compatible
cp <file with the key> secrets/llm-provider-openai-compatible/api-key
aiopsctl login https://aiops.example.com
AIOPS_API_URL=https://aiops.example.com sh connect.sh --chart aiops --secrets secrets
```

With `--secrets secrets` it also hands over the secrets of the plugins, each in a file `secrets/<plugin>/<name of the secret>`,
or `secrets/<owner>/<plugin>/<name of the secret>` for a plugin that is not of `aiops`.
Without `kernel.model.apiKey` the key of the model is one of them, `secrets/llm-provider-openai-compatible/api-key`.

Now add `telemetryToken: true` under `kernel` in `values.yaml` and keep it there: an upgrade without it ends the watch over the page path.

```sh
helm upgrade aiops oci://ghcr.io/mutex-solutions/charts/aiops --version 0.1.1 -n aiops-backends -f values.yaml
```

Or use the archive of the same release:

```sh
helm upgrade aiops aiops-0.1.1.tgz -n aiops-backends -f values.yaml
```

Thirty days before the tokens end, `sh connect.sh --chart aiops --renew` makes the next ones, and starts the dashboards and
the kernel again, which read them. The certificate of the gateway ends after a year too, and then no agent gets in. A notice
says so 30 days before to whoever gets those of incidents, and has the command for the next one, as the notes do.

An uninstall leaves the volumes of the stores and of the kernel, and the Secrets. The notes of the chart say how to
list and delete the volumes.

Back up both databases, the volumes of the object store and of the kernel, and `secrets.yaml` or your store,
whose `kek-key` opens what the database holds.

### Who may sign a plugin

On a cluster nobody edits the volume of the server, so the values name whom the site trusts. `kernel.trust` is a whole
`trust.yaml` as a map:

```yaml
kernel:
  trust:
    signers:
      - key: |
          -----BEGIN PUBLIC KEY-----
          <the key of the publisher>
          -----END PUBLIC KEY-----
        ids: [acme/*]
        runtimes: [remote] # leave it out for plugins without code alone
```

Compare the key with the fingerprint that the publisher shows: `aiopsctl key show <file>` prints it. Each list is sorted, and has each entry
once. Where `kernel.trust` or `kernel.people.platformAdmins` is set, the server reads this file and no `trust.yaml` of its volume.
The chart adds `confirmers` from `approvers` and `platformAdmins` where you write none. They and `additions` (`two-people`, `one-person` or
`"off"`, in quotes) are for the web interface, which cannot add a publisher yet.

### As a dependency of your own chart

Put this in the wrapper's `Chart.yaml`:

```yaml
apiVersion: v2
name: site
version: 0.1.0
dependencies:
  - {name: aiops, version: "0.1.1", repository: "oci://ghcr.io/mutex-solutions/charts"}
```

In its `values.yaml`, put the chart's values below `aiops:`:

```yaml
aiops:
  platformHealth: {receiver: {webhook: {url: "https://notify.example.com/aiops"}}}
  networkPolicy: {clusterRanges: [192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24]}
  kernel:
    people: {issuer: "https://login.example.org/realms/it", admins: [<sub>]}
    model: {url: "https://models.example.com/v1", id: "<id>", price: {input: "0", cachedInput: "0", output: "0"}}
```

Replace the example ranges with those of your nodes, pods and Services. Values below `global:` of the wrapper reach
the chart too, as do those below `aiops.global:`. Run `helm dependency update`,
then install the wrapper as you would the chart: the release goes into the namespace of the backends. Use one install for a
release name and pair of namespaces. The logs store's rollout operator stays off. With a release up to and including 0.1.1,
set `aiops: {logsStore: {rollout_operator: {enabled: false}}}` in the wrapper, and put its `.tgz` into the directory `charts/`
of the wrapper, since the registry has the charts from `0.2.0` on. The scripts `secrets.sh` and `connect.sh` are
in the packaged chart archive and in the deploy archive of the release.

## Plugin registries

For a plugin installed through the web interface, the server reaches the registry. Name a registry that asks
for a password or resolves to a private address. Write the OCI authority, with no scheme or repository:
`registry.example.org`, `registry.example.org:5443` for a port other than 443, or `[fd00::1]:5443` for IPv6.
Use the same authority in the plugin address and in the `auths` entry of Docker's `config.json`. Give the
credential permission to pull and nothing else. A credential helper on the host is not a credential file for the server.

**Compose.** Pass `--registry registry.example.org:5443=/path/to/config.json` to
`deploy/compose/self-host-full/prepare.sh`, or `--registry mirror.internal.example.org` with no file for an
anonymous registry. Repeat the option for the whole list. With no `--registry` options a later run keeps the
list in `AIOPS_REGISTRIES` in `.env`. The installer copies each file to `patch/registries/<authority>/config.json`
of the state directory, which the server mounts read-only outside its file references. After changing
the list, use `docker compose up --detach` as in step 4. To rotate a credential, replace the copy with the same
owner and mode; the next pull reads it again.
Replacing the list does not erase the copies for registries you removed. Remove those files when you no longer need them.

**Helm.** In the control namespace, give each registry that needs a credential an existing Secret with the
Docker config JSON. Put the Secret's name, not its contents, in the values:

```yaml
kernel:
  registries:
    - host: registry.example.org:5443
      existingSecret: plugin-pulls
      key: .dockerconfigjson
    - host: mirror.internal.example.org
```

`key` defaults to `.dockerconfigjson` when you name a Secret. Leave out both fields for an anonymous registry.
The pod can start before the Secret arrives; a pull that needs the file is refused until it is mounted.
The server reads the new credential on the next pull after the volume picks up a Secret change.

Both installers pass `AIOPS_REF_REGISTRIES`, a JSON list of `{host, credentials}` entries with an absolute path
**in the server** or `credentials: ""`. A `registries` key in the `plugin-manager` row config takes precedence
over that list, even when set to `[]`. The row checks the exact form of each authority when it starts. Registry
entries do not override a refusal from the site's dialer. A token realm or redirect at a different private
authority must also be named as a registry (no credential needed) or as an index in the operator's `trust.yaml`.

## Secrets from GitOps or an external store

The chart reads its Secrets by their names, and it does not matter who wrote them. The two exceptions are the receiver of
`platformHealth.receiver`, whose Secrets the chart makes itself unless the receiver is `{secret: <name>}`, and the token of the
account `aiops-lease-issuer`, which the cluster writes. So a site may have every Secret from its repository or from an external
store, and then runs no `secrets.sh`. A pod whose Secret is not there yet waits for it. `aiops` is `controlNamespace` here, and
`aiops-backends` the namespace of the release. The database and login names in the table are the defaults.

| Secret, and its namespace | Keys | Written by | Form | After a change |
|---|---|---|---|---|
| `aiops-kernel` in `aiops` | `kek-key` | You, once | 32 random bytes, or their text in base64 as `openssl rand -base64 32` prints it, and never a password | Never change it: what the database holds sealed opens with this key alone. From the bytes to their base64 text is no change |
| `aiops-kernel` in `aiops` | `sql-runtime-dsn`, `sql-platform-dsn`, `sql-migration-dsn`, `sql-role-admin-dsn` | You | `postgres://<login>:<password>@<host:port>/aiops?sslmode=verify-full`, with the logins `aiops_s_runtime_login`, `aiops_s_platform_login`, `aiops_s_migration_login` and `aiops_s_role_admin`, each with its password in the database | Start `kernel` |
| `aiops-kernel` in `aiops` | `s3-endpoint`, `s3-bucket`, `s3-access-key`, `s3-secret-key` | You | For the bundled store `http://object-store.aiops.svc:8333` and `kernel`. The two keys are those of `aiops-object-store` | Start `kernel` |
| `aiops-kernel` in `aiops` | `gateway-ca` | You | PEM: the authorities of the certificate of the gateway, and that of `internal-cert`, by which `connect.sh` checks the kernel | Start `kernel` |
| `aiops-kernel` in `aiops` | `edge-cert`, `edge-key`, `internal-cert`, `internal-key` | You | PEM: a server certificate for `kernel-edge`, and one for `localhost` and `127.0.0.1`, each with its key | Start `kernel` |
| `aiops-kernel` in `aiops` | `edge-url`, `metrics-query-url`, `logs-query-url`, `traces-query-url` | You | `https://<edge host>:8443`, by which agents reach the gateway; `https://gateway:8443/prometheus`; and twice `https://gateway:8443` | Start `kernel` |
| `aiops-kernel` in `aiops` | `notices-url` | You, for `kernel.notices: true` | An http or https address | Start `kernel` |
| `aiops-kernel` in `aiops` | `telemetry-authorization` | `connect.sh`, or you as below | `Bearer <service token>` | Start `kernel` |
| The one that `kernel.model.apiKey` names, in `aiops` | The one that it names | You | The key of the model | Start `kernel` |
| `aiops-gateway-tls` in `aiops` | `cert.pem`, `key.pem`, `edge-ca.pem` | You, or a certificate controller | PEM: a server certificate for `gateway`, `gateway-replicas` and each name by which agents come, its key, and the authority of `edge-cert`. `gateway.secretKeys` takes other names, such as `tls.crt` | The certificate and its key count at once. For `edge-ca.pem` start `gateway` |
| `aiops-object-store` in `aiops` and in `aiops-backends` | `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` | You | The same two texts in both, and in `aiops-kernel` | Start `object-store`, `kernel` and the four stores |
| `aiops-alert-router` in `aiops-backends` | `alert-router.yaml` | You | The whole configuration of the alert router, as `secrets.sh --platform-health` writes it | Start `metrics-store` |
| `aiops-alert-router` in `aiops` | `platform-health` | You | The https address of the webhook, or the fields of the receiver in YAML | Start `kernel` |
| `aiops-dashboard-ui` in `aiops` | `admin-user`, `admin-password` | You | Text | Nothing: they count at the very first start alone |
| `aiops-dashboard-ui` in `aiops` | `GF_DATABASE_URL`, `kernel-db-address`, `kernel-db-sslmode`, `kernel-db-password` | You | `postgres://dashboard:<password>@<host:port>/dashboard?sslmode=verify-full`; then `<host:port>`, `verify-full` and the password of the login `aiops_s_reader_login` | Start `dashboard-ui` |
| `aiops-dashboard-ui` in `aiops` | `ca.pem` | You | PEM: the authority of the certificate of the gateway | Start `dashboard-ui` |
| `aiops-dashboard-ui` in `aiops` | `service-token` | `connect.sh`, or you as below | A service token | Start `dashboard-ui` |
| `aiops-authority` in `aiops` | `ca.pem`, `ca.key` | You, where `secrets.sh --renew` is to make the next certificate | PEM: the authority of the site with its key | No pod reads it |

A value that is neither PEM nor YAML is one line with no line end behind it. `kek-key` in base64 and the key of the model may have
one. "Start" is `kubectl -n <namespace> rollout restart deployment/<name>`, or `statefulset/<name>` for a store. A pod reads these
values at a start, so a new one counts from then on.

Keep the names of the table: `connect.sh` and the notes of the chart go by them. Where one has to differ, `kernel.secret`,
`gateway.secret`, `objectStore.secret` and `platformHealth.receiver.secret` name it. That of the object store stands at
`logsStore.singleBinary.extraEnvFrom` and `tracesStore.tempo.extraEnvFrom` too, and that of the dashboards at four places below
`dashboardUi`. The profile `aiops-only` needs two of these Secrets, both in `aiops`: `aiops-object-store`, and `aiops-kernel` without
`edge-cert`, `edge-key`, `edge-url`, `telemetry-authorization` and the address of a signal whose row your `kernel.patch` sets.

What is off by default names a Secret of `aiops` in its own value, and you write each: `kernel.pullSecrets`, `envSecret` and `files.secret`
of `harnessSidecar` and `oncallEngine`, and `identitySecret` of an entry of `plugins.remote`.

**The first values.** The shortest way is one run of `secrets.sh` as in step 1 of part B, on a machine that may hold them. Put each value of
`secrets.yaml` into your store and delete the file. The file has them in base64, so decode each. Take the text of `kek-key` as it
stands there: that is its text form. `passwords.sql` still goes into the database.

**The tokens.** Only a running site can make its service tokens, so this part is by hand once and again each year. Give `service-token` and
`telemetry-authorization` any text at first, such as `none`. `connect.sh` leaves a key that has a text as it is, so it waits for the
site, makes the tokens of the kernel's own rows, which are in the database, and patches no Secret. The two others you make, with
`kubectl -n aiops port-forward deployment/kernel 8080` beside it, and put them into the store:

```sh
export AIOPS_API_URL=http://127.0.0.1:8080 AIOPS_API_TOKEN=<token of the first administrator>
sh connect.sh --chart aiops
aiopsctl service-token create --name dashboards --scope metrics:read --scope logs:read --scope traces:read --scope profiles:read
aiopsctl service-token create --name kernel-telemetry --scope metrics:write
```

The first is `service-token`, and the second, behind the word `Bearer` and a space, `telemetry-authorization`. Once the Secrets have them, start
`dashboard-ui` and set `kernel.telemetryToken: true`, which starts the kernel. A year later make the two again, store them, and then run
`sh connect.sh --chart aiops --renew`. It writes tokens of its own into the two Secrets as well, and your controller puts back those of
the store, which are as good.

## Check the site

`AIOPS_API_URL` is where people reach the public listener. On the machine of part A it is this address; on a cluster it
is that of your ingress in front of the service `kernel`, port 8080. Without it `aiopsctl` takes the site of the last
login.

```sh
export AIOPS_API_URL=http://127.0.0.1:8080
aiopsctl login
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
As in part B, use the OCI form only for final releases from `0.2.0` on.

```sh
aiopsctl agent token create > cluster.token
kubectl create namespace telemetry
kubectl -n telemetry create secret generic aiops-agent-token --from-file=token=cluster.token
aiopsctl agent render --profile agent-k8s --edge-url https://aiops.example.com:8443 --cluster prod --ca <ca.pem> > agent.yaml
helm install aiops-agent oci://ghcr.io/mutex-solutions/charts/aiops-agent --version 0.1.1 -n telemetry -f agent.yaml --set enrol.tokenSecret=aiops-agent-token
```

For the signature check, use `ghcr.io/mutex-solutions/charts/aiops-agent:<version>` with the same key. For an older
release or a site without a network, use its archive:

```sh
helm install aiops-agent aiops-agent-0.1.1.tgz -n telemetry -f agent.yaml --set enrol.tokenSecret=aiops-agent-token
```

`--cluster` sets the label `cluster`, so it is the same name as in `prepare.sh --cluster <name>=...` in part A or
`kernel.clusterName` in part B. The token lives one hour and serves one enrolment by default.
The operator in the chart has administrator rights on the cluster; the chart's notes say so.

**More people.** Give somebody a role at your issuer, by [a group](#the-people-and-their-issuer). For one person, such
as one who works from Slack, an administrator binds `viewer`, `operator`, `approver` or `tenant-admin` to his subject.
That is `<issuer>#<sub>`, as `aiopsctl whoami` prints it, with each character outside of letters, digits and `-._~`
written as `%XX`, and the route is on the internal listener. The token goes in by a pipe, since every user of the machine
can read the arguments of a command:

```sh
printf 'Authorization: Bearer %s\n' "$(aiopsctl token)" | curl --cacert <certificate> -X PUT -H @- \
  "https://localhost:8081/v1/admin/bindings/<subject>/operator"
```

On the machine of part A the certificate is the field `certificate` of `$AIOPS_HOME/run/admin.json`. On a cluster it
is the key `ca.pem` of the Secret `aiops-authority`, and `kubectl -n aiops port-forward deployment/kernel 8081` opens
the address.

**Plugin managers.** At the next start the people whom you name for it are `platform-admin`, and nobody else becomes one. The
role is apart from those of a tenant. Whom the settings name no more loses it at the start after that, also where somebody gave
him the same role by hand. The last `platform-admin` stays, with a warning in the log at each start, until there is another
one: so an empty list takes the role from all but one, and to take it from him too, name somebody else. Who was taken off
by `DELETE /v1/admin/platform-users/…` while the settings still name him stays off. Plugin management is still on the
internal listener. See [Who sees what](web.md#who-sees-what) for the web landing.

**The dashboards** are at port 3000 of the machine, or behind the service `dashboard-ui`. The user is `admin`, and the
password is in `dashboard-ui/admin-password` of the state directory or in the Secret `aiops-dashboard-ui`. To have
incidents and changes marked on them, make a service account with the role Editor there, put its token into the file
`annotator/annotation-token` of a directory, and hand that over with `connect.sh --secrets`.
See [the next section](#the-people-of-the-dashboards) for the sign-in.

## The people of the dashboards

The dashboard server is Grafana. The sign-in of the dashboards is one of its own: a user name and a password that
the dashboard server keeps in its own database. It is not the sign-in of the platform. `aiopsctl login`, the
issuer, and the groups and roles of `kernel.people` or of `prepare.sh --group` do not count there. Neither the
Compose files nor the chart connects the dashboards to the issuer. A site can set that up itself in the settings of
the dashboard server (with the chart below `dashboardUi`); this project has not tried it. Nobody sees a dashboard
without a sign-in, and nobody can make an account for himself.

| The role | What he may do |
|---|---|
| `Viewer` | reads every dashboard and changes none; cannot see the list of the accounts |
| `Editor` | as `Viewer`, and makes and edits dashboards of his own; the five dashboards of the release are files and cannot be saved in the server |
| `Admin` | as `Editor`, and also sets the role of each account and manages the data sources |

The account `admin` of the install is the administrator of the server too, so it is the one that makes and disables
accounts.

**A role there does not limit what somebody can read**: a `Viewer` can send a query of his own to every data source,
so he can read all the metrics, logs, traces and profiles of the site and the views of the incidents and changes.
Give an account to nobody who may not see all that.

**To add a person in the pages.** Sign in as `admin`, open Administration, then Users and access, then Users, then
New user; give a name, a user name and a first password, and hand that over in a safe way. He changes it in his
profile. A new account has the role `Viewer`; another one is chosen on the page of the user under Organizations.

**The same by a call.** It asks for the password of `admin` and shows it to no other user of the machine:

```sh
curl -u admin -H 'Content-Type: application/json' http://127.0.0.1:3000/api/admin/users -d @person.json
```

Here `person.json` is `{"name": "Ann Lee", "login": "ann", "email": "ann@example.com", "password": "<a first password>"}`;
delete it afterwards. The answer has the id, by which this changes the role:
`curl -u admin -X PATCH -H 'Content-Type: application/json' http://127.0.0.1:3000/api/org/users/<id> -d '{"role": "Editor"}'`.
On a cluster `kubectl -n aiops port-forward service/dashboard-ui 3000:80` opens that address.

**When somebody leaves.** Disable or delete the account there. Leaving a group of the issuer does nothing to it.
By a call: `curl -u admin -X POST http://127.0.0.1:3000/api/admin/users/<id>/disable`.

**What is not there yet.** The groups of the issuer give roles in the platform
([issue 50](https://github.com/mutex-solutions/aiops-platform/issues/50)); the same for the dashboards is not built.
The web interface of the server ([web.md](web.md)) is the way to give somebody the incidents without an account of
the dashboards: there people sign in at the issuer and their platform roles count.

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

## The web interface

The server has pages for people: incidents, questions to the agent, changes, tickets, findings, the fleet and the
site. They are switched off until you name the address of your site and a client of your issuer:
[the web interface](web.md).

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
`sh connect.sh --chart aiops --secrets secrets --secrets-only`, with `AIOPS_API_URL` as in part B. `aiopsctl profile render --profile aiops-only --dump`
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

The route reads its token from a file, which `--token-file` names. With the port-forward of [More
people](#check-the-site) this makes one. The internal listener has no sign-in of its own, so the command gets the token
of yours:

```sh
AIOPS_API_TOKEN=$(aiopsctl token) SSL_CERT_FILE=ca.pem AIOPS_API_URL=https://localhost:8081 aiopsctl ingest-token create --name site-alert-router
```

Any name but `alert-router` does, in each profile. In `self-host-full` the platform makes a token of that name for its own
alert router and revokes every other one that has it, so a sender of yours with that name is refused there.

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
