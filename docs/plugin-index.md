# The plugin index of the project

The index says where the artifact of `<id>@<version>` is. It gives an artifact no trust: a site still verifies the signature of the publisher, locks
the digest and runs the gate. No site reads an index until an operator adds one.

The entries are in [aiops-plugin-index](https://github.com/mutex-solutions/aiops-plugin-index), one file for each plugin. This repository composes them
into one document, signs it with the release key and publishes it. Why it is so: [ADR-067](adr/ADR-067-s6a-scope.md), the note of 2026-12-29 on the
publishing of the project index.

The first document comes after release 0.2.0. Until then the address below answers 404.

## Use it

```sh
aiopsctl index add project https://raw.githubusercontent.com/mutex-solutions/aiops-platform/plugin-index/index.json --key release --ids 'contrib/*'
aiopsctl plugin search disk --index project
aiopsctl plugin inspect contrib/pack-host-disk --index project
aiopsctl plugin install contrib/pack-host-disk@0.1.0 --index project --profile <profile>
```

- `--key release` is the key that `aiopsctl` of a release carries. There is no key to download.
- `--ids` is what the index may list for your site. The packs of `contrib/` need no more: the same key signed them. For the plugins of another
  publisher name its ids too, as `--ids 'contrib/*,acme/*'`, and say that you trust its key: `aiopsctl trust add acme.pub --ids 'acme/*'`.
- The site needs https to `raw.githubusercontent.com`, and to the registry that has the artifact. A site without that way out installs a pack from
  `packs-<version>.tar.gz` of a release.

| `aiopsctl` says | What it is |
|---|---|
| the signature does not verify | In the first five minutes after a publication one file of the two may be the old one. Try again. If it stays, tell us as [SECURITY.md](../SECURITY.md) says |
| the document has expired | Nobody published in time. What is installed goes on running. An artifact installs by its `oci://` reference meanwhile |
| the serial is lower than one seen before | An older document is served again. Tell us as SECURITY.md says |
| the version was taken down | The reason stands beside it. Look at the entry before you go on with that version |

## Publish it (maintainers)

The workflow [Plugin index](../.github/workflows/plugin-index.yml) makes a candidate on the 1st and the 15th of each month, and by hand. A document lasts
45 days, so the index stays in use when one approval is missed. Two in a row let it lapse, about two weeks after the second.

1. For what cannot wait, as a version that is taken down: merge the entry in aiops-plugin-index, then start the workflow. A merge alone publishes nothing.
2. Open the run. It has to be of the branch `main`, as the head of its page says: whoever may push a branch can start a workflow of this name from there, with
   another content. Reject any other. Then read the page of the job **review**: what changes in words, what the composition found, and the whole difference to the last
   document. Ask of each new version who reviewed its entry, and of each taken down version whether its reason is right. On a day without changes the
   serial, the end and the dates of `compat` are all that differ.
3. Approve the environment `release` for that run. The job **publish** signs the document with the SHA-256 of that page, or nothing. The two files are then one
   commit on the branch `plugin-index`, and each site has them after five minutes.
4. If it is wrong, reject it, repair the entry and start the workflow again. A new run ends one that still waits.

| What you see | What to do |
|---|---|
| An issue "The plugin index needs a publication" | Start the workflow and approve it. The issue closes itself on the next day |
| The candidate has to expire between 28 and 46 days from now | It waited too long for its approval, or `lifetime` in `index.yaml` of the entries is not 1080h. Start the workflow again, or repair that first |
| There is no branch `plugin-index` | Do not start with `first`. Put the branch back at its last commit, from a clone or from the activity of the repository. A serial that starts again locks out every site that saw a higher one |
| The branch does not verify, or an older document was put back | Somebody else wrote to it. Find out who. Then put the branch back at the last commit of the workflow, for which the ruleset has to be lifted for a moment |
| The changes or the findings do not fit on the page | Take some entries out of `main` of aiops-plugin-index and publish them in a second run |
| The document lapsed | Publish as always: the next one follows a document that ended too |

`first` is for the first document alone, after release 0.2.0. Until then the runs of the 1st and the 15th fail and say that there is no branch.

With each release, its `packs.json` has the address and the digests of the packs of `contrib/`: open a pull request with their entries in aiops-plugin-index once the release
is out. The tools need nothing: a run takes `aiopsctl` and the manifests of the newest stable release and of the minor before, and checks them against [release.pub](release.pub).

If the release key is lost or stolen, the index is the smaller part of it: the key signs releases and the packs of `contrib/` too. Reject every run that waits, and go on as for a release.

## Run one of your own

[`templates/index`](../templates/index/README.md) is the skeleton of an index with a key of its own. It needs `aiopsctl` and nothing of this page.
