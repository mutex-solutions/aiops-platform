# The update check

Once a day a site of aiops-platform asks the project for the newest version. Two things come of it:

- whoever runs the site sees one quiet line when a newer version is out. Nothing is downloaded or installed;
- the project learns how many sites run and how that number grows. Counting is all it is for. The project promises to
  keep the requests under a hash of a random id only; [a copy goes to PostHog](#what-the-receiver-keeps), an analytics
  service, in the US.

It is **on by default** from 0.1.1, in builds that [have a key](#builds-that-never-ask), and the first request leaves
**after the first whole day of running**. The log says when. [Turn it off](#turn-it-off) within that day, or
[before the first start](#before-the-first-start), and there is no request at all. A site with no way to the internet
notices nothing: nothing depends on the check.

This page tells two things apart. What **your site** does is in this repository, where you can read and test it. What
**the receiver** does with a request is [the project's promise](#what-the-receiver-keeps): its code is not public.

## What is sent

One `GET` request, to `https://updates.mutex.solutions/v1/aiops-platform/check`:

| Field | Example | What it is |
|---|---|---|
| `method` (query) | `compose` | How the site was installed: `compose`, `helm` or `unknown` |
| `X-Client-Session` | `3f2b8c1e-9d47-4a6b-8e21-5c0d7f9a1b34` | The installation id: a random UUID, made once and kept in the database of the site. It is not derived from anything of the site |
| `X-Client-Version` | `0.1.1` | The version of the server |
| `X-Request-Time` | `1798000000` | The time of the request, in Unix seconds |
| `X-Request-Id` | 64 hex characters | A random number, new in every request |
| `X-Request-Token` | 64 hex characters | A signature over the id, the time and the random number (HMAC-SHA256, with the key of the release) |
| `User-Agent`, `Accept`, `Accept-Encoding` | `aiops-platform`, `application/json`, `identity` | Constants |

HTTP itself adds `Host` (the receiver's name) and, on HTTP/1.1, `Connection: close`. There is no body and no cookie, and a
redirect is not followed. A test compares the whole request with this list (`plugins/update-check/plugin_test.go`).

**Never in the request:** your domain, host names or addresses; the name of the site, the profile, a tenant or a cluster;
names or e-mail addresses of people; alerts, incidents, questions or answers; which plugins or models you use; how many of
anything you have. Like every request on the internet it **comes from** the address of your network. Cloudflare, which
carries it, sees that address; the project [promises not to store it](#what-the-receiver-keeps).

## When

- **The first time after a whole day.** The site looks every ten minutes whether a request is due. The first look makes
  the id, sets the first request to 24 hours later and writes that time to the log.
- **The day begins again** when more than an hour lies between two looks: after the site was stopped or the check was off for
  that long, when a backup of the database was restored, and when the clock was set. A restart or an upgrade that takes
  some minutes changes nothing. A machine that is switched off every night never asks.
- Then **once every 24 hours**, plus up to ten minutes until the next look. A request that is due waits up to four random
  minutes more, so that the sites do not all ask at once. It is one request per site, whatever the number of replicas.
- A request ends after 10 seconds at the latest. It is written down before it leaves, so when it fails, or the server stops
  during it, the next try is a day later.
- It never delays a start, an alert or a request of a person, and readiness does not know of it.

### The installation id

The id is in the database of the site and, for the commands on this page, in `run/update-check.json` of the home, which
only the user of the site can read. In [log mode](#look-at-the-request-yourself) it is in the log too. A restart, an
upgrade and a new container keep it, and so does turning the check off and on again, because a new id would count your
site twice. A site that is off from its first start has none.

A copy of the database has the same id, and the two count as one. For a new id, run this on the database `aiops` as the
superuser of its server, `postgres` with Compose, since no login of the site may write there by itself. The next look
makes one, and the day begins again:

```sql
DELETE FROM update_check.installation;
```

## Turn it off

Any one of these is enough:

| Where | How |
|---|---|
| Docker Compose, at once | `aiopsctl plugin disable update-check`, on the machine and as the user of the site. `enable` turns it on again |
| Docker Compose | `AIOPS_UPDATE_CHECK=off` in front of `prepare.sh`, which keeps it in `<state>/.env`, or that line in the file. Then `docker compose --env-file <state>/.env -f deploy/compose/self-host-full.yaml up --detach kernel` |
| Helm | `updateCheck: "off"` under `kernel:` in your values, or `--set-string kernel.updateCheck=off` |
| A profile of your own | `- {id: update-check, enabled: false}` in a layer |
| Anything else | `AIOPS_UPDATE_CHECK=off` in the environment of the server |
| The environment of the server | `DO_NOT_TRACK=1`, with Compose in front of `prepare.sh` or in `<state>/.env`. It wins over every other setting. The chart does not pass it on: use `updateCheck` there |

`docker compose restart` is not enough: it starts the old container again, with the old environment. A value of
`AIOPS_UPDATE_CHECK` that the server does not know also means off. When the environment turns the check off, no command
and no layer turns it on.

Once `aiopsctl plugin disable` has ended, no request leaves any more. One that was on its way is cut off, and may have
arrived.

### Before the first start

With Compose, give the setting to the script that prepares the site:

```sh
AIOPS_UPDATE_CHECK=off deploy/compose/self-host-full/prepare.sh --home <home> --state <state> …
```

With Helm, put it into your values before `helm install`, and keep it there:

```yaml
kernel:
  updateCheck: "off"
```

**An upgrade from 0.1.0** with the Compose files of 0.1.0 has the check on whatever `.env` says, because those files do not
pass the setting to the server. Take the files of the new version, or use `aiopsctl plugin disable update-check` within
the first day.

## Look at the request yourself

- **The request of your site**, its id included, with the state of the check and the last result, from the first look
  on, at most ten minutes after a start. Without a state, which is so before that and with the check off, it says so and shows
  the example below:

  ```sh
  docker compose --env-file <state>/.env -f deploy/compose/self-host-full.yaml exec kernel /aiops update-check
  kubectl -n aiops exec deployment/kernel -- /aiops update-check
  ```

- **An example without a site**: `docker run --rm --network none <the server image> update-check`. It prints the version,
  whether the build has a key (never the key) and the request with an id of zeros.
- **Log mode**: `AIOPS_UPDATE_CHECK=log`, or `kernel.updateCheck: "log"`, writes the request to the log at each start, as a
  warning, and sends nothing.

The time, the random number and the signature are new in each request, so what is shown is no copy of the last one. All
three use the code that sends it.

## Where you see a newer version

- In the log of the server, once when the site first hears of it and once after each start.
- Behind the output of a command of `aiopsctl`, on the machine that has the home, with `AIOPS_HOME` set and only on a
  terminal. `aiopsctl` reads a file that the server left there. It asks nobody.

```
aiops 0.1.2 is out, and this site runs 0.1.1: https://github.com/mutex-solutions/aiops-platform/releases/tag/v0.1.2
```

The answer is treated as text from a stranger: at most 4 KB, a plain `X.Y.Z` version, and exactly the address of that
version under `https://github.com/mutex-solutions/aiops-platform/releases/`. Anything else is dropped. The site keeps the
version number only.

## Builds that never ask

The request is signed with a key that only the server images of the project's releases hold, `aiops` and `aiops-contrib`. A
release that was made without a key never asks either. **A distribution that you build with `aiopsctl dist build`, a fork, a
build of this repository and the profile `dev` send nothing.** `aiopsctl` and the agents on your hosts and clusters never
send this request.

## What the signature is worth

It makes false installations expensive, not impossible, so the count is an estimate:

- Every release has a key of its own, derived from a master key and the version. The master key is in no release.
- The build stores the key masked with random bytes and spread over the binary, so that a search does not find it. The
  server has to be able to put it together, so somebody who takes the program apart can do it too. That key works for that
  one version, and the receiver can switch it off.

```
key             = HMAC-SHA256(master key, X-Client-Version)                                 32 bytes, one key per version
X-Request-Token = HMAC-SHA256(key, X-Client-Session ":" X-Request-Time ":" X-Request-Id)     in hexadecimal
```

`plugins/update-check/testdata/request.json` holds whole requests with their keys and signatures, made with a master key
for the tests.

Because of this key, nobody outside of the project can rebuild the two server binaries of a release byte for byte.
Everything else that goes into them is public: `go version -m` on the binary names each module with its sum.

## What the receiver keeps

The receiver is a service that the project runs on servers of its own. **Its code is not public**, so nothing here can prove
what it does. **This section is the project's promise.**

For each request the receiver checks the form of the fields, the time and the signature, notes the installation in the rows
below, and answers with the newest version. This is all it keeps about installations:

| Kept by the receiver | Content | For how long |
|---|---|---|
| One row per installation | A hash of the id (with a secret of the receiver), first and last time seen, first and current version | Until 90 days after the last request |
| One row per installation and day | The same hash, the time, the app (`aiops-platform`), the channel (`stable`), the version, the version before if it changed, the install method, whether it was the first request, and whether the version was the newest | 90 days |
| One row per day | How many installations were active and how many were new | For good |
| One row per sudden jump of new ids | The day, the version and how many new ids it had | For good |
| One row per hour | How many new ids came | A day or two |

- **A copy goes to PostHog**, an analytics service, in its cloud in the US. The project reads its statistics there. The copy
  is the row per installation and day, sent once the installation was seen on a second day. It goes under the hash, which is
  a pseudonymous id: PostHog can tell that two requests come from one installation, not which one. The receiver never sends
  the id itself or an address, asks PostHog to look up no location, and asks for no profile of a person.
- **The copy at PostHog is kept as long as the project's plan there keeps events** (one year on the free plan), not for
  the 90 days above.
- **Shared.** The service also serves other apps of the project. Each app has its own key, and its rows are kept apart.
- **The receiver stores no address.** Cloudflare, which carries the traffic for the project, sees the address each request
  comes from. The receiver's code does not read, store or log that address or a location, and it writes no log line per
  request.
- **Backup.** The database is copied to private storage of the project at Cloudflare. A deleted row can be in that copy for
  about 8 days more.
- **Only a published release is announced.** Before the project announces a version, it checks that its stable release is
  published on GitHub (`.github/workflows/publish-update.yml`).
- Only the project can read the numbers. The receiver has no public page with them.

## When it does not get through

`aiops update-check` shows the last try and its result, and the log has one line when the result changes. That is fine:
nothing depends on the check.

- `unreachable`: the site has no way to the receiver, or the answer took too long. The server takes **no proxy** from its
  environment, so a site whose only way out is a proxy has this result too. Outbound calls of a plugin go through the
  platform's own dialer, which refuses address ranges that a proxy would hide.
- `http_401`: the clock of the server is more than an hour off, or the receiver does not know the key of this version.
- `http_409`: the clock went back to before the last request, or another site runs on a copy of this database.
- `bad_answer`: something answered, but not with what the site takes for a version, such as the sign-in page of a network.
- Any other `http_` with a number: the receiver, or something on the way, had trouble or refused the request.
- No result: the server stopped during the request.
