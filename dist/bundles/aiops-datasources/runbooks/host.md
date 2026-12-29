# Host runbook: what changed on a host, and what to read for each host alert

For an incident on a host, `host:agent/<id>`. It holds for the default pack: the logs store that
`tool-logs-query` reads speaks LogQL, and the metrics store that `tool-metrics-query` reads speaks
PromQL. In each query replace `HOST` with the value of the label `fleet_collector_id` of the alert. It
is the same on the alert, on the series and on the lines, so nothing has to be looked up in between.
The label `host_name` is what people call the host, and may be used by two of them.

Nothing in this system has read these lines before you. A deployment tool reports the changes of a
cluster; on a host the lines below are the only record of a change.

## 1. Ask first what changed

Read from two hours before the alert started to ten minutes after it. For `host-filesystem-space`
read a day, since a disk fills long after the change. Read the oldest line first.

Everything that changed:

```logql
{evidence="change", fleet_collector_id="HOST"}
```

A busy host has hundreds of commands and unit starts from its own schedule. Then ask for one source at
a time, packages first.

Packages that came, went or changed version:

```logql
{evidence="change", source="package", fleet_collector_id="HOST"}
```

Commands with raised privileges, by whom, without those of root itself:

```logql
{evidence="change", source="privileged-command", fleet_collector_id="HOST"} | actor!="root"
```

Services that were stopped, restarted, reloaded, enabled or disabled:

```logql
{evidence="change", source="unit", fleet_collector_id="HOST"} | operation=~"stop|restart|reload|enable|disable"
```

A service that did not come up:

```logql
{evidence="change", source="unit", fleet_collector_id="HOST"} | outcome="failed"
```

One package, command or service, whatever was done to it:

```logql
{evidence="change", fleet_collector_id="HOST"} | target=~".*NAME.*"
```

| Field | Where it is | Values |
|---|---|---|
| `evidence`, `source` | Labels, so inside the braces | `change`; `package`, `privileged-command`, `unit` |
| `operation` | Metadata, behind a `\|` | `install`, `upgrade`, `downgrade`, `reinstall`, `remove`; `run`; `start`, `stop`, `restart`, `reload`, `enable`, `disable` |
| `outcome` | Metadata | `succeeded`, `failed` |
| `actor` | Metadata | The account that ran a command. Packages and units have none |
| `target` | Metadata | The package without its version, the whole command, or the unit |

If the site's own logs store keeps no metadata beside a line, `operation` and `outcome` are labels, and
the actor and the target stand in the text of the line. Search the text then, with `|= "NAME"`.

## 2. What these lines do not say

Say in the answer which of these applies. An empty result means that no evidence was found, never that
nothing changed.

- **A line is a lead and no proof.** Any account of the host can write a line that looks like one of the
  privilege tool, so a line with `source="privileged-command"` alone proves nothing. A line of a unit is
  the word of the service manager, or of a program of root where its `operation` is `enable` or
  `disable`. The logs of the packages are files that only root writes.
- **A command from a long working directory** is cut into two or more lines. The one that has the
  command says `(command continued)` and has no `outcome`. Whether the tool refused it stands in the
  line right before, among the ordinary ones, and a host that ships no ordinary lines does not have it.
- **`succeeded` of a command** says that it was allowed to run. How it ended is on no line. A refused
  one is `failed`.
- **Packages on Debian and its relatives.** The line is written before the work, so look for
  `status installed` with the same package right after it, in the ordinary lines of the log. A
  downgrade is logged as an upgrade: compare the two versions in the line.
- **Packages on Fedora, with a number in brackets in the line.** An upgrade is an `install` and, a moment
  later, a `remove` of the same package. The line has the versions.
- **A restart** is often a `stop` and a `start`. A service that its timer or its own restart rule
  started has a `start` like any other.
- **`enable` and `disable`** are there only where a service ran the control tool. Where a person did, the
  command is under `privileged-command`.
- **Not covered at all:** files that were edited by hand, containers, packages of a language, and a
  change made by a shell of root. A command `sudo -i`, `sudo su` or `sudo bash` starts such a shell,
  and what was done in it is not here.
- **Gaps.** The agent keeps lines in memory only, so an outage of the network or the agent loses some. A
  host whose feature `hostLogs` is off has none, and neither has a Windows host. A new agent brings the
  package lines of the last week and nothing else from before it came.

## 3. The ordinary lines of the host

What the host logged as an error or worse:

```logql
{fleet_collector_id="HOST"} | level=~"emerg|alert|crit|error"
```

The lines of one service:

```logql
{fleet_collector_id="HOST"} | unit="NAME.service"
```

What the kernel said. A program that calls itself the kernel has the identifier `not-the-kernel`:

```logql
{fleet_collector_id="HOST"} | identifier="kernel"
```

## 4. What to read for each alert

### `host-down`

The agent sends nothing. That is the host, its network or the agent alone, and nothing here tells which
of them. The last things that it sent do help.

