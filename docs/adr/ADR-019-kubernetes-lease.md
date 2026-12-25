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
  is PENDING, no action is offered, and the incident loop runs without remediation.
- Kubernetes keeps one Secret for the time of an action. It holds no data.
- `00` section 5.4 gains one row, and the row of the lease names its form.
- The executor cannot be handed a kubeconfig by a customer. Whoever wants another way in writes
  a mechanism row.
