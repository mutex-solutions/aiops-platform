# ADR-021: The dead-man contract: its timings, the series it reads and who it tells

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.**
- Scope: the three points that `00` section 9 leaves to this record: the timeout of the monitor
  under a long `group_interval`; which readiness series the rule group `platform-page-path`
  reads; and whether its receiver may be one of the tenant's own notifier webhooks. With them:
  what the first watcher does in 0.1.0, which ships with no on-call provider (ADR-055).
- Blocks: `paging`, the `Watchdog` route and the rule group (S8b), and the server chart and
  compose file that carry them.
- Related: ADR-005 (the chart), ADR-026 (the rule files; the two rules here are not detection
  content), ADR-055, ADR-064 (the exporter), ADR-068 (the gateway).
- Citations: `00` to `09` are the files of `docs/architecture/`.

## Context

Two watchers in two failure domains watch each other (`06` section 8.3). The kernel watches the
alerting path by the always-firing `Watchdog`, and the alerting stack watches the page path of
the kernel by the rule group `platform-page-path`. The contract stands; this record gives it
numbers.

How the alert router repeats was read on 2026-12-23 in Alertmanager v0.33.1, which the pinned
metrics store links (`dispatch/dispatch.go`, `notify/dedup_stage.go`, `nflog/nflog.go`):

- a group is looked at once per `group_interval`, and nothing is sent in between;
- an unchanged group is sent again only when the last entry of the log is **older** than
  `repeat_interval`, counted from the moment of the look;
- that entry is stamped after the send has succeeded, so a little after the look before it.

So with `group_interval: 1m` and `repeat_interval: 1m`, the values of `06` section 8.3, the entry
is always a little too young at the next look, and the beat leaves **every two minutes** and not
every minute.

## Decision

