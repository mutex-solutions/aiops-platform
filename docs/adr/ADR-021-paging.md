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

## As built, 2026-12-24

Decided under the owner's delegation of 2026-12-05.

12. **The beat comes to `paging` by the event `signal.received`**, which `signal-core` writes with the
    group of the payload. So a beat proves the ingest, its job and the outbox. One that waited in a
    queue for longer than the timeout ends no silence.

13. **`stack-provisioning` writes the alert router of a tenant**, in the saga `tenant/create`: the rule
    of the beat into the namespace `watchdog` of the ruler, and the whole configuration, since a
    tenant's own takes the place of the fallback file that holds the page path (ADR-005 decision 16).
    Every alert goes to the ingest; the page path goes to the receiver of the operator, which the
    config of the row repeats; the beat has a route of its own, and a second one before it where the
    provider returned a target. Once a minute the row compares what each tenant should have with the
    digest of what it wrote, so a new receiver, a new target or a tenant that was there before comes by
    itself. It joins the consumers of `tenantMint` for that. Each write makes a new ingest token of the
    name `alert-router` and ends the one before, so nobody keeps the text of one.

    While the dispatcher of `oncallProviders` restarts, or at the start of a process, the row read no target and wrote
    a configuration without one: the monitor of the provider missed its beats until the next minute put the route back.
    Decided under the owner's delegation of 2026-12-05 (2026-12-25), as ADR-068 decision 8 has it for the sweep: (a) the
    row asks the committed composition, and while a provider of the key is to run here and is not `ACTIVE`, or admission
    alone keeps it out, a tenant keeps what was written for it, and one with nothing yet gets a configuration with no
    target, which the next look corrects; (b) nothing is written meanwhile, so a dispatcher that stays down holds up
    the first tenant of a site; (c) the last target is kept in the row's own store, a second truth beside that of
    `paging`. Taken: (a).

14. **The internal listener of the gateway gains two paths** for a token of the administrators:
    `/admin/metrics/prometheus/config/v1/rules/watchdog`, one namespace and no other, and
    `/admin/metrics/api/v1/alerts` (`04` section 4.1).

15. **In the compose file the alerts go by `alert-path`**, a proxy of the pinned image of the gateway
    that passes the one prefix `/v1/ingest/` from the network of the backends to the kernel. A network
    that both are on would let the kernel reach a store with any tenant in the header (`00` section
    5.7). In the chart a network policy has a direction, so there is no such service.

16. **`watchdog: expected` is set where the route is**: in the patch of `self-host-full` and of the
    chart, beside `alertRouter` of `stack-provisioning`. A profile that set it on its own would report
    a silence on every site that no alert router can reach. `dev` has neither: its replay posts to the
    ingest itself, and the row says at its start that no alert router sends there.

17. **`aiopsctl platform-health snippet`** prints the rules, the routes and the config of `paging` for a
    site with its own ruler, with the timeout that goes with the intervals. It is a row of `aiops-cli`, so
    each `aiopsctl` has it, that of `aiops-only` too. `TestTheSnippetForAiopsOnly` of `cmd/aiopsctl` runs it on the
    commands of a release and has the profile `aiops-only` take the patch that it prints (2026-12-25).

18. **Boot warns on stderr where `AIOPS_TELEMETRY_DISABLED` is set** (decision 6): one line that names the
    switch and the rule group, whether or not the site has one, which boot cannot know. `aiopsctl`, which
    exports nothing, prints none.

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

## Addition of 2026-12-24 (S8b): the gauge, the notice and the test alert as built

Status: accepted under the owner's delegation of 2026-12-05.

11. **The gauge.** `plugin-inventory` takes a sample every 15 seconds, by the time of the system and
    not by `clock`, which would bring the row into the restart closure of a row that it watches.
    - The list is `keys` of its row. `aiops-base` sets the nine of decision 5. A config replaces the
      whole one before it, so a bundle that adds a key writes the list again, and a test holds the
      nine in each server profile.
    - **A process says nothing of a key whose providers are composed for another role alone.** By the
      letter of decision 5 the edge process of a split site would write 0 for `notifiers`, and
      `PagePathBroken`, which takes the least value of a key, would fire for ever. Where no role
      composes a provider, the value is 0.
    - The rule fires until `signals`, `notifiers`, `pii` and `oncallProviders` have their rows in the
      profile. That is what it is for: no page can leave such a site. `aiops-base` has the four, so
      each key reads 1 on `dev` and `self-host-full` as they are shipped, with no on-call provider
      too, since `paging` provides the registry of them (`TestTheShippedProfilesAreWhole`, which turns
      `stack-provisioning` off: it waits for a gateway and is on no way of a page).

12. **The notice of a receiver that is `none`** (decision 8) is a warning that `plugin-inventory` logs at
    each start of the row, by `platformHealth: none` in its config. The chart and `prepare.sh` write
    it with the list of keys. Options: (a) as stated; (b) a variable of the environment that `boot`
    reads, one more switch of the launcher for one line of text. Taken: (a). In `aiops-only` the chart
    writes no such row, since the router there is the customer's and may well have a receiver.

13. **`aiopsctl platform-health test`** is the row `command-platform-health` of `aiops-stack-cli`. The
    alert router has no route from outside the backends, and the command goes to it and not through
    the kernel, so `--url` names it: from beside the backends, or a forwarded port. The notes of the
    chart and `prepare.sh` print the whole line. The alert has the labels of the group and a key of its
    own, by which a second test is not held back for the hour of `repeat_interval`, and it ends by
    itself after 5 minutes. Then the command asks the router who gets the alert, and fails where that is
    nobody.

14. **What the review of the release changed** (2026-12-25, decided under the owner's delegation of 2026-12-05).
    - *An old beat reaches no provider.* Decision 12 of the part above, that a beat which waited in a queue for longer than the timeout ends no silence, held for the watch
      of `paging` alone. The monitor of a provider got it all the same, and so did a beat that the outbox brought twice.
    - *`GET /v1/oncall` answers without the address of the monitor.* An engine may ask for no key there, so whoever knows the address
      can keep the monitor quiet while the alert router is down, and each viewer read it. `Watch` of the key keeps it for `stack-provisioning`,
      which writes it into the configuration of the router.
    - *The job of a page reads the incident again once the row of the page is there*, and asks nobody where it has ended. An end that came
      between the first read and the row had found no page, and the provider went on to escalate. One that comes later finds the row.
    - *The snippet for a site with its own alert router asks for the metrics address.* `aiopsctl platform-health snippet` wrote a patch that
      gave the exporter of the kernel no destination, so the rule that watches its series fired for good, or watched nothing. `--metrics` names the
      address that takes OTLP over HTTP. Without it the rules on the page path are left out, and the text says so.
