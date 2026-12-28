# ADR-069: The daily update check

- Status: **decided 2026-12-29 under the owner's delegation of 2026-12-05**, for 0.1.1. The owner asked for the check
  that two other projects of the same maintainers, Cadenza and ProxCloud, have. Built on
  the same day, in the commit that adds this record.
- Scope: what a site asks the project once a day, who sees the answer, how it is turned off, and how a release gets the
  key that signs the request.
- Related: ADR-044 (the builder, the release job), ADR-020 decision 13 (the two phases of a release), ADR-062 (enable and
  disable), ADR-064 (jobs, platform tables), ADR-067 decision 9 (the site operator), ADR-068 decision 40 (the agent
  sends no usage reports to its vendor).
- Citations: `00` to `09` are the files of `docs/architecture/`. What a site reads is
  [`docs/update-check.md`](../update-check.md).

## Context

A site does not hear that a release with a repair is out, and the project does not know whether anybody runs it. One
signed `GET` a day to a service of the project settles both: it answers with the newest version and counts the random id
that the request carries.

The behaviour is given: one request per installation and day; an admin sees one quiet line; nothing is downloaded or
installed; on by default in a release build that has a key; easy to turn off, also before the first start;
`DO_NOT_TRACK=1` wins; a mode that writes the request to the log and sends nothing; a command that prints it; a public
page that says exactly what is sent.

What is different here:

- There is no web console, so no page for the switch and the state.
- Every feature is a row behind a definition, and a plugin dials through `dialer` alone (`00` section 5.7).
- `00` asks for on-prem first. A site with no way out has to notice nothing.
- A release is linked by `internal/builder` from modules that anybody can download, with a manifest signed before the
  link. A key in a module, in a sum or in the manifest would be public.

## Decision

### The row

1. **One plugin, `aiops/update-check`, one row, `update-check`, in `aiops-selfhost`, on the role `worker`.** It provides
   no key and registers nothing, so it needs no definition: nobody consumes it, and there is no second provider to swap.
   `self-host-full` and `aiops-only` have it. `aiops-dev` disables it, since a developer's machine is no installation.
   `cli`, `agent-host` and `agent-k8s` never have it.
   Alternatives: `aiops-core`, which `aiopsctl` composes too; `aiops-base`, which a hosted cell composes, and that is
   the project's own; a definition `updates` with a fake and a suite for one consumer.

2. **A job of the platform looks every ten minutes, and a table of the platform holds the state.** The schedule
   `*/10 * * * *` has no tenant, so all replicas that registered it share one run (`sdk/def/jobs/v0`, `Schedule`). The
   run reads and writes the one line of `update_check.installation` through `platformSql`: the id, the time of the last
   look, the time of the next request, the last try with its result, the newest version, and a counter. A write names the
   counter that it read, as `tenant-lifecycle` does, so of two runs at once one goes on. The next time is committed
   before the request leaves. So there is one request per installation, whatever the number of replicas, and a crash or a
   failure costs a day and never a second request.
   Every site looks at the same whole ten minutes, so random minutes on the next time would spread nothing. A run that finds
   a request due waits up to four random minutes first, which end with the job, then looks again, and only then writes the
   next time and sends.
   Alternatives: `kv`, whose entries belong to a tenant, and an installation is none; a timer in the process, by which
   each replica asks; a file in the home, which a second replica does not share.

3. **The first request waits for a whole day of looking, and one rule covers every other case.** A look that finds no
   line, or finds that the last look was more than an hour ago or lies in the future, sets the next request to 24 hours
   from now. Otherwise a request is due when its time has come, and the one after it is due 24 hours after it.
   - Cadenza waits a day, and ProxCloud asks at its first start. Taken: the day. Here nobody is shown a notice at the first
     sign-in, so whoever reads the log or the page on the next morning can still say no before anything has left.
   - The rule begins a new day after a stop, a time with the row off, a restored backup, a copy started later and a
     clock that was set, with no code for any of them. A restart and an upgrade take minutes and change nothing.
   - The price: a machine that is stopped every night never asks, and hears of no version by this way.
   Alternative: Cadenza's schedule, which counts the running time apart from the clock and marks the database that it was
   made in. It needs the code to run when the check is off, and a disabled row does not run.

