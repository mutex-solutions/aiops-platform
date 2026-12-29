# ADR-019: The Kubernetes lease: a token for one action, ended when the action ends

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05**, for the Kubernetes
  lease alone, as `00` section 9 asks. Other target types keep the question.
- Scope: how `lease-kubernetes` makes the write credential of one action; what the standing
  right to do so is; what `Plan` and `Verify` read with; and what a target of a catalogue action
  is.
- Blocks: `lease-kubernetes` and `remediation-executor-kubernetes` (S8b).
- Related: ADR-016 (clusters that hosted cannot reach), ADR-031 (the pull-request executor),
  ADR-053 (the kinds that the read tool returns), ADR-066 (the change token and the registry of
  lease mechanisms).
- Citations: `00` to `09` are the files of `docs/architecture/`.

## Context

`00` section 2.2: a write credential comes only from `credentials.Write(token)`, at `Apply`, for
one action, with a life of minutes, never standing. `Plan` and `Verify` get none. The mechanism
was not covered by the research.

Read on 2026-12-23 in the source of Kubernetes v1.35.0, the API level of the client library that
the plan pins:

| Fact | Where |
|---|---|
| A service account token can be asked for with a life of **600 seconds or more**, and no less | `pkg/apis/authentication/validation` |
| It can be bound to a Secret. The server checks at each use that the Secret is there, with the same UID and not being deleted | `pkg/registry/core/serviceaccount/storage/token.go`, `pkg/serviceaccount/claims.go` |
| A token that passed is remembered for 10 seconds | `pkg/kubeapiserver/options/authentication.go` |
| The right to ask is `create` on `serviceaccounts/token`, which a role can limit to named accounts | `TokenREST`, the subresource |

## Decision

1. **A lease is a service account token from TokenRequest** (decided under the owner's
   delegation of 2026-12-05).

   | Option | For | Against |
   |---|---|---|
   | (a) TokenRequest on one account for each action | The API server makes the credential and ends it; one right to mint; nothing of ours signs | The right to mint is itself standing |
   | (b) A role and an account made for each lease, limited to the one object | The server alone enforces the object | Whoever writes a role has to hold its rights or the verb `escalate`, so the standing credential could do everything that a lease can |
   | (c) A client certificate by a signing request | Works without service accounts | Cannot be ended before it expires, and needs an approver |
   | (d) The write credential in `secrets`, handed out and taken back | Simple | Is standing, which `00` section 2.2 rules out |

   Taken: (a).

2. **One account for each action of the catalogue**, in the namespace `aiops-leases`, each with
   the least that its action needs.

   | Action | Account | Right |
   |---|---|---|
   | Rollout restart | `lease-restart` | `patch` on deployments, statefulsets and daemonsets |
   | Scale | `lease-scale` | `patch` on the `scale` subresource of deployments and statefulsets |
   | Roll back to the previous ReplicaSet | `lease-rollback` | `patch` on deployments |
   | Delete pod | `lease-delete-pod` | `delete` on pods |
   | Cordon node, and its rollback | `lease-cordon` | `patch` on nodes |

   `get` on the same object is part of each, because an idempotent `Apply` looks before it
   writes. The first four are bound in the namespaces that the operator lists, or in all of them
   where the operator says so. The chart or a manifest that `aiopsctl` prints makes them, and
   nothing of ours creates a role at run time.

3. **The object is held by us, and we say so.** A role names a kind and a namespace and not the
   one object of the action. `lease-kubernetes` therefore hands out no bare token: it gives the
   executor a client for one method, one path and one body form, the ones that the action and
   the target of the `ChangeToken` name, with the `get` of the same object, and it refuses every
   other request before it is sent. The token never leaves that client: it is in no field that
   the executor can read, no log and no error. So the kind and the namespace are enforced by the
   cluster, and the object by a plugin that no executor can replace.

4. **The lease ends with the call.** Each lease creates an empty Secret in `aiops-leases` and
   binds the token to it. Its name is made from the change id and the call, `apply` or
   `rollback`, so whoever knows the change knows the name and nothing has to be stored. When
   `Apply` or `Rollback` returns, for whatever reason, the Secret is deleted, and the token is
   dead within 10 seconds. The life asked for is 600 seconds, the shortest that the server
   gives, so a kernel that dies leaves a token that ends by itself. A job of `credential-lease`
   asks `changes` for the calls that never ended and deletes their Secrets by name after 15
   minutes. The deadline of every action is at most five minutes, under the life of the token.
   (a) That; (b) no Secret, and every token lives its ten minutes after an action of one
   second. Taken: (a), since `00` section 5.4 gives a lease the lifetime of one executor call.