The end of its lines, newest first, from half an hour before the alert:

```logql
{fleet_collector_id="HOST"} | level=~"emerg|alert|crit|error|warning"
```

When it was last seen, and whether it had been restarted before:

```promql
max_over_time(timestamp(alloy_build_info{fleet_collector_id="HOST"})[1d:1m])
```

```promql
changes(node_boot_time_seconds{fleet_collector_id="HOST"}[1d])
```

A command that stopped the agent just before the silence means that somebody did so on purpose, and the
host may be well:

```logql
{evidence="change", source="privileged-command", fleet_collector_id="HOST"} | target=~".*(stop|disable|mask|remove|purge|erase).*alloy.*"
```

The last lines of the agent itself say whether it was told to end:

```logql
{fleet_collector_id="HOST"} | unit="alloy.service"
```

The line of the service manager that says that `alloy.service` has stopped is written after the agent has
ended. It is here only once the agent is back, so its absence says nothing.

If other hosts fell silent at the same minute, look for what they share and not at this host:

```promql
count(max by (fleet_collector_id) (last_over_time(alloy_build_info{fleet_collector_id!="", collector=""}[1d])) unless max by (fleet_collector_id) (last_over_time(alloy_build_info{fleet_collector_id!="", collector=""}[5m])))
```

This alert ends a day after the host fell silent, repaired or not. That is no sign of recovery.

### `host-filesystem-space`

The annotation `worst` names the filesystem. How it filled, over a day: a step is one job or one file, a
slope is a log or a data directory.

```promql
node_filesystem_avail_bytes{fleet_collector_id="HOST", mountpoint="MOUNTPOINT"}
```

Whether it is space that ends or the number of files:

```promql
node_filesystem_files_free{fleet_collector_id="HOST", mountpoint="MOUNTPOINT"} / node_filesystem_files{fleet_collector_id="HOST", mountpoint="MOUNTPOINT"}
```

Who complains already:

```logql
{fleet_collector_id="HOST"} |= "No space left on device"
```

Compare the time of the step with the packages and the units of section 1: an upgrade that turned on a
verbose log, or a job that no longer cleans up behind itself. What takes the space on the disk is not
visible from here; name the command that shows it, and do not guess.

### `host-memory`

How it went, and whether it grew or jumped:

```promql
node_memory_MemAvailable_bytes{fleet_collector_id="HOST"} / node_memory_MemTotal_bytes{fleet_collector_id="HOST"}
```

Whether the kernel killed something, and what:

```logql
{fleet_collector_id="HOST"} | identifier="kernel" |~ "(?i)out of memory|oom-kill|killed process"
```

A slope that begins with a restart or an upgrade of one service points at that service. A jump points at a
job: look for a unit that was started in that minute.

### `host-filesystem-read-only`

The kernel does this by itself when it finds an error, so its own lines come first:

```logql
{fleet_collector_id="HOST"} | identifier="kernel" |~ "(?i)remounting|i/o error|ext4-fs error|xfs|blk_update_request"
```

A command that names `mount` or `fsck` means that somebody did it on purpose:

```logql
{evidence="change", source="privileged-command", fleet_collector_id="HOST"} | target=~".*(mount|fsck|xfs_repair).*"
```

An error of the device is a matter for the hardware or for the provider of the disk. A remount without a
repair hides it. This alert, too, ends after a day, repaired or not.

### `host-clock-drift`

How far it is off, and whether anything synchronises it:

```promql
node_timex_offset_seconds{fleet_collector_id="HOST"}
```

```promql
node_timex_sync_status{fleet_collector_id="HOST"}
```

The service that keeps the time, under the names that it commonly has:

```logql
{fleet_collector_id="HOST"} | unit=~"(chronyd|chrony|systemd-timesyncd|ntpd|ntpsec).*"
```

Times in this host's lines and traces are wrong while the alert stands. Do not order its events against
those of another host by less than the offset.

## 5. A node of a cluster

An alert whose rule begins with `node-` is about a node of a cluster, `host:k8s/<cluster>/<node>`. It has
the labels `cluster` and `node`, and no agent of its own, so the queries above find nothing for it. Its
series have the name of the node as `instance`:

```promql
node_filesystem_avail_bytes{cluster="CLUSTER", instance="NODE"}
```

Read the conditions and the events of the node with `tool-kubernetes-read`, and with its operation `node`
what started, ended or restarted there in the minutes before the alert. What runs on a node comes from the
cluster, so its changes are in the ledger, which `tool-change-lookup` reads.

## 6. What goes into the answer

- The change that you hold responsible, with its time, its actor where there is one, and its line; and
  how long before the first sign of trouble it was.
- What would have to be there if you were right, and whether you saw it.
- Which sources you read, for which hours, and which of the gaps of section 2 applies.
- The step that repairs it, as a command for a person. No action runs on a host from here.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
