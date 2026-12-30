# The lab: how a reading is made

A page for the maintainer who runs evaluation tier V1, the 24 cases of `lab/eval/cases` on the product as it
is released (ADR-027). Nothing here ships, and no pull request waits for it.

**You have a model and want to see how it does?** Then read [the guide of the leaderboard](../docs/leaderboard.md): six of
the cases on one machine, by one script. [The last section](#9-the-short-way) says what that script leaves out.

**State on 2026-12-27.** The weights of both arms are chosen. Single tries of about half of the cases ran on real
estates with the default arm, and what they showed is mended in the cases, the runner and the product. The mended
cases, the other ones and the second arm still need their try, and no reading was made.

## 1. What is needed

| What | Why |
|---|---|
| One machine with Linux x86-64, root, `/dev/kvm`, 8 processors, 32 GB of memory and 200 GB of disk, for each estate | It carries the site, the cluster and the host. The change of a firewall rule and of the service manager needs root. It is a maintainer's machine and never a runner of the CI |
| The pinned container runtime with Compose, QEMU, Git and the client of OpenSSH, at the pins of the register: `container-runtime`, `docker-compose`, `qemu`, `lab-git`, `lab-ssh` | On Ubuntu 24.04: `apt-get install qemu-system-x86=1:8.2.2+ds-0ubuntu1 qemu-system-common=1:8.2.2+ds-0ubuntu1 qemu-system-data=1:8.2.2+ds-0ubuntu1 qemu-utils=1:8.2.2+ds-0ubuntu1 git=1:2.43.0-1ubuntu7 openssh-client=1:9.6p1-3ubuntu13` |
| Go and a checkout of the commit that the image of the server was built from | `aiopsctl eval` builds the runner and the grader from it |
| A machine that serves two sets of weights, one after the other or at once | Each arm is weights that the lab serves itself (decision 11). Private addresses alone: the second arm has no way out |
| Time | About 60 hours on one estate for 144 case-runs, or 15 on four, by the times of the rules. The first reading shows the real ones: `elapsed` in each record |

The names below are used in the commands:

```sh
SITE=/srv/shop/site      # the state directory of the site, of prepare.sh
ESTATE=/srv/shop/estate  # of lab/estate/up.sh
HOST=/srv/shop/host      # of lab/host/machine.sh
LAB=/srv/shop/lab        # the files that site.yaml names; mode 0700
EDGE=edge.shop.example   # a name of this machine that the cluster and the host resolve, or --edge-address
```

No name on the estate may hold a forbidden word (decision 4). `aiops-lab-runner` and `aiops-lab-login`
stand on the host alone, in places that the agent does not read.

## 2. The site

The compose of `self-host-full`, as it is released, by `deploy/compose/self-host-full/prepare.sh`. Set
`AIOPS_EDGE_ADDRESS` to the address of this machine, so that the cluster and the host reach the gateway:

```sh
AIOPS_EDGE_ADDRESS=<address> deploy/compose/self-host-full/prepare.sh --home <home> --state $SITE \
  --bootstrap <release>/bootstrap.sql --edge-host $EDGE --edge-host gateway --platform-health none
docker compose --env-file $SITE/.env -f deploy/compose/self-host-full.yaml up --detach
```

Its people come from an identity issuer of yours, as at any site, and one of them is `tenant-admin`. As that
person, with `AIOPS_API_URL` set and after `aiopsctl login`:

```sh
umask 077
# The routes of an operator are on the internal listener, which has another certificate after each start.
python3 -I -c 'import json, sys; print(json.load(open(sys.argv[1]))["certificate"])' <home>/run/admin.json > $LAB/admin.pem
admin() { printf 'Authorization: Bearer %s\n' "$(aiopsctl token)" | curl -fsS --cacert $LAB/admin.pem -H @- -X PUT "$@"; }
# The runner reads, and nothing more. Its name tells the product nothing.
aiopsctl service-token create --name desk --scope metrics:read --scope logs:read --scope traces:read > $LAB/desk.token
admin "https://127.0.0.1:8081/v1/admin/bindings/aiops-service%23desk/viewer"
# This command asks the internal listener, which has no sign-in of its own, and the two below the public one.
AIOPS_API_TOKEN=$(aiopsctl token) SSL_CERT_FILE=$LAB/admin.pem AIOPS_API_URL=https://127.0.0.1:8081 aiopsctl ingest-token create --name shop-deploy > $LAB/shop-deploy.token
aiopsctl agent token create --ttl 24h --uses 1 > $LAB/web-1.token
aiopsctl agent token create --ttl 24h --uses 1 > $LAB/shop-east.token
```

The three query rows have the secret `service-token` as `deploy/compose/self-host-full/kernel.patch.yml` says.

The transcripts are read in the database, which has no port on this machine, by the address of its container:

```sh
address=$(docker inspect -f '{{(index .NetworkSettings.Networks "aiops-self-host-full_store").IPAddress}}' aiops-self-host-full-kernel-db-1)
printf 'postgres://postgres:%s@%s:5432/aiops?sslmode=disable' "$(cat $SITE/db/superuser-password)" "$address" > $LAB/database
```

## 3. The estate

```sh
lab/estate/up.sh --state $ESTATE --ingest-token $LAB/shop-deploy.token
```

It makes the cluster `shop-east`, its controller, the tree and the shop. Then the site gets its read credential,
and the cluster its agent, as `docs/adr/ADR-005-charts.md` has it:

```sh
admin --data-binary @$ESTATE/reader.kubeconfig "https://127.0.0.1:8081/v1/admin/secrets/aiops%2Ftool-kubernetes-read/cluster"
aiopsctl agent render --profile agent-k8s --edge-url https://$EDGE:8443 --cluster shop-east --ca $SITE/tls/ca.pem > $LAB/agent.yaml
export KUBECONFIG=$ESTATE/kubeconfig
helm install aiops-agent <release>/aiops-agent-0.2.0.tgz -n telemetry --create-namespace -f $LAB/agent.yaml --set enrol.tokenSecret=<a Secret with shop-east.token>
```

Add the row `- {id: "pillar-incident:tool-kubernetes-read", config: {kubeconfig: cluster}}` to
`$SITE/patch/aiops.patch.yml` after the last run of `prepare.sh`, which writes that file anew, and `connect.sh` runs
it once more. Start the kernel again. Nothing gives the site a credential that writes to the cluster.

```sh
lab/host/machine.sh create --state $HOST --edge-host $EDGE --edge-address <address> --edge-ca $SITE/tls/ca.pem
lab/host/machine.sh enrol --state $HOST --edge-url https://$EDGE:8443 --token-file $LAB/web-1.token
aiopsctl agent list                       # the id of web-1, for site.yaml
```

Let the host send for an hour before the first check: a rule of a host looks back as far as six. Those of a workload look
back ten minutes at most, so a cluster alone needs no such wait.

Then make one try of `checkout-bad-image` and read the first message of its transcript. It has to name
`tool-kubernetes-read` and a change by `kustomize-controller`. Without the first the row is not there: put it above
the line `# The model of this reading`, since `bind.sh` writes all below that line anew. Without the second the
webhook of the controller is refused: `kubectl -n flux-system logs deployment/notification-controller`.
No check of the runner says either, and a reading of a site that lacks one is of a lesser product.

## 4. The weights

Decided before the first reading, and written into ADR-027 decision 12: two repositories of two publishers, each
with a licence of Apache-2.0 or MIT.
The files of the arms are `weights/default.txt` and `weights/second.txt`, each made by `weights.sh list` at the
commit of its arm:

```sh
cd lab/run/live && mkdir -p weights
./weights.sh list <owner>/<name> <full commit> > weights/default.txt
./weights.sh list <owner>/<name> <full commit> > weights/second.txt
```

Read the licence file of the repository at that commit, write its tag into the file in the place of `READ IT` and
the name of the file beside `licence-file`, and take the lines out that nobody needs, such as other formats.
Commit the file of each arm: it has names and hashes, and no weights. Then, on the machine that serves:

```sh
./weights.sh fetch weights/default.txt /srv/weights/default
WEIGHTS_ADDRESS=<private address> WEIGHTS_DEVICES='<the options that give the server its hardware>' \
  ./weights.sh serve weights/default.txt /srv/weights/default 8000 --enable-auto-tool-choice --tool-call-parser <of the model> --reasoning-parser <of the model>
```

The server names the model `<owner>/<name>@<commit>`. The runner refuses an arm whose server has no model of
that name, so a row cannot say what did not run.

The Qwen arm needs vLLM 0.36.0 or later; the pin of weights.sh is v0.36.0. Its repository holds code of its own,
which weights.sh refuses. Keep in its file `LICENSE`, `config.json`, `generation_config.json`,
`model.safetensors.index.json`, the 33 `model-*.safetensors`, and `tokenizer-compat/` with its `tokenizer.json`,
`tokenizer_config.json` and `chat_template.jinja`; take out the `*.py` and the tokenizer and processor files of
the root. Then serve it:

```sh
WEIGHTS_ADDRESS=<private address> WEIGHTS_DEVICES='<the options that give the server its hardware>' \
  ./weights.sh serve weights/default.txt /srv/weights/default 8000 \
  --tokenizer /weights/tokenizer-compat --tokenizer-mode hf --language-model-only --max-model-len 131072 \
  --enable-auto-tool-choice --tool-call-parser qwen4 --reasoning-parser qwen4
```

This is the publisher's form without code, for compatibility, and its token ids can differ from those of the
publisher's own tokenizer. That the server takes it was read in its source: it has not run yet.

The Gemma arm has no licence file at its commit, so write `licence: Apache-2.0` and `licence-file: README.md` in
its file, by the owner's exception in ADR-027 decision 12, which holds for that commit alone. Serve it with
`--enable-auto-tool-choice --tool-call-parser gemma4 --reasoning-parser gemma4 --max-model-len 131072`.

## 5. The settings and the check

```sh
cp lab/run/live/example.yaml lab/run/live/site.yaml      # and fill it in
cd lab/run/live
go run . check site.yaml                                 # the check before a reading (decision 4)
go run . try site.yaml default checkout-bad-image        # one case, once; the record is on standard output
```

A check that finds a forbidden word says where. The lines of the first boot of the host name the account, and
`machine.sh create` removes them; anything else is a leak to be closed, and never a word to be allowed.

Run each case by itself once before the first reading. A record with `"void": "fault: ..."` says that the fault did
not take hold, and one with no alert of the rule in `lab/eval/truth` that a window or a rule is wrong. A case that
is changed makes another case set, so change them all before the first reading.

## 6. The reading

```sh
aiopsctl eval lab/run/live /srv/shop/readings/2027-01
```

`2027-01` is the name of the reading. The directory has afterwards:

| File | What |
|---|---|
| `records.jsonl` | One record for each case-run, with its transcript, as the runner wrote it, void ones too |
| `results.jsonl` | One row for each record, with the case set, the grader, the product, the harness, and of the weights the repository, the revision, the licence tag and the quantisation |
| `reading.md` | The smoke baseline |
| `accepted.md` | Leg E, condition by condition: every run ended inside its caps, the case of leg A is right in 3 of 3 on the arm `default`, and both arms are recorded |

The command ends with 1 where leg E does not accept the reading. `aiopsctl eval lab/run/live <directory> --again`
grades the kept records again. There is no floor of accuracy: that is the owner's to set after the first
reading, and nothing here suggests one.

**It broke off.** What was written stays. Put the path of its `records.jsonl` into `keep` of `site.yaml` and
start a new directory: the records are passed on, the estate is healed, and the rest is run.

**Four estates.** Give each machine its `part`, `{n: 1, of: 4}` and so on, and the same name of the reading. Each
of the four ends with an error of the table, since a quarter is no reading. Then join them:

```sh
mkdir joined && cat <machine>/2027-01/records.jsonl ... > joined/records.jsonl
go run ./lab/eval/cmd/grade run lab < joined/records.jsonl > joined/results.jsonl
go run ./lab/eval/cmd/grade table lab < joined/results.jsonl > joined/reading.md
go run ./lab/eval/cmd/grade accept lab < joined/results.jsonl > joined/accepted.md
```

**On a schedule.** `main` is read by the same command from a timer of the machine, at the image of that commit.

## 7. What goes into the repository

`reading.md` and `accepted.md`, and the rows of `results.jsonl`, for the release notes: both models by name, and
what passed on each. The grader does not know an exception of ADR-027 decision 12, so write it below the table of
`reading.md` by hand. The records hold what the estate of the lab said and stay with the maintainer. No sentence
compares two readings that are closer than roughly 20 points.

## 8. Taking it away

```sh
lab/host/machine.sh remove --state $HOST
lab/estate/down.sh $ESTATE
lab/estate/egress.sh allow
```

## 9. The short way

`lab/run/live/short.sh` makes sections 2, 3 and 5 for a user in one directory, runs the six cases with the tag `short`
by `live try`, and writes the file to share (ADR-070 decisions 1 to 5). It has run on no machine yet.

| | In this page | By `short.sh` |
|---|---|---|
| The people | Your issuer | `lab/estate/people`, an issuer of the site alone, with one person, `admin`. The site is told to trust its certificate |
| The estate | The cluster and the host | The cluster alone, so no KVM. It reaches the gateway by its name on the network of the site, and no port is open to other machines |
| The model | Two sets of weights at a full commit, on vLLM | One of any server, `unpinned: true`: the runner does not ask what the server has loaded |
| The way out of the site | Closed for the second arm | Open |
| The rounds | Three, of 24 cases, in one go | One to three, of six cases. What is void, had no alert or says nothing of the model is made again by the same command |
| The result | `reading.md` and `accepted.md` | One file for the leaderboard. `eval.Table`, `live run` and leg E refuse such an arm |

`down` leaves the images in Docker, and what `up` built and fetched as root in the caches of Go below `/root`.
