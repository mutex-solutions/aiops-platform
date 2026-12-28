# SPDX-License-Identifier: Apache-2.0
"""The signing key of a release's update check (docs/update-check.md; ADR-069 decisions 12 to 15).

    python3 -I scripts/release/update_check_key.py derive <tag> <file>
    python3 -I scripts/release/update_check_key.py check <tag> <work>

Each version has its own key: HMAC-SHA256(the master key, the version without its v). A wrong master key is not found
here: the key that is made with it and the server that has it agree.

derive writes the key of the tag to the file, as 64 hexadecimal characters, hides it in the log and names the file in the
step output "file". The master key is UPDATE_CHECK_MASTER, a secret of the environment release that this command alone
reads, and it starts no program. Without it: a warning, also on the page of the run, and no file.

check is for prepare.sh, on its directory and before it signs the sums. AIOPS_RELEASE_UPDATE_KEY names the file of
derive. Each server, as its image has it, must sign as the version of the tag with that key, and the key may be readable
in no file, as bytes, hexadecimal or base64. Without the variable each server must say that it has no key.
"""

import base64
import gzip
import hashlib
import hmac
import json
import os
import subprocess
import sys
import tarfile
import tempfile
import zipfile
from pathlib import Path

IMAGES = ("aiops", "aiops-contrib")
# In every server. A search that does not find it is blind.
CONTROL = b"https://updates.mutex.solutions/v1/aiops-platform/check"


def derive(tag, file):
    version, master = tag.removeprefix("v"), os.environ.get("UPDATE_CHECK_MASTER", "").strip()
    if not master:
        said = (f"No secret UPDATE_CHECK_MASTER in the environment release: the servers of {version} never ask for a newer "
                "version and are not counted. Everything else of the release is as always.")
        print(f"::warning title=This release has no update check::{said}")
        with open(os.environ.get("GITHUB_STEP_SUMMARY") or os.devnull, "a", encoding="utf-8") as page:
            page.write(f"## This release has no update check\n\n{said}\n")
        return
    key = hmac.new(master.encode(), version.encode(), hashlib.sha256).hexdigest()
    print(f"::add-mask::{key}")
    path = Path(file)
    path.touch(mode=0o600)
    path.write_text(key, encoding="utf-8")
    with open(os.environ.get("GITHUB_OUTPUT") or os.devnull, "a", encoding="utf-8") as output:
        output.write(f"file={path}\n")


def forms(key):
    """Return every way to write the key that anybody would try first, by what it is."""
    text = key.hex().encode()
    found = {"the key as bytes": key, "the key in hexadecimal": text, "the key in capital hexadecimal": text.upper()}
    for what, value in (("", key), (" of its hexadecimal", text)):
        found[f"the key in base64{what}"] = base64.b64encode(value).rstrip(b"=")
        found[f"the key in URL base64{what}"] = base64.urlsafe_b64encode(value).rstrip(b"=")
    return found


def server(image):
    """Return the file of the layer of the server image in an OCI layout, and the program in it."""
    def blob(d):
        return image / "blobs" / "sha256" / d["digest"].removeprefix("sha256:")
    [latest] = [m for m in json.loads((image / "index.json").read_bytes())["manifests"]
                if m.get("annotations", {}).get("org.opencontainers.image.ref.name") == "latest"]
    [layer] = json.loads(blob(latest).read_bytes())["layers"]
    with tarfile.open(blob(layer)) as tar:
        return blob(layer), tar.extractfile("aiops").read()


def signs(program, version, key):
    """Return what is wrong with the example that `aiops update-check` prints."""
    with tempfile.TemporaryDirectory() as directory:
        path = Path(directory) / "aiops"
        path.write_bytes(program)
        path.chmod(0o755)
        said = subprocess.run([path, "update-check"], env={}, check=True, stdout=subprocess.PIPE, text=True).stdout
    print(said)
    got = dict(line.split(": ", 1) for line in said.splitlines() if ": " in line)
    if not key:
        return [] if got.get("signing key") == "absent" else ["it must have no signing key"]
    found = []
    if got.get("version") != version or got.get("X-Client-Version") != version:
        found.append("its update check would send another version than the tag")
    message = ":".join(got.get(name, "") for name in ("X-Client-Session", "X-Request-Time", "X-Request-Id"))
    want = hmac.new(key, message.encode(), hashlib.sha256).hexdigest()
    if got.get("signing key") != "present" or not hmac.compare_digest(want, got.get("X-Request-Token", "")):
        found.append("it does not sign with the key of this release")
    return found


def contents(path):
    """Yield the file, and what is in it if it is compressed. A tar shows its files as they are, and what the release
    packs twice, such as the modules, lies in another directory packed once."""
    with open(path, "rb") as f:
        head = f.read(4)
        f.seek(0)
        yield f
    if head.startswith(b"\x1f\x8b"):
        with gzip.open(path) as f:
            yield f
    elif head == b"PK\x03\x04":
        with zipfile.ZipFile(path) as z:
            for name in z.namelist():
                with z.open(name) as f:
                    yield f


def holds(path, needles):
    """Return the names of the needles that the file holds."""
    names = set()
    for f in contents(path):
        tail = b""
        while part := f.read(1 << 24):
            part = tail + part
            names.update(name for name, value in needles.items() if value in part)
            tail = part[-128:]  # longer than any needle
    return names


def check(tag, work):
    version, file = tag.removeprefix("v"), os.environ.get("AIOPS_RELEASE_UPDATE_KEY")
    key = bytes.fromhex(Path(file).read_text(encoding="utf-8")) if file else None
    problems, unseen = [], set()
    for name in IMAGES:
        layer, program = server(work / "images" / name / "image")
        problems += [f"the server of {name}: {what}" for what in signs(program, version, key)]
        unseen |= {layer, work / "files" / f"{name}-image-{version}.tar.gz"}
    if not key:
        return problems
    needles = {**forms(key), "": CONTROL}
    for path in sorted(work.rglob("*")):
        # What the build was made from: the module cache and the toolchain.
        if path.relative_to(work).parts[0] in ("gomod", "cache") or not path.is_file():
            continue
        names = holds(path, needles)
        if "" in names:
            unseen.discard(path)
        problems += [f"{what} is readable in {path.relative_to(work)}" for what in sorted(names - {""})]
    return problems + [f"the search did not find the address of the update check in {path.relative_to(work)}: it proves nothing"
                       for path in sorted(unseen)]


if __name__ == "__main__":
    match sys.argv[1:]:
        case ["derive", tag, file]:
            derive(tag, file)
        case ["check", tag, work]:
            problems = check(tag, Path(work))
            for problem in problems:
                print(f"::error::{problem}")
            sys.exit(1 if problems else 0)
        case _:
            sys.exit(__doc__)