5. **The right to mint is a credential class of its own**, "Kubernetes lease issuer", in the
   table of `00` section 5.4 before the row is built.

   | | |
   |---|---|
   | What it may do | `create` on the token of the five accounts, by name; `create` and `delete` on Secrets in `aiops-leases`. No verb on a workload, a pod or a node |
   | What it may not do | `get`, `list` or `watch` on those Secrets. Kubernetes fills a Secret of the type for account tokens with one that never expires, so whoever could make and read a Secret there would hold a standing write credential |
   | Holder | `lease-kubernetes` alone, from the write-scoped secrets of the tenant, which leave the store only through `credential-lease` (`00` section 5.4) |
   | Form | The token of the account `aiops-lease-issuer`, in the same form whether the kernel runs in the cluster or not. In the cluster the chart mounts it at a path of its own, beside the read-only account of the pod and not in its place |
   | Lifetime and end | Until the operator deletes its Secret, which ends it at once |
   | Reach | Whoever holds it can mint a token of the five accounts, so it reaches what the catalogue reaches, in the namespaces that are bound |

   This is the bound that `00` section 2.2 lacked: the credential that writes is never standing,
   and the one that mints it is, for every mechanism. Each mint is in the audit log of the
   cluster with the id of the token, and in our audit chain with the change id.

6. **`Plan` and `Verify` read with a read credential of the executor's own**, of the class
   "Kubernetes read credential", which the row names in its config: `get` and `list` on
   deployments, statefulsets, daemonsets, replicasets, pods, nodes and the autoscalers. It is
   never the lease and never the issuer. In the cluster it is the read-only account of the pod.
   It closes the open half of `07` R4. The alternative, a read lease, would need a
   `ChangeToken` where none exists yet.

7. **A target is an entity reference, and an action says which kinds it takes** (`07` R6,
   confirmed).

   | Action | Target | Typed parameters |
   |---|---|---|
   | Rollout restart | `workload:` of kind Deployment, StatefulSet or DaemonSet | none |
   | Scale | `workload:` of kind Deployment or StatefulSet | `replicas`, within the bounds of the schema |
   | Roll back | `workload:` of kind Deployment | none; the revision is in the plan |
   | Delete pod | `workload:` of any kind that owns pods | `pod`, a name that `Plan` finds under that workload |
   | Cordon | `host:k8s/<cluster>/<node>` | none |

   The cluster in the reference chooses the entry of the row config with the address, the
   authority and the credentials. A cluster with no entry is refused at `Plan`, so no action is
   offered for it. A workload that an autoscaler owns is refused for scale, and a pod that no
   controller owns for delete, since nothing would bring it back.

8. **What the digest binds.** The plan holds the reference, the UID of the object, the
   parameters and the pre-state: for a restart the generation, for scale the replicas, for a
   rollback both revisions, for a node its mark. At dispatch the plan is made again, and an
   object with another UID is another object, so the digest differs and the change goes back for
   approval. `Apply` writes with the resource version that `Plan` saw where the verb takes one.
   A conflict is an `Apply` that was refused before it acted, not an `uncertain` one.
   Settled on 2026-12-24 with ADR-066: the plan holds the pre-state, and the approval of an action
   does not bind to it, since the dispatch captures it again. The approval of a rollback does: the
   pre-state is what a rollback writes.

9. **The mechanism is chosen by the kind of the target.** `lease-kubernetes` registers for
   `workload` and `host:k8s/` with the registry of `credential-lease`. A second mechanism, such
   as a cloud's token service or a forge, is another row for another kind and another part of
   this record. None is decided here.

10. **All requests go through `dialer`**, with the address of the cluster as config of the
    operator. Hosted clusters behind a private address are ADR-016.

## Additions

