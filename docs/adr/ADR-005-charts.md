# ADR-005: The cluster agent: one client, OAuth2 on every destination, and who owns the values

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.** It is written from
  the templates of the pinned chart; `kind` runs them in the lane that builds the chart, and the
  exit of S8b sees a cluster report. "What the chart run confirms" lists the points.
- Scope: the question of `00` section 9: whether the destinations of the cluster collection
  chart carry the OAuth2 block of an agent with a secret file, and a `remotecfg` block; if not,
  a layer of rendered values or a token for each cluster. With it: who writes the Secret, how it
  rotates, and which part of the configuration belongs to whom.
- Blocks: the chart `aiops-agent` and the profile `agent-k8s` (S8b).
- Related: ADR-001 (the secret and its rotation), ADR-025 (labels), ADR-026 (what the rules
  read), ADR-068 (the features document and the gateway), ADR-021 (the receiver that the server
  chart asks for).
- Citations: `00` to `09` are the files of `docs/architecture/`.

## Context

The chart `aiops-agent` packages k8s-monitoring 4.6.0 unmodified as a sub-chart (`08` section
5.1 L6). Its templates, values and nested charts were read on 2026-12-23 at the tag
`k8s-monitoring-4.6.0`. Nothing was rendered or installed.

| Question | What the source says |
|---|---|
| OAuth2 on the destinations | Yes, on all four types that we use (`prometheus`, `loki`, `otlp`, `pyroscope`). Each renders the `oauth2` block of the agent with `client_secret_file`, `scopes` and `token_url` |
| `client_id` from outside the values | Yes: `clientIdFrom` takes an expression of the agent, such as the read of an environment variable. The URL of a destination and the name of the cluster have such a field too. **The token URL has none**: it is written as a quoted string |
| A `remotecfg` block with OAuth2 | **No.** `remoteConfig` renders `basic_auth` or nothing |
| A file in the pod | `alloy.mounts.extra` and `controller.volumes.extra` of a collector |
| The version of the agent | 1.21.3, the pin of the register |
| What starts the collectors | A nested operator, on by default, which creates them from custom resources. Two hooks run a `kubectl` image, after an install and before a delete |
| Node metrics | From node-exporter, or with `linuxHosts.source: alloy` from the same exporter component that our host template runs |

Helm gives a sub-chart the values that stand under its name, and a template of the parent cannot
compute them. So a parent chart that takes the `features` document cannot turn it into values of
its sub-chart while it is rendered.

## Decision

1. **Every destination carries the OAuth2 block, with a secret file.** The values name four
   destinations, one for each signal, with the token endpoint of the site, one scope each and
   `clientSecretFile: /etc/aiops-agent/client/client_secret`. The Secret of the enrolment is
   mounted as a directory, never with `subPath`, because the kubelet does not renew a `subPath`
   mount. The client id comes from the same Secret through an environment variable.