1. **The route of `Watchdog` has `group_wait: 0s`, `group_interval: 1m` and
   `repeat_interval: 30s`** (decided under the owner's delegation of 2026-12-05). Each look then
   finds an entry older than 30 seconds, as long as a send takes less than that, and one beat
   leaves every minute, which is what every text of the set says. The router logs a warning that
   the repeat is shorter than the interval; it is meant. The alternatives were to keep the
   values and to write "every two minutes" in each text, or a `group_interval` of 30 seconds,
   which doubles the requests for the same bound.

2. **The timeout does not grow with the intervals of the tenant**, because the route has its own.
   A child route opens a group of its own, and the intervals above belong to it, so a tenant
   whose other alerts have a `group_interval` of an hour changes nothing here.

   The rule for a site that has to change the values of this route, such as a customer's router
   in `aiops-only`: the longest gap between two beats is `repeat_interval` plus twice
   `group_interval`, and **the timeout is at least three such gaps, and never under 10
   minutes**. With the values above a gap is at most two and a half minutes, so 10 minutes holds
   four. The snippet that `aiopsctl` prints carries the route and the timeout together, and
   computes the second from the first.

3. **The timeout counts from the last beat that `paging` took**, in the time of the kernel, and
   for each tenant. After a start it counts from the start, so a restart gives one timeout of
   grace and no more. A tenant is watched from its first beat on, which `paging` keeps in its own
   state, or from the start where the row's config says `watchdog: expected`, as the profiles
   with `aiops-stack` do. So a site that has not installed the route yet hears nothing false,
   and one whose route never worked hears of it.

4. **With no provider that keeps a monitor, `paging` keeps it, and a missed beat is a notice**
   (decided under the owner's delegation of 2026-12-05).

   | Option | Result |
   |---|---|
   | (a) As `06` section 8.3 has it for a tenant with no provider: the first watcher tells nobody | In 0.1.0, where no provider ships, a dead alert router is silent on every default install |
   | (b) `paging` emits `paging.watchdog_missed`, and `router` sends it as a notice of the class `incident` to each notifier that receives incidents; `paging.watchdog_recovered` follows the next beat | Somebody hears it, with no page, no schedule and no provider |

   Taken: (b). It adds one check to the periodic job that `paging` has already. It is a notice
   and no page: nobody is chosen, nothing escalates and nothing waits for an answer. A bound
   provider that implements `Heartbeat` gets the beat as before and pages through its own policy,
   and then this notice is not sent. A missed beat is also a health probe of `paging` that reads
   `failed`, so where the router works and only its way to ingest is broken, the second watcher
   of decision 5 tells the platform-health receiver, and it does so when no notifier receives
   incidents.

5. **The rule group reads one series, `aiops_inventory_key_up`, and its absence.**
   `plugin-inventory` writes it, because that row sits outside every restart closure and keeps
   answering while the rows that it watches are down (`03` section 2).

   | | |
   |---|---|
   | Value | 1 while the key has an ACTIVE provider and no health probe of that row answers `failed`; else 0 |
   | Label `key` | The list in the row's config. `aiops-base` sets `http`, `sql`, `jobs`, `events`, `signals`, `notifiers`, `pii`, `audit` and `oncallProviders`. A bundle may add a key and never removes one |
   | The database | An outage leaves the provider of `sql` ACTIVE (ADR-064 decision 8), so its state says nothing. `sql-postgres` registers a health probe that asks the database one question within a second |

   | Rule | Fires when | After |
   |---|---|---|
   | `PagePathSilent` | The series has no sample in the last three minutes | 2 minutes |
   | `PagePathBroken` | One key reads 0, with the key in the text | 5 minutes |

   Five minutes in both cases ride out a restart in place. Both send their resolve. The options
   were the readiness latch, which drops for a changed row as well and names nothing; a probe of
   `/readyz` from outside, which needs a prober that no profile has; and the series of each row
   on its own, which leaves with the row and cannot tell a missing row from a dead one.

6. **How the series gets there.** `telemetry-otlp` exports it every 15 seconds. In the profiles
   with `aiops-stack` its receiver is the metrics write route of the gateway, with a service
   token of the scope `metrics:write`, and S8b enables the row there. So the group also fires
   when the gateway or that export is down. That is right: in that state the platform is blind,
   and the text of the alert says which parts lie on the way. In `aiops-only` the receiver is the
   customer's, and the printed snippet holds the group.

   `AIOPS_TELEMETRY_DISABLED` stops the export, so with it the group would fire for ever. Boot
   says so in the line that reports the switch, and the chart leaves the group out when it is
   set.

7. **The receiver is not one of the tenant's notifiers, and is never read from one** (decided
   under the owner's delegation of 2026-12-05). It is a static receiver in the configuration of
   the alert router, an address for mail or a URL.

   | Option | Result |
   |---|---|
   | (a) A receiver of its own, from the operator | Works when the kernel, its database and its secrets are gone |
   | (b) The URL of a `notifier-webhook` row | The row's secret is in the kernel's store, so the router would need a copy that nobody renews; a tenant's edit would change who hears of a dead platform; and in `hosted` a URL of a tenant would become a fixed peer of the router, against `00` section 5.7 |

   Taken: (a). An operator may type the same address in both places. The render refuses two
   things: a URL whose host is the public or the internal address of the kernel, and an address
   that is relayed by it.

8. **An install without the receiver has to say so.** The chart and the compose file ask for
   `platformHealth.receiver` and do not render without it, or with `none`, which prints in the
   notes and at each boot that nobody will hear of a dead kernel. `dev` sets a local sink. A
   default of `none` was the alternative, and it hides the one alert that nothing else can
   raise.

9. **A test alert proves the way to a person.** `aiopsctl platform-health test` posts one alert
   with the labels of the group to the alert router, and the operator confirms that it arrived.
   The notes of the chart ask for it. Neither watcher can prove that a mailbox is read.

10. **Both watchers on one machine tell nobody when it is lost.** The notes of the self-host
    profiles say it in one sentence, and name the cure: a receiver or a monitor outside that
    machine, such as an external provider with a heartbeat target of its own.

## Proof

| Case | Where |
|---|---|
| The rendered route tree: the only routes past `signal-core` are the two entries of the list, with the values of decision 1, `max_alerts` on every webhook, and `continue: true` where a provider returned a target | T3 of the render |
| Ten looks of the pinned router with a slow receiver give ten beats | The render's test against the pinned metrics store, on the clock |
| The timeout refuses a value under three gaps | Config of `paging` |
| A beat stops: the notice after the timeout, once, and the recovery after the next beat; the same with a fake provider, where the provider is called and no notice leaves | `paging` on PostgreSQL |
| A killed kernel, a stopped database, a lost `pii`: the group fires within ten minutes at a sink that the kernel cannot reach, and names the key in the last two | `deploy/compose/self-host-full.yaml`, in the exit of S8b |

## Consequences

- `06` section 8.3 changes one value of the route, and its lines on a tenant with no provider,
  the monitor and the readiness series follow this record. "Every minute" stands in all texts.
- `plugin-inventory` gains one gauge and the list of keys, and `sql-postgres` a health probe. The
  other rows on the page path may register one; none has to.
- `paging` emits two events, and `router` maps them.
- The first release has both watchers in every profile that composes a metrics store, with no
  on-call provider.