4. **No harm where there is no way out.** The request goes through `dialer`, with `capabilities.network:
   [updates.mutex.solutions]`, a bound of 10 seconds, no redirect and no retry before the next day. A failure is a result
   in the table and one log line, which comes again only when the result changes. The row is ACTIVE all the same, is in no
   required set and has no health probe, so readiness, a gate and a request of a person never wait for it. `dialer.Client`
   takes no proxy from the environment, so a site whose only way out is a proxy records `unreachable`. The two siblings
   use `HTTPS_PROXY`; the rule on outbound calls forbids it here. The client that `dialer.Client` returns follows
   redirects of one scheme, so the row sets `CheckRedirect` to `http.ErrUseLastResponse`.
   Alternative: a proxy setting for this one row. No other row has one, and nothing depends on the answer.

### What an admin sees

5. **Two places: the log, and `aiopsctl` on the machine that has the home.** The line is
   `aiops 0.1.2 is out, and this site runs 0.1.1: https://github.com/mutex-solutions/aiops-platform/releases/tag/v0.1.2`.
   - *The log of the server*, once when the site first hears of the version and once after each start. This is the place
     on a cluster.
   - *`aiopsctl`*, one line on stderr behind the output of a command, only when stderr is a terminal. The row writes
     `run/update-check.json` of the home (mode 0600), the state with the id, at each look, and removes it when it
     unloads, as `http-server` does with `run/admin.json`. It removes it when it starts too: a server that was killed
     left it, and after an upgrade it would still say that the old version runs. `aiopsctl` reads the file in the home
     that `AIOPS_HOME` names. It asks nobody, so it sends nothing and works with no network.
   Refused: the platform-health way, which says that the kernel is dead and must say nothing else; a notice or a message in
   the chat, which reach the people on call and push; a dashboard, which every viewer sees, where a panel stands there
   all year for a line that is needed twice.

6. **`aiops update-check` shows the request.** It is an argument of the server binary, as `egress` is, because that
   binary alone has the key and can print a true signature. It prints the version, whether there is a key and never the
   key, and the request. Where `AIOPS_HOME` has the file of decision 5, as in the containers of both deployments, it
   prints the state, the last try and the request with the id of the site. Without one, as with the row off, in the log
   mode or in the first ten minutes after a start, it says so and prints an example whose id is all zeros, which the
   service refuses. It reads the variables of decision 8 too, and says when one of them turns the check off. A build
   without a key takes its version from the build information of the binary (`debug.ReadBuildInfo`, the module of the
   project). It opens no connection.
   Alternative: a command of `aiopsctl` over a route of the internal listener. It needs a route, a permission, a client
   and a row, for text that one file holds.

### The switch

7. **The live switch is the one that every row has**: `aiopsctl plugin disable update-check`, and `enable`. The row
   unloads, its job is cancelled and waited for (`jobs.Handle`), and once the command has ended no request leaves. The
   operation is in the audit chain (ADR-067 decision 8). On a cluster the switch is the value of decision 8, as for every
   row (release notes of 0.1.0, "Optional, and off").
   The price: the first such command copies the shipped profile into the home, as `plugin enable` does.
   Alternative: a switch of its own in the table, with a route and a command: a second way to do the same.

8. **The environment, which nothing in the site overrides.** `internal/serve` reads three variables and hands them to
   the row as two entries of `boot.RunOptions.Flags`, `update-check` (`on`, `off` or `log`) and `install-method`, beside
   `home`, whose default is a variable too. The row reads them by `launch.CmdlineKey`, as `http-server` reads `home`. It
   has no config, so no layer of a site can say the contrary, and a live reload cannot lose them.

   | Variable | Values | What the row does |
   |---|---|---|
   | `AIOPS_UPDATE_CHECK` | unset, empty, `on`, `true`, `1`: on. `log`: log mode. Anything else: off | Off: one log line, no id, no schedule, no file, no request |
   | `DO_NOT_TRACK` | unset, empty, `0`, `false`: not set. Anything else: off, whatever the other says | The same |
   | `AIOPS_INSTALL_METHOD` | `compose` or `helm`; anything else is `unknown` | The dimension `method` |

   The variables and the row are two switches in a line: the check runs only where both are on. So `aiopsctl plugin
   enable update-check` starts nothing where a variable says off, and the log line names the variable.
   - *Compose*: the three stand under `environment` of the kernel. `prepare.sh` takes the first two from its environment
     and keeps them in `.env`, as it keeps `AIOPS_EDGE_ADDRESS`, so `AIOPS_UPDATE_CHECK=off prepare.sh …` is off before
     the first start.
   - *Helm*: `kernel.updateCheck: "on"`, with `"off"` and `"log"`. An unquoted `off` is `false` in YAML, and off.
   - *The profile key* is the row: `- {id: update-check, enabled: false}`.
   Alternatives: one more patch behind those of `--patch`. A patch replaces the whole config of a row
   (`boot/compose.go`, `patch`), so one that sets the method, which both deployments would have at every start, wipes
   a log mode that the site wrote into its own layer, and the site sends; and it is a warning at every start of a profile
   without the row. `${env:…}` in the config of the row, where a variable that is not set fails the row; a third kill switch
   of `boot`, which is a new minor of `launch` for each plugin that names it; `AIOPS_REF_…`, the only names that a plugin
   can read, under which nobody would look for `DO_NOT_TRACK`.