2. **One client serves the cluster** (decided under the owner's delegation of 2026-12-05).

   | Option | For | Against |
   |---|---|---|
   | (a) One client for each cluster | One enrolment, one row to revoke, one Secret; the text of `00` section 5.4 and `04` section 2.2 | A leaked Secret speaks for the whole cluster |
   | (b) One client for each pod | Reaches one pod | A pod that enrols needs the bootstrap token, so a standing credential with a wider reach sits in every pod, and a rollout makes hundreds of agents |
   | (c) A static bearer token for each cluster | Needs no token endpoint | Lives until somebody rotates it, against the 15 minutes of ADR-002 |

   Taken: (a). The budget of the token endpoint and the cache of the gateway count the pods, as
   `04` section 2.2 has it: the enrol Job sends the number of collector pods that the values ask
   for, and `fleet-sweeper` corrects it from the series.

3. **The enrol Job writes the Secret, and Helm does not own it.** The Job is a hook before an
   install and before an upgrade.

   | It finds | It does |
   |---|---|
   | No Secret | Enrols with the bootstrap token and writes the Secret |
   | A Secret whose client gets a token | Nothing, and spends no use of the token |
   | A Secret and a new value of `enrol.rotation`, a string that the operator changes | Enrols again **with the client**, writes the new secret, and leaves the old one to retire (ADR-001 decision 5) |
   | A Secret whose client is refused | Fails with the text that the agent was revoked. It enrols again only with `enrol.replace: true` and a bootstrap token |

   Its service account may `create` Secrets in the namespace of the release and `get` and
   `update` the one with the fixed name. The bootstrap token comes from a Secret that the
   operator names, or from a value for a trial. `helm uninstall` leaves the Secret, so an
   install that follows keeps the agent id, and the notes of the chart say how to remove it.

   Not taken: a Secret in the templates, which would put the client secret into the values and
   into the history that Helm stores in the cluster; and an operator of ours that enrols, one
   more process with a watch.

4. **A rotation rolls nothing out.** ADR-001 decision 3 read that the agent opens the file again
   for each token. The kubelet carries the new content into the pods within its sync period, one
   to two minutes, and the old secret stays valid until nothing used it for two TTLs. So no
   annotation with a checksum of the Secret is set, which would restart every collector for
   nothing.

5. **The values are rendered, and the features document is their source** (decided under the
   owner's delegation of 2026-12-05). `aiopsctl agent render` with the profile `agent-k8s`
   writes one values file from the features document and the site: the destinations, the
   collectors, the features and the raw blocks.

   | Option | Result |
   |---|---|
   | (a) A layer of rendered values | One document drives hosts and clusters; the chart is installed by plain Helm, and a GitOps controller applies the file like any other |
   | (b) Values of the sub-chart by hand | The operator edits about a hundred lines that must fit our gateway and our rules |
   | (c) Templates of ours that write the resources of the operator | Re-implements the chart, which `00` section 2.1 row 11 forbids |
   | (d) A post-renderer | Every GitOps controller has to be taught to run it |

   Taken: (a). The chart keeps what `04` section 2.4 asks: its values have the block
   `features`, checked by a schema that comes from the JSON Schema of the generator. The
   rendered file also holds the digest of the document that it was made from. **A template of the
   chart computes the digest of `features` again and fails when they differ**, with the command
   to run. So an edit of `features` that did not pass through the generator stops the install and
   is never ignored. The archive of the release holds the rendering of the default document, so
   a first install needs the addresses, the cluster name and the token alone:

   ```
   aiopsctl agent render --profile agent-k8s --edge-url https://… --cluster prod-east > values.yaml
   helm install aiops-agent oci://…/aiops-agent -f values.yaml --set enrol.tokenSecret=…
   ```

6. **Who owns what.**

   | Part | Owner |
   |---|---|
   | The features document and the cluster name | The customer |
   | The block `k8s-monitoring` of the values | The generator. A test renders every point of the feature space of clusters and compares it with a golden file |
   | Sizes, tolerations, node selectors, registries and pull secrets | The customer, in a second values file. The render never writes them |
   | The templates of the sub-chart | Upstream. A bump runs on `kind` |
   | The Secret of the client | The enrol Job |

7. **No `remotecfg` on a cluster in 0.1.0.** The chart cannot render one with OAuth2, and basic
   authentication would need a password that never changes. The agent could carry a block of ours
   in `extraConfig`, beside a configuration that the chart also writes, and then two sources
   would own one collector. The trigger of `00` section 7.3 stays, and gains its condition: the
   chart accepts OAuth2 on `remoteConfig`, or a customer has to change clusters without Helm.
   The inventory of a cluster therefore comes from its series, as `04` section 3.5 has it.

8. **How a feature maps.**

   | Feature | On a cluster |
   |---|---|
   | `hostMetrics` | `hostMetrics` with `linuxHosts.source: alloy` and the integration allow-list, in a DaemonSet. The other source brings one more image, and the default list drops the clock series that a rule of ADR-026 reads |
   | `hostLogs` | `nodeLogs` for the journal and `podLogsViaLoki` for the containers. The change-evidence stages of the template go into the processing blocks of `nodeLogs`, which with `journal: false` ships their evidence alone (`04` A11) |
   | `otlpReceiver` | `applicationObservability` on the receiver DaemonSet |
   | `ebpfTraces` | Our own block in `extraConfig` of the privileged collector, not the feature `autoInstrumentation`, which starts a second DaemonSet (`04` section 2.4) |
   | `ebpfProfiles` | `profiling` with the eBPF source alone |
   | Always on | `clusterMetrics` with a kube-state-metrics that the chart deploys, unless the site names its own, and the self-monitoring of the collectors |

   A chart knows no fact of a node, and the tier of `00` section 2.1 row 10 is one of a host. So
   the render takes one tier for the cluster, `--tier`, and without it renders tier C, with no
   eBPF component (decided under the owner's delegation of 2026-12-05). Asking the nodes from
   the enrol Job gives the kernel release and not whether it has BTF, and a guess that is wrong
   leaves a privileged pod that restarts for ever. The command says which features the tier
   leaves out.

   No pipeline of a cluster gets `fleet_collector_id` (`04` A12). The cluster label is the value
   `cluster.name`, which the chart writes under `cluster` and `k8s.cluster.name`.

9. **What the archive brings with it.** The nested charts, of which none holds a licence file:
   the operator 0.9.4 with its two charts of resource definitions, kube-state-metrics 8.8.0,
   node-exporter 4.60.1, the Windows exporter 0.13.1, OpenCost 2.5.33, Kepler 0.6.1, the manifest
   tail 0.1.6, the injection controller 0.3.0, and the eBPF chart 1.16.17 twice. Each gets the
   Apache-2.0 text and a source line, and a register entry in `contains` (`08` L6), disabled ones
   included. The images that our values start are pinned by digest: the agent, the operator, the
   reloader, kube-state-metrics and the `kubectl` image of the two hooks. The values have a
   field for each. The mirror script reads the same list from the register.

10. **The Jobs run `aiopsctl`, in an image of its own** (decided under the owner's delegation of
    2026-12-05). The enrol Job, and the findings push of ADR-018, need a program of ours in the
    cluster, and the image `aiops` holds the server alone. (a) An image `aiopsctl`, with that
    binary, its notices and its SBOM and no base layer, written by the same builder; (b)
    `aiopsctl` inside `aiops`, which gives the server a tool that signs and installs; (c) the
    builder image, which has it and a Go toolchain; (d) shell in an upstream image. Taken: (a).
    `08` section 2.2 lists it with the artifacts of the release.

11. **The server chart `aiops` follows `08` section 4.1**, and two records add to it: it refuses
    to render without a platform-health receiver or the word that none is wanted (ADR-021), and
    the margin between a published key and its use is measured with ConfigMaps (ADR-068 decision
    12). The flags of the two stores that it renders with templates of our own are read at the
    pins by the lane that writes them.

## As built, 2026-12-24

Each is decided under the owner's delegation of 2026-12-05. Both charts were linted and rendered with
the pinned Helm 4.3.3, and none was installed until 2026-12-25 (decision 19).

12. **What the generator settled.**

    | Point | Taken | Instead of |
    |---|---|---|
    | The address of a destination | `urlFrom`, from the Secret of the enrolment, so the token address is the one that stands in the values as text, once for each destination | The address as text in every place, which an install with Helm alone would have to repeat five times |
    | The series of the collectors | Each collector ships its own series with `fleet_collector_id`, `namespace` and `pod`. `fleet-sweeper` counts the pods of a cluster by them (ADR-068 decision 37). No telemetry of a node or of a workload has the id, which is what `04` A12 bars; "no pipeline" in decision 8 reads so | The integration of the packaged chart, whose series have no id, so that the number of the enrolment would stand for ever |
    | The rights of the collectors | The preset `linux-host-monitor` of the packaged chart runs a privileged container. The node collector mounts the same three paths read-only and has no capability, and the eBPF collector has the list of `02` section 4.4 | The presets as they are |
    | The network of the node collector | It is on the network of the node, or its network counters would be those of its pod, and it listens on 12346, since an agent on the host has 12345 | The pod network |
    | `hostLogs.files` | Left out, and the command says so: the agent of a cluster reads the journal and the output of the containers | A refusal, by which one document could not serve hosts and clusters |
    | Which features the tier has | `operations` answers, for each key, the block that holds and whether the configuration has it, from the composer itself | The table of tiers a second time |
    | An authority of the site | `--ca <file>` writes it into the values, and the chart gives it to the collectors and the Job | A Secret that the operator makes, with four paths to set |

13. **The enrol Job runs `aiopsctl agent cluster enrol`**, of a new row `command-cluster` in the bundle
    `aiops-stack-cli`, whose home a ConfigMap of the Job brings. It is no part of `command-fleet`,
    which calls the management API as an operator; this one calls the two routes of an agent and the
    API server of its cluster. The image `aiopsctl` holds no public authorities of certificates
    (ADR-044 decision 17), so both Jobs copy those of the image of the agent into a volume of their
    own. The Job counts the pods by the nodes that Helm sees at an install, and `enrol.pods` states the
    number where a render sees none.

14. **The release of the server chart goes into the namespace of the backends**, and
    `controlNamespace` holds the kernel, the gateway and the dashboards. The packaged chart of the
    traces store follows its release and has no field for another namespace, and `02` section 4.3 has
    the four backends in one of their own.

    | Option | Result |
    |---|---|
    | (a) The release in the namespace of the backends | Both sentences hold, and the network policy of the backends closes the whole namespace |
    | (b) A template of ours for the traces store | `08` section 4.1 names its chart among the packaged ones |
    | (c) One namespace with a policy for each pod | `02` section 4.3 and `00` section 5.7 speak of the namespace |

    Taken: (a). The chart refuses the other arrangement. In the pods of the three packaged charts the
    container has the name that its chart gives it, which an unmodified chart does not let us change;
    every workload, Service, value and container of ours has the name of its role.

15. **The files of the gateway are in a ConfigMap** that Helm makes and never fills. `gateway-renderer`
    writes the three files at once over the resource version that it read, with a role that names this
    object alone. The proxy reads its certificate from a source that it watches, the alternative that
    ADR-068 decision 19 left to this chart, so a controller may renew it; a case on the pinned proxy
    changes both as the kubelet changes a volume. A replica holds one connection for each 128 KiB of
    its memory limit, unless the values say another number (ADR-068 decision 17).

16. **The alert router has the page path in its own file**, the fallback configuration of the metrics
    store, so it stands before any tenant has a configuration and with no kernel. A Job among the
    backends hands the rule files to the ruler of `default`. The group `platform-page-path` joins
    them when the kernel has its token for `metrics:write`, which a running site issues; before that
    it would fire at every install, and the notes say that nobody watches yet. The configuration that
    the saga of a tenant writes later has to keep the route (`06` section 8.3), with
    `platformHealth.receiver` as its source.

17. **`secrets.sh` makes the Secrets of a site**, as `prepare.sh` does for the compose file: a chart
    that generates them would make new ones at each render of a GitOps controller. The certificate of
    the kernel towards the gateway lives ten years, since the kernel reads it at a start alone.

18. **Who reads and writes YAML for the charts.** `command-agent` writes the values file with the YAML
    library of the register, so that a text of several lines and a quoted string are right without a
    writer of our own, and the cases of the two charts read what Helm renders, a stream of documents
    that the reader of a row's config does not take. The entry `go-yaml` gains the three directories
    under `importers`. No server row links the library for this.

19. **What the first cluster said, 2026-12-25.** The job `charts-install` of CI had never come past the
    render. `make charts-install` ran on a virtual machine of the maintainers, as the job runs it, and
    three things kept the charts from what they say. No case had seen them, since the cases rendered with
    values of their own and none started a pod:

    | Found | Repaired | Held by |
    |---|---|---|
    | The packaged chart of the dashboards reads `resources.limits` and ends the render where `resources` is null, which the job gave | The job sets the two fields below it. Its values are a file, `deploy/helm/install-check.yaml` | `TestTheChartAsTheClusterGetsIt` renders that file |
    | The kernel never started: the root of a volume belongs to root, whatever `fsGroup` says, and the server takes a home of its own user alone (ADR-047 decision 14) | The home is `/var/lib/aiops/home`, a directory below the volume, which the server makes. (b) An init container that gives the root of the volume to the user needs root and a capability; (c) a server that takes a home of root weakens the rule. Taken: (a) | `TestTheChartHasTheServerMakeItsHome` |
    | The dashboards never started: `secrets.sh` wrote `service-token`, which a running site issues, as a key with no value, and a cluster drops such a key | The value is an empty text, as `prepare.sh` writes an empty file | `TestTheSecretsOfASiteHaveNoValueOfNothing` |

    The run holds more than ready pods now: each row is ACTIVE, the first tenant is made, for which the
    kernel asks the four stores through the gateway, and an upgrade that starts the kernel again finds its
    home and leaves the files of the gateway as they were. After the uninstall of the agent chart it waits
    for the pods, since `helm uninstall --wait` ends while they still have their time to stop.

    Helm warns at each install that it cannot overwrite `logsStore.gateway.image`. It compares the values
    of the packaged chart of the logs store with ours one level too high, where `gateway.image` is the text
    of our own gateway. That chart gets nothing of it, and renders no gateway.

## What the chart run confirms

| Point | By |
|---|---|
| The rendered configuration of each collector passes the validation of the pinned agent | The validate job, over the feature space of clusters. **Holds, 2026-12-24**: the 29 configurations of the 33 points that differ, one of them with `journal: false` |
| A cluster on `kind` ships four signals through the gateway with one client, and shows in the inventory within two minutes | Leg A, step 1 |
| A rotation reaches every pod with no restart and no write lost | `kind`, past two TTLs |
| The labels of cluster, namespace, node and workload on the stored series, which close ADR-025 part 5 | `kind`, with the readings written into ADR-025 |
| `helm uninstall` ends with no resource left but the Secret, with the hooks of the operator | `kind`. **Holds, 2026-12-25**, for the default features of a cluster and a client that no site gave, whose collectors send nothing: `make charts-install` on a virtual machine of the maintainers, not in CI. The definition of the resource of the operator, `alloys.collectors.grafana.com`, stays too: Helm removes no such definition |

A reading that disagrees changes this record by a dated note.

## Consequences

- `aiopsctl agent render` gains the profile `agent-k8s`, and the generator an output that is
  values and not a configuration of the agent.
- An install with Helm alone, without `aiopsctl` anywhere, works for the default features with
  the archive's own values and the address of the token endpoint set four times. The notes of
  the chart print the render command instead.
- The operator of the sub-chart needs rights over its own resources in the cluster, and its
  resource definitions are cluster-wide. A cluster that already runs one sets
  `alloy-operator.deploy: false`; the chart checks for it.
- The release has one more image of ours to sign and to list, `aiopsctl`.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
