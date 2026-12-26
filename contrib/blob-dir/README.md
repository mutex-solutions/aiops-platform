# Blob directory

`contrib/blob-dir` keeps the objects of the platform as files in one directory of the host, for a
site of one process that runs no object store. It provides the definition `blob` 0.2.

An object is the file `aiops/<tenant>/<scope>/<key>`. A value is written beside the objects and
renamed into its place, so a reader sees the old one or the new one whole.

## Turning it on

The image `aiops-contrib` ships the row `blob-dir`, disabled, in each server profile that lists
`aiops-selfhost`. `blob` has one provider at a time, so the change of provider is a swap:

1. Make a directory that the server process may write, on a disk with a backup. In a container it
   is a mount. The row does not make it: one that did would take a disk that is not mounted for an
   empty store.
2. In the profile layer, name it, with both rows disabled:

       - {id: blob-s3, enabled: false}
       - {id: blob-dir, enabled: false, config: {dir: /srv/aiops-objects}}

3. `aiopsctl plugin enable blob-dir`. The two rows change in one generation. The command is refused
   while `Drained()` of the provider that runs is not true, that is, while its store holds an
   object.

To go back, disable both rows in the layer again and run `aiopsctl plugin enable blob-s3`.

## Config

| Field | Meaning |
|---|---|
| `dir` | The directory of the objects. Nothing else writes it |
| `maxObjectBytes` | The size of the largest object, which is held in memory whole. The default is 64 MiB |

## Limits

- One process writes the directory: the lock around a rename, a delete and a listing is a lock of
  the process. With more than one replica use a shared object store.
- Of a key `a` and a key `a/b` the second one is refused, as `blob` allows a store of paths.