9. **Log mode** writes the request to the log as a warning at each start and sends nothing. It makes no id: a site
   without one shows zeros. It registers no schedule, so the day begins again after it.

### The request

10. **The request is that of the siblings, with one dimension.** `GET https://updates.mutex.solutions/v1/aiops-platform/check?method=…`
    with the eight headers of the public page. The id is a random UUID, version 4, made when the day first begins.
    The eighth is `Accept-Encoding: identity`, which the siblings lack: `net/http` adds `Accept-Encoding: gzip` by
    itself unless the request has the header or the transport has `DisableCompression`, and a plugin may not name
    `http.Transport` (`internal/vet`, `dialFuncs`). For the same reason `Connection: close` comes from `Request.Close`.
    `method` is `compose`, `helm` or `unknown`, and the row turns every other text into `unknown`, so no word of a site is
    ever sent.
    Refused: the profile, which can be a name that the site chose; and the numbers of hosts, tenants or rows, which nobody
    needs for a count.

11. **The answer is text from a stranger**: at most 4,096 bytes, a plain `X.Y.Z`, and exactly the address of that version
    under the releases of this repository. Anything else is `bad_answer`. The site keeps the version alone and makes
    the address itself. When the project goes back to a lower version, the answer has that one, which replaces the
    stored one. 204 says that nothing is published, and clears it.

### The key of a release

