---
match:
  rule_pack: host-disk
---
# Host disk runbook

For an alert of rule pack `host-disk` on a host `host:ext/<host_id>`. Replace `HOST` with the
value of the `host_id` label of the alert. Use only the read tools that the site offers; no
command here runs on the host.

## 1. Confirm what the rule measured

Call `tool-metrics-query` with operation `range` from two hours before the alert until now:

```promql
node_filesystem_avail_bytes{instance=~"HOST(:[0-9]+)?", fstype!~"tmpfs|ramfs|overlay|nfs.*|cifs|smb.*|fuse[.].*"}
/ node_filesystem_size_bytes
and node_filesystem_readonly == 0
```

It gives one series for each filesystem, with its `device` and `mountpoint`. More than 20 are cut:
wrap the query in `bottomk(5, ...)` and ask with operation `instant`.

Name the mountpoint with the lowest ratio. Compare its last value with the threshold of the
rule: below 8 % for `host-disk-level-low`, or below 35 % and on the way to zero within 4 hours for
`host-disk-filling-fast`. If the metrics store does not serve this host, say that the rule's input
was not observed; an empty answer is not proof that the disk is full.

## 2. Find what changed or what wrote the space

Call `tool-change-lookup` with operation `incident` and no other argument to read the changes that
the ledger holds for this incident. If the host is a cluster node, `tool-kubernetes-read` may
name a workload in its events or logs, only where the site has a cluster configured.

Where the site offers `tool-logs-query`, call it with operation `values` for the label that names
a host at this site, then with operation `lines` for that host over the hour before the alert.
Filter by the mountpoint, or by the message of a full disk: `|~ "(?i)no space left"`.

`tool-runbook-fetch` with operation `match` and the labels `rule_id` and `rule_pack` of the alert
lists the runbooks that match; `read` with a name opens one.

## 3. Name the cause and the next step

Say which filesystem is worst, whether the rule fired by level or by speed, and what the
evidence supports. A large recent file or a service writing without rotation is a lead, not a
proven cause unless a tool returned it. Propose one repair for a person, such as removing an
old archive, rotating the logs of a named service, or extending the volume, and say how to
check afterwards that free space stays above the level threshold.