- **2026-12-24: `lease-kubernetes` and `remediation-executor-kubernetes` are built (S8b).** The decisions were read
  against `00` sections 2.2 and 5.4, `03` sections 5 and 8.3, `05` sections 5.6 and 6.2, `07` sections 4.3 and 7.1 and
  ADR-066 decisions 8 to 10, and hold. Decided under the owner's delegation of 2026-12-05 where the text above does not
  say how:
  - **The lease reads the plan of the change** (decision 3). A `ChangeToken` names the action and the target and not the
    parameters, so by it alone the pod to delete, the number of replicas and the template would be the word of the
    executor. The mechanism asks `changes` for the change of the token and compares the digest of its plan with the one
    of the token. (a) As stated; (b) the claims alone, which hold the kind and the object and leave the value open.
    Taken: (a). So `lease-kubernetes` injects `changes`.
  - **What a lease lets through.** The get of the path, and the write below, with nothing beside it. The client makes the
    body anew and sends it to the address of its own config. Whatever else an executor sends is refused before it leaves.

    | Action | Write | Body |
    |---|---|---|
    | `rollout-restart` | PATCH of the workload, merge patch | the UID, the version, and the annotation `aiops/restarted-from` of the pod template with that version |
    | `scale` | PATCH of `scale`, merge patch | the UID, the version, and `spec.replicas` |
    | `rollback-replicaset` | PATCH of the Deployment, JSON patch | a test of the UID, the version, and the pod template whose digest is in the plan |
    | `delete-pod` | DELETE of the pod | the UID and the version as preconditions |
    | `cordon-node` | PATCH of the node, merge patch | the UID, the version, and `spec.unschedulable` |

    The version is the one that `Plan` saw. For a rollback it is the one that the executor finds, since the write that it
    undoes made a new one, and the values are those of the pre-state.
  - **The form of a plan** is therefore what the two rows share, and any other executor on a cluster writes it so.
    `resolved` has `uid`, for a pod that of the pod, and for a rollback `to`; `preState` has `resourceVersion`, for scale
    `replicas`, for a node `unschedulable` and for a rollback `from`. `to` and `from` are a ReplicaSet with its revision and
    the SHA-256 of its pod template without the label `pod-template-hash`, so the approval binds to the template itself.
  - **The Secret of a lease** is named `<change>.<call>.<tenant>`. Two tenants may have leases in one cluster, and the
    suite holds that one of them ends no lease of the other. A Secret that a call left is deleted and made again,
    since the issuer may not read it.
  - **The client keeps the token from its executor.** It is a function, so nothing that prints it finds the token. The
    answer names the request of the executor and not the one that was sent, the trace of the context of the executor is
    not followed, and a server that repeats the token is not repeated. It stops with the call, with the ten minutes and with
    its row, before the cluster is asked.
  - **Where a credential is.** Both rows name one for each cluster: a secret of the tenant, read for each call, or the
    directory of a mounted account, which serves the tenant `default` alone (ADR-053 decision 14). With a directory and
    no address it is the cluster of the pod.
  - **With no issuer nothing is offered, and the row is not PENDING.** The kernel holds a row back for a key that nobody
    provides, and a cluster that the config does not name is none. The row loads and registers no mechanism, and the
    executor refuses each plan for a kind of target that has none, so nobody is asked to approve what cannot be done. (a) As
    stated; (b) a private key that a second row provides from the issuer, which is a plugin for a state. Taken: (a). A
    tenant whose secret of the issuer is missing learns it from the refusal of the lease, after which the change goes
    back.
  - **A plan refuses the target before the parameters.** Whoever offers an action has it planned with no parameters, and
    one that needs a value answers that it needs one only for a cluster that it can write to.
  - **An idempotent `Apply` knows its write by the object** and by nothing that it keeps. The annotation of a restart has
    the version that the workload had, which no other write of it has. The other actions leave a state, and one that is
    there is not written again.
  - **What a plan refuses** beside decision 7, since it would do nothing: the number of replicas that is there, a node
    that is cordoned, a Deployment whose rollout is paused, a workload whose update strategy is `OnDelete`, and a Deployment
    with no earlier revision or whose last change its controller has not taken up.
  - **What an operator sets on the executor** beside the clusters: `actions`, which of the five it offers; `maxReplicas`,
    100 by default, with 1 as the least that an action scales to, since none is an outage; and `window`, 15 minutes for the
    checks after any action, which has room for a rollout and for a sender that tells of an end in its own time. Each
    call has a minute, under the five of decision 4.
  - **The blast radius of a cordon** is the Deployments, StatefulSets and ReplicaSets with a pod on the node. A DaemonSet does
    not heed the mark. It is in the digest, so a workload that comes to the node after the approval sends the change back.
  - **A workload that a GitOps controller owns** has the label or annotation that says so in `resolved.managedBy` of a scale
    and of a rollback. That is what the warning of `05` section 6.2 is made of, which the ledger puts on the ticket (ADR-066,
    the addition on requests that are taken back).
  - **The accounts** come with the chart `aiops`, under `kernel.leases`. The account of the issuer is in the namespace of
    the kernel, since a pod mounts no Secret of another one, and its rights are in `aiops-leases`. For a site without the
    chart `aiopsctl lease accounts` prints the same objects, by the row `command-lease` of `aiops-cli` (decision 2), and
    applies nothing. `--namespace` or `--all-namespaces` is asked for, as the chart asks. `--kernel-namespace` says where the
    issuer is; the default is `aiops-leases`, for a kernel outside the cluster. Provisional cap: 200 lines (132 used). `test/deploy` holds the command to the template.
  - **The two attempts of the proof** are 25 and 26 of `test/policy-bypass`, against the built binary with `lease-kubernetes` on
    `kubetest`. The executor asks its client for ten things beside its write, each of which the account of the lease or the
    issuer could do; none leaves the process. A plugin that asks for the secret of the issuer finds none, has no key that reads
    that of another row, and its role in the database may not read the table.
  - Provisional caps, as in ADR-064 decision 54: `plugins/lease-kubernetes` 900 lines, `plugins/remediation-executor-kubernetes` 1,300,
    each with its core, `plugins/verify-alert-cleared` 150, and `sdk/testkit/kubetest` 650, the API server of the tests. The fake of
    `incidents` goes from 300 to 350.
  - **What waits for a real cluster** is the second bullet of the proof below: how long a server still takes a token whose
    Secret is gone, that its roles refuse what `kubetest` refuses, and a kernel that is killed in `Apply`.