12. **Each version has its own key, `HMAC-SHA256(master, version)`, and the builder writes it into the main package of
    the server at the link.** `internal/builder` generates `cmd/aiops/main.go` in a scratch module, outside of every
    published module, and writes the signed manifest into it just before it links (`link`). It writes
    `cmd/aiops/update_check_key.go` at the same place and removes it after `go build ./cmd/aiops`. Its `init` gives the
    plugin the version and a function that puts the key together.
    - The modules, their sums, `go-modules-<version>.tar.gz`, the manifest and its signature are done before the file
      exists, and no byte of them changes. The build list and the licences do not change either: the file imports
      `plugins/update-check`, which the table links already.
    - `aiopsctl`, its suites and the builder image are other packages and never see it. `aiops` and `aiops-contrib` have it.
    - Version and key come together, so a build cannot sign as another version.
    - The key is stored as in the siblings: each byte is the XOR of three bytes at random places in eight pads of random
      bytes. That hides it from a search and not from a debugger. The page says so.
    - The plugin has one package variable for it, with a `kernelcheck:allow-var`: the generated file writes it before
      `main`, and nothing writes it after.
    Alternatives:
    - *`-overlay` on a file of the plugin*: the plugin comes from the module cache of the build, and `go` refuses to
      replace a file there (`cmd/go/internal/work/init.go` of go1.26.8: "Files beneath GOMODCACHE … must not be
      replaced"). If it did not, the binary would name a module sum that is not of its source.
    - *A file in the server image*: it is the key in the clear for whoever opens the layer.
    - *`-ldflags -X`*: a string that `strings` prints.
    - *`site/site.go`*, the generated table: `aiopsctl` links it too.

13. **Who gives the builder the key.** `builder.Request` gains `UpdateKey`. Only `tools/release link` fills it, from the
    file that `AIOPS_RELEASE_UPDATE_KEY` names; `tools/release manifest` and `aiopsctl dist build` never do. A site's own
    distribution, a build of the repository and a fork have no key: the row says so in one log line, makes no id, registers
    no schedule and sends nothing.

14. **The job `prepare` derives the key in a step of its own**, the only one that has the secret `UPDATE_CHECK_MASTER` of
    the environment `release`: `scripts/release/update_check_key.py derive <tag> <file>`, before `make release-prepare`.
    The tag is the input of the run. The siblings read `GITHUB_REF_NAME`, which is `main` here, since this workflow is
    started by hand and not by a tag. The workflow is that of `main` and the script that of the tag, so the step passes
    over a tag that has no such script, as v0.1.0. So no test, no suite and no tool that the build starts ever has the
    master key; they could read the file with the key of the one version, as they could the release key today. Without
    the secret the step warns, on the page of the run too, and the release goes on without a check, as in Cadenza: a
    repair must not wait for this secret.

15. **`prepare.sh` checks what it linked, before the sums are signed** (`update_check_key.py check`). For the server
    binary that it takes out of the layer of each of the two images: with a key, `aiops update-check` has to sign as the
    version of the tag with the key of the release; without one, it has to say that it has none. And the key may be readable
    nowhere, as bytes, in hexadecimal or in base64: not in a layer or a blob of either image, in `aiopsctl`, the manifests, the
    modules of the project or a file of the release, archives unpacked. A search that does not find the address of the
    service in the server proves nothing, and fails.

16. **A rebuild.** Today the files that go into the link are public: the modules, the manifest and its bundle, the public
    key and the toolchain. So a stranger could try to link `aiops` again and compare; no text promises it, and no job does
    it for a release. From 0.1.1 the two server binaries of a release have one generated file that is not public, and
    cannot be compared byte for byte. `aiopsctl` can. The provenance says it, in `internalParameters`:
    `updateCheckKey: true`. What a site can still prove is unchanged: `go version -m` names each module with its sum, and
    boot compares those with the signed manifest.
    Alternative: a key that is public, with which anybody signs any number of installations.

### After the release

17. **`publish-update.yml` tells the service the newest version**, by the identity token that GitHub signs for a run of
    that one file on `main`; no secret is stored. It takes a version `X.Y.Z` whose release page is out and is no
    prerelease, and `rollback` to go back. `release.yml` gets a third job, `announce`, behind `publish`, for a tag without
    `-rc`: `actions: write` and nothing else, no environment, no checkout. It starts the file with the version, and a
    failure is a warning, since the release is out by then.
    Alternative: the step in the job `publish`, which has the packages and the release page in its hands and would need one
    more right.

## Tests, one for each promise

| Promise | Test |
|---|---|
| The whole request is what the page lists, over HTTP/1.1 and HTTP/2 | It arrives at a server of the test. Method, query, headers and an empty body are compared with a closed list, and each name with the table of `docs/update-check.md` |
| Never sent when it is off, in log mode, without a key, or in the first day | A dialer that records every call has none after two days of the test clock; in the first day none after 143 looks, and one after 24 hours |
| A new day after a pause | A gap of 61 minutes, a clock set forward and one set back each move the request to a day later. A gap of 50 minutes does not |
| One request for several replicas | Two rows on one database look at the same time, for two days: two calls |
| It is claimed before it leaves | The row is stopped during the call: the next one is a day later |
| A hostile answer | A table: too large, no JSON, markup, a candidate, a leading zero, another host, the address of another version, a redirect, 401, 500 with a good body |
| No harm without a way out | Every dial refused: the row is ACTIVE, and two days have one log line |
| The environment | A table over the three variables, each empty too, with a site layer that enables the row. `DO_NOT_TRACK=1` wins |
| Worked signatures | `testdata/request.json`, with a master key made up for tests. The service gets the same file |
| The key is in the server and cannot be read | A server is linked with a generated file and goes through `check`; so do one without a key, one with another key and one with a key in the clear |
| A manifest does not change with a key | The first and the second phase of the test release, the second with a key |
| Both deployments pass the switch | The rendered chart and the compose file, for `on`, `off`, `log`; a second run of `prepare.sh` keeps `off` |
| The line of `aiopsctl` | On a terminal, once; not on a pipe, not with a file that names no newer version. A file that a killed server left is gone when the row has started |
| The release job | `TestTheReleaseJobPublishesOnTheOwnersWordAlone`: `announce` has one right and no environment, and one step alone names the master key |

## Consequences

- The project counts installations and has to say what it keeps. The page tells what a site can check, the code, from what
  it cannot, the service, whose code is not public.
- ADR-068 decision 40 switches the usage reports of a vendor off in the agent that we install, and this one switches a
  request of our own on. The difference is what makes it bearable: it is one, it is written down to the last header, it
  waits a day, and one word ends it. An owner who wants it off by default changes one line of `aiops-selfhost`.
- A site that upgrades from 0.1.0 with the Compose files of 0.1.0 starts with the check on, since those pass no
  variable. It has the first day, and `aiopsctl plugin disable update-check`.
- The commit that builds this edits `00` section 4.4 (the rows of `aiops-selfhost`), `03` section 2.1 (the row and its
  role) and ADR-044 (the file of the link, the third job).

## Not verified at this date

The tests above run against a server of the test. The service itself has answered no request of this app yet, and the job
`announce` with `publish-update.yml` has not run: both wait for the first release that has a key. That `plugin disable`
ends a request that is on its way was read in the definition of `jobs` and in its provider, not tried.
