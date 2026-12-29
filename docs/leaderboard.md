# Try your own model and share the result

You bring a model, and one script tries it on six made-up faults on a machine of yours. If you like, you then share how it
went on [the board](../lab/board/README.md). The project names no model and suggests none: the rows are those of users.

## What it shows, and what not

A small shop runs in a cluster on your machine. The script breaks it in six ways, one after the other. Each time an alert
fires, the platform opens an incident, and your model investigates it. In three of the six the thing that alerts is the
cause. In the other three it is not: once the cause is elsewhere, and twice nothing is broken.

- It shows whether the platform works through its flow with your model: from the alert to an answer that can be read.
- It is a smoke test. Six faults in a made-up shop say little about your own site.
- Nobody checks a row. The cases and their answers are public, and no check sees which model answered.
- No row can be clearly above the line of the table that repeats the alert and reads nothing, not even one that is always
  right: six cases are too few. So the board gives a range of places, and not one number.

## What you need

- A machine with Linux on x86-64 and systemd that has no site of the platform on it: 8 processors, 16 GiB of memory and
  some more for the cluster. How much more, nobody measured.
- The ports 3000, 6443, 8080, 8081 and 8443 free on that machine. `up` looks, and ends where a program has one of them.
- Docker with Compose, Go 1.26, Git, Helm, `curl`, `openssl` and [cosign](https://github.com/sigstore/cosign), and a user
  who is not root and may use Docker and `sudo`.
- A model behind an OpenAI-compatible API that can call tools, hosted or your own, with its key and price. The site runs in
  containers, so a server on the same machine has to listen on another address than the loopback one.

It needs no sign-in service, no name in a DNS and no public address: the script makes what is missing.

| Step | You | The machine |
|---|---|---|
| Get the release and its checkout | 10 minutes | |
| `up` | 3 minutes | about 30 minutes, **not measured**. The first start of a site alone takes 5 to 10 |
| `run`, one round | 1 minute | about 1 hour 45: a case with its wait took 14 to 20 minutes in our tries |
| Read the file, open the pull request | 5 minutes | |
| `down` | 1 minute | some minutes |

**What it costs:** in our tries a case read from 23,000 to 816,000 tokens, and one investigation stops at a million. A round
has six cases, so allow 5 dollars for each round and each dollar of your price for a million tokens in, and the answers beside.
The 20 dollars a day that hold without `--usd` are then enough for one round at a price of up to about 4 dollars, and for three
rounds on one day up to about 1.30. Where the limit is reached `run` ends and says so, and what it cut is not counted.

## 1. Get the release

The board takes results from the first version after 0.1.1 on. Do [step 1 of the quickstart](../README.md#quickstart) with
the newest version, and add one more name to its list of files: `aiops-agent-$VERSION.tgz`. Then, in the same directory and
the same shell, take the checkout of the same version:

```sh
git clone --depth 1 --branch v$VERSION https://github.com/mutex-solutions/aiops-platform
```

Change nothing in it and add nothing, also between `up` and `run`: both refuse a checkout that is not that of the release.

## 2. Make the site

```sh
aiops-platform/lab/run/live/short.sh up --dir "$HOME/aiops-try" --release "$PWD" \
  --url https://models.example.com/v1 --model <id> --name example/model-a --served hosted \
  --key <file> --price <in,cached,out> --usd 20
```

| Option | What it is |
|---|---|
| `--dir` | A new directory, by its whole path. Everything of this try is in it |
| `--release` | The directory with the files of step 1 |
| `--url`, `--model`, `--key` | The base address of the server, the id by which it knows the model, and a file with the key. They stay on your machine |
| `--name` | **What everybody will read:** the name of the model, as `example/model-a` or `model-a:tag`, and no address, port or name of a machine in it |
| `--served` | `hosted` where somebody else runs the model, `own` where you do |
| `--price` | Dollars for a million tokens: in, in from the cache, and out. Without it the price is 0, and then no limit in dollars holds |
| `--usd` | The most dollars in a day, 20 without it |
| `--tokens` | How many tokens the model takes and how many it may answer, `32768,4096` without it. The board shows both, since a small context can lose a case |
| `--thinking`, `--quantisation` | For the board alone, if you like: `on` or `off`, and one word. They set nothing at the server |

`up` first sends your server two small requests as an investigation makes them, one with a tool and one with the form of the
answer, and ends before it makes anything where the server refuses one. Then it makes an empty site, a cluster with the shop and
a sign-in service, and asks the model one question. It touches no other site, and ends early where the machine has one.
`sudo` may ask for your password.

### If the server refuses a request

`up` says what the server answered, and has made nothing yet. Servers of this API differ in two ways that we know of. Run `up`
again with one more option:

- **It does not know the answer format `json_schema`.** Add `--answer-format json_object`. The schema then goes along as text.
- **It needs a field of its own**, such as one that turns the thinking off. Add `--extra '{"<field>": "<value>"}'`, with the
  field that the documents of your server name. It goes into every request. Put no secret in it.

Where a server refuses a later request, what it said is in `docker logs aiops-self-host-full-kernel-1`. Take the site away with
`down` before you run `up` again. `down` keeps the records of runs that you made
already, and `up` takes no directory with something in it: give it a new one then.

## 3. Run the cases

```sh
aiops-platform/lab/run/live/short.sh run --dir "$HOME/aiops-try"
```

It runs the six cases one after the other, grades them and writes the file to share. **If it breaks off, run the same command
again:** what was measured is kept, and it goes on with what is missing. The same holds where it says `run it again`,
because the lab spoiled a run, the server answered no request of one, or the budget of the day stopped one. After a restart of
the machine it makes the server of the shop's Git tree again; nobody has tried that yet, and where it fails, `down` and a new
`up` do it.

If the budget of the day is spent, wait for midnight UTC, or raise the limit: it is the number behind the prices in the line
`bind` of `lab/site.yaml` in the directory of the try. Change nothing else there once a case was measured.

One round is enough for a row. `--rounds 2` or `--rounds 3` adds to the rounds that are there, and shows how much the answers of
your model differ from round to round. It does not make the range of places narrower, since the six questions are the same.

## 4. Read the file and share it

`run` ends with the path of the file and with a link. **Nothing was sent, and no program of ours sends it.** Read the file
first: what is in a public pull request cannot be taken back.

| In the file | Never in the file |
|---|---|
| The day, the version of the platform by its commit and image, the case set and the grader | The address and the key of your server, and the id by which it knows the model |
| The name that you gave, who serves the model, the quantisation and the thinking if you gave them, the tokens that the model takes and answers, the answer format, and whether `--extra` was there | What `--extra` holds, any text that the model wrote or read, and the records of the runs |
| For each run its case, how it ended, whether it ended by itself, and the calls and tokens that it took | Why a run was not measured, and names, paths and addresses of your machine |
| How many runs were not measured | |

The name and the quantisation are the two texts of your own. The other files in the directory, `records.jsonl` and
`results.jsonl`, hold what the model read and wrote. Keep them to yourself.

To share it, open the link, paste the whole file as it is and open the pull request. The site of GitHub makes the copy of
the repository that it needs. **The pull request shows your account on GitHub, and the commit carries the name and the
e-mail address of that account for good.** The setting "Keep my email addresses private" of GitHub puts another address in
its place: set it before. The link has this form, and holds nothing else of the result:

```text
https://github.com/mutex-solutions/aiops-platform/new/main?filename=lab/board/results/<version>/<name>-<day>-<8 letters or digits>.json
```

`run` has made the check of the file already. The same one runs on the pull request, but for a first contribution GitHub may
wait until a maintainer lets it start, so seeing no check for a while says nothing of your file. It wants
the file byte for byte as `run` wrote it, so do not change it by hand. Then a maintainer looks at the pull request and merges
it, and the row is on the page after that. Another result of the same model is one more file and one more row.

## 5. Take it away

```sh
aiops-platform/lab/run/live/short.sh down --dir "$HOME/aiops-try"
```

This removes the site, the cluster and the sign-in service, also where `up` ended early. The records, the results and the
file to share stay in the directory until you delete it.

## A warning

**Use this site for the try and for nothing else.** It is new and empty, and it should stay so: add no server and no cluster
of yours to it. A hosted model receives what the tools of the platform read, such as log lines, names and events. Here all
of that is of the made-up shop. To watch something real, [install a site](install/self-host-full.md) and choose its model with
that in mind.