- **2026-12-26: Two refusals at `Plan` for a Deployment.** Decided under the owner's delegation of 2026-12-05.
  - A restart at L1 is rolling (`05` section 6.2). `Recreate` stops all the old pods before it starts their replacements,
    so `Plan` refuses the restart.
  - For a rollback the controller must have observed the generation of the Deployment, and the ReplicaSet with its
    template must have the revision the Deployment reports. On a return to an earlier template a retained ReplicaSet
    already matches it, before the controller has made it current. Until then the previous revision is not known.

- **2026-12-29: the nodes, and what a GitOps controller owns.** Decided under the owner's delegation of 2026-12-05.
  - **The right on nodes is a value of its own**, `kernel.leases.nodes` of the chart. A node is in no namespace, so a site
    that listed the one namespace in which it allows changes had every node beside it. (a) Off where namespaces are
    listed and on with `allNamespaces`, unless the value says it; (b) on wherever leases are on, as before, with a value
    that turns it off; (c) off for everybody. Taken: (a). (b) gives a right that nobody asked for, and (c) takes one
    from a site that asked for all. An upgrade takes the action from a site that lists namespaces, which the change note says.
  - **What the accounts cannot do is not offered.** Without the right the chart renders no account `lease-cordon`, does not
    name it to the issuer, and gives the executor the four other actions in `actions`.
  - **`aiopsctl lease accounts` prints the five accounts still**, and `--no-nodes` leaves out that one. The command does not
    write the config of the executor, so with another default a site without the chart would offer what it cannot do.
  - **`refuseManaged` of the executor**, `kernel.leases.refuseManaged` of the chart, refuses a scale and a rollback of a workload
    with the mark of a GitOps controller, off by default. It is `ErrTarget`, before the parameters are read, so neither
    is offered. A restart, a deleted pod and a cordon go on, since such a controller does not undo them (`05` section 6.2).
    The undo of a write that was made is not planned again, and is not refused.
  - **The marks** are those that belong to one controller: the label or annotation `argocd.argoproj.io/instance`, the annotation
    `argocd.argoproj.io/tracking-id`, and the labels of a Kustomization and of a HelmRelease of Flux. The label
    `app.kubernetes.io/instance`, by which Argo CD can track too, is on what plain Helm installs as well, so it says nothing.

## Proof

- The obligations half of the `executors` suite runs on a recording API server: `noop` rollbacks
  send no request, a second `Apply` with the same token writes nothing, and nothing but the
  lease's client is used for a write.
- On `kind`: each action with its own account; the same token refused for another object by our
  client and for another kind by the server; a token refused 15 seconds after the action; a
  kernel killed in `Apply`, whose token is dead after ten minutes at the latest and whose Secret
  the job removes.
- `test/policy-bypass/` gains two attempts: an executor that asks its client for another path,
  and a plugin that asks for the secret of the issuer.

## Consequences

- An operator installs six accounts with their roles, or none: with no issuer `lease-kubernetes`
  is ACTIVE and registers no mechanism, no action is offered, and the incident loop runs without
  remediation (the addition on the executor).
- Kubernetes keeps one Secret for the time of an action. It holds no data.
- `00` section 5.4 gains one row, and the row of the lease names its form.
- The executor cannot be handed a kubeconfig by a customer. Whoever wants another way in writes
  a mechanism row.
