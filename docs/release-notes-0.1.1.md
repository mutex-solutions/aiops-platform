# aiops-platform 0.1.1

A site now hears of a newer version, and two libraries are newer. Everything else is as in
[0.1.0](https://github.com/mutex-solutions/aiops-platform/blob/main/docs/release-notes-0.1.0.md), whose notes say what the
platform does, what it does not, and what it needs.

## Read this first

- **Once a day the server asks the project for the newest version, and this is on by default.** The first request leaves
  after the first whole day of running, and the log says when. The project counts its sites by the random id in the request.
  [The update check](https://github.com/mutex-solutions/aiops-platform/blob/main/docs/update-check.md) lists the whole
  request and what is kept, a copy at an analytics service in the US included. Your domain, names, alerts and
  numbers are not in it.
- **You can turn it off before the upgrade.** The next section says how.
- **Nothing depends on it.** Nothing is downloaded or installed, and a site with no way to the internet notices nothing.

## Turn it off

| Where | Before the upgrade |
|---|---|
| Docker Compose | Take the files of `deploy-0.1.1.tar.gz`, and put `AIOPS_UPDATE_CHECK=off` in front of its `prepare.sh`, which keeps it in `<state>/.env` |
| Helm | `updateCheck: "off"` under `kernel:` in your values, and then `helm upgrade` with `aiops-0.1.1.tgz` |

`DO_NOT_TRACK=1` in place of `AIOPS_UPDATE_CHECK=off` does the same with Compose, and wins over every other setting.

**The Compose files of 0.1.0 pass neither to the server.** A site that starts the image of 0.1.1 with them has the check on. On
the machine and as the user of the site, `aiopsctl plugin disable update-check` turns it off at once: within the first day
nothing has left.

## What is new

- **The update check.** One line in the log, and one behind the output of `aiopsctl` on a terminal of the machine that has the
  home, when a newer version is out. `aiops update-check` in the server image prints the request with every header and
  sends nothing, and `AIOPS_UPDATE_CHECK=log` writes it to the log in place of sending it. Only the server images of the
  project's releases ask: a distribution that you build, a fork and the profile `dev` never do.
- **A new README**, which says what the platform is and where to begin.
- **grpc 1.83.2 and OpenTelemetry 1.47.0**, which close seven advisories of the versions in 0.1.0. The two serious ones let a
  stranger exhaust or crash a gRPC server. A site of 0.1.0 runs one only for a remote plugin, on a Unix socket or behind mutual
  TLS, and does not use the other part, xDS.

## Upgrade, and back

- An upgrade from 0.1.0 adds one small table, `update_check.installation`, with the id, the times and the last answer.
- **The id survives a rollback to 0.1.0.** That version leaves the table alone and asks nobody. After the next upgrade the site
  has the same id, and the first day begins again if more than an hour has passed.
- A layer of yours that names the row `update-check` is a warning at each start of 0.1.0, which has no such row.

## What you get

The same images and files as in 0.1.0, with 0.1.1 in their names. Check them in the same way, with `release.pub`:

```sh
cosign verify-blob --key release.pub --insecure-ignore-tlog --bundle SHA256SUMS.sigstore.json SHA256SUMS
sha256sum --ignore-missing -c SHA256SUMS
aiopsctl dist use <the server image, by digest>     # verifies the manifest and the image with the key it carries
```

The two server binaries hold the key that signs the request, so nobody outside of the project can rebuild them byte for byte.
`go version -m` still names each module in them with its sum. `aiopsctl` holds no such key.

## Known limits

- **A site whose only way out is a proxy hears of no version**, and `aiops update-check` shows `unreachable`: the server takes no
  proxy from its environment.
- **A machine that is switched off every night never asks**, since the first day begins again after each stop of more than an hour.
- The known limits of 0.1.0 stand.

## Licences

As in 0.1.0: Apache-2.0, with the notices, the licence texts and the SBOM in each image and archive.
