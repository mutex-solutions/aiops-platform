# SPDX-License-Identifier: Apache-2.0
"""Prepare, publish and watch the project plugin index.

Entries come from mutex-solutions/aiops-plugin-index, whose files are read and never run. What is published is one
commit on the branch plugin-index of this repository (docs/plugin-index.md; ADR-067, the note of 2026-12-29).

    python3 -I scripts/release/plugin_index.py tools DIR
    python3 -I scripts/release/plugin_index.py before DIR first|next|any
    python3 -I scripts/release/plugin_index.py compose REPO DIR [--check]
    python3 -I scripts/release/plugin_index.py review DIR COMMIT
    python3 -I scripts/release/plugin_index.py sign DIR SHA256
    python3 -I scripts/release/plugin_index.py push DIR
    python3 -I scripts/release/plugin_index.py watch [--wait SECONDS]
"""

import base64
import difflib
import hashlib
import html
import http.client
import json
import math
import os
import re
import secrets
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import unicodedata
import urllib.error
import urllib.parse
import urllib.request
from datetime import UTC, datetime, timedelta
from pathlib import Path

NAME = "project"
BRANCH = "plugin-index"
PLATFORM = "mutex-solutions/aiops-platform"
REMOTE = os.environ.get("AIOPS_INDEX_REMOTE", f"https://github.com/{PLATFORM}")
ADDRESS = os.environ.get("AIOPS_INDEX_ADDRESS", f"https://raw.githubusercontent.com/{PLATFORM}/{BRANCH}/index.json")
PUBLIC_KEY = Path(__file__).resolve().parents[2] / "docs/release.pub"
REF = f"refs/heads/{BRANCH}"
INDEX, LAST, SUFFIX = "index.json", "last.json", ".sigstore.json"
MAX_DOCUMENT, MAX_BUNDLE = 16 << 20, 64 << 10
MAX_PAGE, MAX_WORD = 900 << 10, 300  # a summary of a step holds 1 MiB
VERSION = re.compile(r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)")
COMMIT_ID = re.compile(r"[0-9a-f]{40}")
DIGEST = re.compile(r"sha256:[0-9a-f]{64}")
EXPIRES = re.compile(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-][0-9]{2}:[0-9]{2})")


class Refused(Exception):
    pass


def environment(*names):
    return {name: os.environ[name] for name in names if name in os.environ}


def show(data, stream):
    # The runner takes a line that begins with :: as a command, and a program repeats what a publisher wrote.
    if data and os.environ.get("GITHUB_ACTIONS") == "true":
        token = secrets.token_hex(16).encode()
        data = b"::stop-commands::" + token + b"\n" + data + b"\n::" + token + b"::\n"
    stream.flush()
    stream.buffer.write(data)
    stream.flush()


def run(args, problem, *, env=None, data=None):
    result = subprocess.run(args, input=data, capture_output=True, env=env)
    if result.returncode:
        show(result.stderr, sys.stderr)
        raise Refused(problem)
    return result.stdout


def bounded(stream, limit, problem):
    data = stream.read(limit + 1)
    if len(data) > limit:
        raise Refused(problem)
    return data


def read(path, limit, problem):
    with path.open("rb") as stream:
        return bounded(stream, limit, problem)


def object_fields(pairs):
    fields = dict(pairs)
    if len(fields) != len(pairs):
        raise ValueError("duplicate JSON field")
    return fields


def verify(document, signature):
    read(document, MAX_DOCUMENT, "the document is larger than 16 MiB")
    problem = "the signature does not verify with the release key"
    try:
        bundle = json.loads(read(signature, MAX_BUNDLE, problem), object_pairs_hook=object_fields)
        encoded = bundle["messageSignature"]["signature"]
        raw = base64.b64decode(encoded, validate=True)
        if not raw or base64.b64encode(raw).decode("ascii") != encoded:
            raise ValueError
    except (ValueError, KeyError, TypeError, RecursionError) as exc:
        raise Refused(problem) from exc
    with tempfile.TemporaryDirectory() as tmp:
        path = Path(tmp) / "signature"
        path.write_bytes(raw)
        run(["openssl", "dgst", "-sha256", "-verify", PUBLIC_KEY, "-signature", path, document], problem,
            env=environment("PATH", "HOME", "TMPDIR", "LANG"))


def verify_bytes(data, bundle):
    with tempfile.TemporaryDirectory() as tmp:
        path, signature = Path(tmp) / INDEX, Path(tmp) / (INDEX + SUFFIX)
        path.write_bytes(data)
        signature.write_bytes(bundle)
        verify(path, signature)


def asset_sums(sums, names):
    verify(sums, sums.with_name(sums.name + SUFFIX))
    listed = {name.encode(): [] for name in names}
    for line in sums.read_bytes().splitlines():
        match = re.fullmatch(rb"([0-9a-f]{64}) [ *](.+)", line)
        if match is None:
            raise Refused("SHA256SUMS has a malformed line")
        if match[2] in listed:
            listed[match[2]].append(match[1].decode("ascii"))
    for name in names:
        with (sums.parent / name).open("rb") as file:
            if listed[name.encode()] != [hashlib.file_digest(file, "sha256").hexdigest()]:
                raise Refused(f"{name} does not match exactly one line in SHA256SUMS")


def tools(work):
    (work / "aiopsctl").unlink(missing_ok=True)
    releases = work / "releases"
    if releases.is_symlink():
        raise Refused("releases must not be a symbolic link")
    releases.mkdir(exist_ok=True)
    for file in releases.glob("*.yaml"):
        if VERSION.fullmatch(file.stem):
            file.unlink()
    rows = json.loads(run(["gh", "release", "list", "--repo", PLATFORM, "--exclude-drafts", "--exclude-pre-releases",
                           "--limit", "100", "--json", "tagName"], "the releases could not be listed"))
    versions = sorted({tuple(map(int, m.groups())): m[0] for row in rows
                       if row["tagName"].startswith("v") and (m := VERSION.fullmatch(row["tagName"][1:]))}.items(), reverse=True)
    if not versions:
        raise Refused("there is no stable release")
    newest = versions[0]
    older = next((item for item in versions if item[0][:2] != newest[0][:2]), None)
    with tempfile.TemporaryDirectory(dir=work) as tmp:
        staging = Path(tmp)
        manifests = []
        for _, version in (newest, older) if older else (newest,):
            dist = f"aiops-dist-{version}.yaml"
            archive = f"aiopsctl-{version}-linux-amd64.tar.gz" if version == newest[1] else None
            assets = [dist] + ([archive] if archive else [])
            download = staging / version
            download.mkdir()
            cmd = ["gh", "release", "download", f"v{version}", "--repo", PLATFORM, "--dir", download]
            for name in ["SHA256SUMS", "SHA256SUMS" + SUFFIX, *assets]:
                cmd.extend(("--pattern", name))
            run(cmd, f"release v{version} could not be downloaded")
            asset_sums(download / "SHA256SUMS", assets)
            manifests.append((download / dist, releases / f"{version}.yaml"))
            if archive:
                with tarfile.open(download / archive, "r:gz") as tar:
                    members = [m for m in tar if m.name == "aiopsctl/aiopsctl"]
                    if len(members) != 1 or not members[0].isreg():
                        raise Refused("the release archive does not hold one regular aiopsctl/aiopsctl")
                    with tar.extractfile(members[0]) as source, (staging / "aiopsctl").open("wb") as binary:
                        shutil.copyfileobj(source, binary)
        for source, target in manifests:
            source.replace(target)
        (staging / "aiopsctl").chmod(0o755)
        (staging / "aiopsctl").replace(work / "aiopsctl")


def git(args, problem, *, repo=None, pushing=False, data=None):
    env = environment("PATH", "HOME", "TMPDIR", "LANG")
    env.update(GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull, GIT_TERMINAL_PROMPT="0")
    cmd = ["git", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false", "-c", "push.gpgSign=false"]
    if repo is not None:
        cmd.extend(("--git-dir", repo))
    if pushing and REMOTE.startswith("https://"):
        env.update(environment("GH_TOKEN"))
        cmd.extend(("-c", "credential.helper=", "-c", "credential.helper=!gh auth git-credential"))
    return run([*cmd, *args], problem, env=env, data=data)


def blob(repo, commit, suffix, limit):
    path = f"{commit}:{INDEX}{suffix}"
    problem = f"the plugin-index commit does not hold {INDEX}{suffix}"
    if int(git(["cat-file", "-s", path], problem, repo=repo)) > limit:
        raise Refused(f"the published {INDEX}{suffix} is too large")
    return git(["cat-file", "blob", path], problem, repo=repo)


def counts_up(repo, head):
    # An older pair still verifies. Whoever puts one back adds a commit, whose serial does not follow. The whole branch is
    # read, since a few old pairs in a row would follow one another.
    serial = None
    for line in git(["rev-list", "--parents", head], "the plugin-index branch could not be read", repo=repo).decode("ascii").splitlines():
        commit, *parents = line.split(" ")
        found = document(blob(repo, commit, "", MAX_DOCUMENT))[0]["serial"]
        if serial not in (None, found + 1) or len(parents) > 1 or not parents and found != 1:
            raise Refused("the serials on the plugin-index branch do not count up by one from 1: an older document was put back")
        serial = found


def before(work, mode):
    for name in (LAST, LAST + SUFFIX, "parent"):
        (work / name).unlink(missing_ok=True)
    refs = git(["ls-remote", "--heads", "--", REMOTE, REF], "the plugin-index remote did not answer")
    if not refs:
        if mode == "next":
            raise Refused("a serial that starts again locks every site out; only a person who starts the workflow with first "
                          "publishes the first one")
    elif mode == "first":
        raise Refused("the plugin-index branch is already there")
    repo = work / "git"
    if repo.exists():
        shutil.rmtree(repo)  # its config would choose where git fetches and pushes
    git(["init", "--quiet", "--bare", "--template=", repo], "the bare repository could not be initialized")
    if not refs:
        return
    found = re.fullmatch(rb"([0-9a-f]{40})\t" + REF.encode() + rb"\n", refs)
    if found is None:
        raise Refused("the plugin-index remote did not name one commit")
    parent = found[1].decode("ascii")
    git(["fetch", "--quiet", "--no-tags", "--", REMOTE, REF], "the plugin-index branch could not be fetched", repo=repo)
    if git(["rev-parse", "--verify", "FETCH_HEAD^{commit}"], "the branch does not name a commit", repo=repo).strip() != found[1]:
        raise Refused("the plugin-index branch moved while it was fetched")
    data, bundle = blob(repo, parent, "", MAX_DOCUMENT), blob(repo, parent, SUFFIX, MAX_BUNDLE)
    verify_bytes(data, bundle)
    counts_up(repo, parent)
    (work / LAST).write_bytes(data)
    (work / (LAST + SUFFIX)).write_bytes(bundle)
    (work / "parent").write_text(parent + "\n", encoding="ascii")


def compose(repo, work, check):
    plugins = repo / "plugins"
    if plugins.is_symlink():
        raise Refused("plugins must not be a symbolic link")
    plugins.mkdir(exist_ok=True)
    cmd = [work / "aiopsctl", "index", "compose", repo]
    cmd.extend(["--check"] if check else ["--out", work / INDEX])
    if (work / LAST).is_file():
        cmd.extend(("--previous", work / LAST, "--key", "release"))
    for manifest in sorted((work / "releases").glob("*.yaml")):
        if VERSION.fullmatch(manifest.stem):
            cmd.extend(("--against", f"{manifest.stem}={manifest}"))
    env = environment("PATH", "HOME", "TMPDIR", "LANG", "DOCKER_HOST", "AIOPS_TEST_DSN")
    env["AIOPS_HOME"] = str(work / "home")
    result = subprocess.run(cmd, capture_output=True, env=env)
    said = result.stdout + result.stderr
    show(said, sys.stdout)  # one stream, whose order the runner keeps
    (work / "findings.txt").write_bytes(said)
    if result.returncode:
        return result.returncode if result.returncode > 0 else 1
    if any(b" scenario is not evaluated:" in line for line in result.stderr.splitlines()):
        if not check:
            (work / INDEX).unlink(missing_ok=True)
        raise Refused("a pack's scenario must run before publication")
    return 0


def document(data, *, exact=False):
    problem = "it is no document of the index"
    try:
        doc = json.loads(data.decode("utf-8"), object_pairs_hook=object_fields)
        if doc["name"] != NAME:
            raise Refused("the document does not name the project index")
        version = doc["indexVersion"]
        if exact and version != "1.0":
            raise Refused("the candidate indexVersion must be 1.0")
        minor = re.fullmatch(r"1\.(0|[1-9][0-9]{0,4})", version)
        if not minor or int(minor[1]) > 65535 or type(doc["serial"]) is not int or not 0 < doc["serial"] < 1 << 64:
            raise ValueError
        expires = doc["expires"]
        if not EXPIRES.fullmatch(expires):
            raise ValueError
        plugins = keyed(doc["plugins"], "id")
        for plugin in plugins.values():
            versions = keyed(plugin["versions"], "version")
            for version in versions.values():
                artifact_digest(version)
                if not DIGEST.fullmatch(version["manifestDigest"]):
                    raise ValueError
        return doc, datetime.fromisoformat(expires).astimezone(UTC), plugins
    except (KeyError, TypeError, ValueError, OverflowError, RecursionError) as exc:
        raise Refused(problem) from exc


def keyed(rows, key):
    if not isinstance(rows, list):
        raise ValueError
    found = {}
    for row in rows:
        value = row[key]
        if not isinstance(value, str) or not value or value in found:
            raise ValueError
        found[value] = row
    return found


def artifact_digest(version):
    at, _, digest = version["artifact"].partition("@")
    if not at.startswith("oci://") or not DIGEST.fullmatch(digest):
        raise ValueError
    return digest


def verdicts(version):
    # Each composition checks the newest version again, so the time alone is no change.
    return [(c["release"], c["status"]) for c in version.get("compat", [])]


def fields(row, *apart):
    flat = {}
    for name, value in row.items():
        if name not in apart:
            flat |= {f"{name}.{k}": v for k, v in value.items()} if isinstance(value, dict) else {name: value}
    return flat


def changed(label, was, now, *apart):
    was, now = fields(was, *apart), fields(now, *apart)
    return [f"{label}: {name} changed" for name in sorted(was.keys() | now.keys()) if was.get(name) != now.get(name)]


def changes(before, after):
    out = []
    for name, plugin in before.items():
        if name not in after:
            raise Refused("a published plugin is gone")
        current = keyed(after[name]["versions"], "version")
        for version, was in keyed(plugin["versions"], "version").items():
            if version not in current:
                raise Refused("a published version is gone")
            now = current[version]
            if artifact_digest(was) != artifact_digest(now) or was["manifestDigest"] != now["manifestDigest"]:
                raise Refused("the digest of a published version changed")
    for name, plugin in after.items():
        old = before.get(name, {})
        former = keyed(old.get("versions", []), "version")
        if name not in before:
            out.append(f"New plugin {name}")
        if plugin.get("renamedTo") != old.get("renamedTo"):
            renamed = plugin.get("renamedTo")
            out.append(f"{name} renamed to {renamed}" if renamed else f"{name} no longer renamed")
        if old:
            out += changed(name, old, plugin, "versions", "renamedTo")
        for version, now in keyed(plugin["versions"], "version").items():
            label = f"{name}@{version}"
            was = former.get(version, {})
            at = now["artifact"].partition("@")[0]
            if not was:
                out.append(f"New version {label} at {at}")
            elif (before_at := was["artifact"].partition("@")[0]) != at:
                out += [f"{label}: artifact was at {before_at}", f"{label}: artifact is now at {at}"]
            if now.get("yanked") != was.get("yanked"):
                reason = now.get("yanked")
                out.append(f"{label} taken down: {reason}" if reason else f"{label} put back")
            if was:
                out += changed(label, was, now, "artifact", "yanked", "compat")
                if verdicts(was) != verdicts(now):
                    out.append(f"{label}: compat changed")
    return out


def judge(work, data):
    doc, expires, plugins = document(data, exact=True)
    try:
        old_data = read(work / LAST, MAX_DOCUMENT, "the last document is larger than 16 MiB")
    except FileNotFoundError:
        old_data = b""
        old, before = {}, {}
    else:
        old, _, before = document(old_data)
    serial = old.get("serial", 0)
    if doc["serial"] != serial + 1:
        raise Refused(f"the candidate serial must be {serial + 1}")
    # A document lasts 45 days. The next candidate comes after 17 at most, and until then this one may be approved.
    if not timedelta(days=28) <= expires - datetime.now(UTC) <= timedelta(days=46):
        raise Refused("the candidate must expire between 28 and 46 days from now")
    return doc, old, plugins, old_data, changes(before, plugins)


def visible(text):
    # Of what a font does not show, such as a mark that turns the direction of a line, the reader sees the code.
    return "".join(c if unicodedata.category(c) not in ("Cc", "Cf", "Cs", "Co", "Cn", "Zl", "Zp") else
                   f"\\u{ord(c):04x}" if ord(c) < 1 << 16 else f"\\U{ord(c):08x}" for c in text)


def one_line(word):
    text = json.dumps(word)[1:-1]
    return text if len(text) <= MAX_WORD else f"{text[:MAX_WORD]}... ({len(text) - MAX_WORD} characters more)"


def pre(title, lines, budget):
    heading, ending = f"\n### {title}\n\n<pre>\n", "</pre>\n"
    budget -= len(heading) + len(ending)
    parts, missing = [heading], 0
    for line in lines:
        escaped = html.escape(visible(line)).replace("`", "&#96;") + "\n"
        size = len(escaped.encode("utf-8"))
        if missing or size > budget:
            missing += 1
            continue
        parts.append(escaped)
        budget -= size
    return "".join([*parts, ending]), missing


def candidate(work):
    return read(work / INDEX, MAX_DOCUMENT, "the document is larger than 16 MiB")


def review(work, commit):
    if not COMMIT_ID.fullmatch(commit):
        raise Refused("the commit of the entries is not a commit id")
    data = candidate(work)
    doc, old, plugins, old_data, words = judge(work, data)
    sha = hashlib.sha256(data).hexdigest()
    versions = sum(len(p["versions"]) for p in plugins.values())
    old_end = f"`{old['expires']}`" if old else "none"
    page = (f"## Project plugin index candidate\n\n- SHA-256: `{sha}`\n- Serial: {old.get('serial', 0)} → {doc['serial']}\n"
            f"- Expires: {old_end} → `{doc['expires']}`\n- Plugins: {len(plugins)}; versions: {versions}\n")
    if (work / "parent").is_file():
        parent = (work / "parent").read_text(encoding="ascii").strip()
        if COMMIT_ID.fullmatch(parent):
            page += f"- Previous publication: [{parent}](https://github.com/{PLATFORM}/commit/{parent})\n"
    page += f"- Entries: [{commit}](https://github.com/mutex-solutions/aiops-plugin-index/commit/{commit})\n"
    findings = read(work / "findings.txt", MAX_PAGE, "the findings do not fit on the page").decode("utf-8", errors="replace")
    parts = ""
    for title, lines in (("Changes", map(one_line, words or ["none in the entries"])), ("Findings", findings.removesuffix("\n").split("\n"))):
        part, missing = pre(title, lines, MAX_PAGE - len((page + parts).encode()))
        if missing:
            raise Refused(f"{missing} lines of the part {title} do not fit on the page: publish fewer changes at once")
        parts += part
    diff = difflib.unified_diff(*(text.decode("utf-8").removesuffix("\n").split("\n") if text else [] for text in (old_data, data)),
                                fromfile=LAST, tofile=INDEX, lineterm="")
    part, missing = pre("Diff", diff, MAX_PAGE - len((page + parts).encode()) - 256)
    if missing:
        page += f"\n**The difference below is cut: {missing} lines are missing. The artifact `candidate` has the whole document.**\n"
    sys.stdout.buffer.write((page + parts + part).encode("utf-8"))
    if output := os.environ.get("GITHUB_OUTPUT"):
        with open(output, "a", encoding="utf-8") as file:
            file.write(f"sha256={sha}\n")


def sign(work, sha):
    target = work / (INDEX + SUFFIX)
    target.unlink(missing_ok=True)
    data = candidate(work)
    if hashlib.sha256(data).hexdigest() != sha:
        raise Refused("the candidate SHA-256 is not the one reviewed")
    judge(work, data)
    key = os.environ.get("RELEASE_KEY")
    env = environment("PATH", "HOME", "TMPDIR", "AIOPS_HOME", "AIOPS_KEY_PASSWORD")
    if not key or not env.get("AIOPS_KEY_PASSWORD"):
        raise Refused("the environment release holds no release key with a password")
    env["AIOPS_HOME"] = str(work / "home")
    # Sign a private copy of exactly the bytes that were reviewed.
    with tempfile.TemporaryDirectory(dir=work) as tmp:
        staging = Path(tmp)
        path = staging / "release.key"
        saved = staging / INDEX
        saved.write_bytes(data)
        with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w", encoding="utf-8") as file:
            file.write(key.rstrip("\n") + "\n")
        run([work / "aiopsctl", "index", "sign", saved, "--key", path], "the candidate could not be signed", env=env)
        signature = staging / (INDEX + SUFFIX)
        verify(saved, signature)
        if saved.read_bytes() != data or candidate(work) != data:
            raise Refused("the candidate changed while it was signed")
        signature.replace(target)


def push(work):
    data = candidate(work)
    bundle = read(work / (INDEX + SUFFIX), MAX_BUNDLE, "the signature is larger than 64 KiB")
    verify_bytes(data, bundle)
    doc, _, _ = document(data, exact=True)
    repo = work / "git"
    path = work / "parent"
    parent = path.read_text(encoding="ascii").strip() if path.exists() else ""
    if parent and not COMMIT_ID.fullmatch(parent):
        raise Refused("the parent is not a commit id")
    entries = []
    for name, blob in ((INDEX, data), (INDEX + SUFFIX, bundle)):
        oid = git(["hash-object", "-w", "--stdin"], f"could not store {name}", repo=repo, data=blob).strip()
        entries.append(b"100644 blob " + oid + b"\t" + name.encode("ascii") + b"\n")
    tree = git(["mktree"], "could not make the plugin-index tree", repo=repo, data=b"".join(entries)).strip().decode("ascii")
    cmd = ["-c", "user.name=plugin-index", "-c", "user.email=plugin-index@users.noreply.github.com",
           "commit-tree", tree, "-m", f"publish plugin index {doc['serial']}"]
    if parent:
        cmd.extend(("-p", parent))
    commit = git(cmd, "could not make the plugin-index commit", repo=repo).strip().decode("ascii")
    # The only update allowed is from the observed parent to its child, or from no branch to a root.
    problem = "could not push: the plugin-index branch changed or the remote refused the update"
    result = git(["push", "--porcelain", f"--force-with-lease={REF}:{parent}", "--", REMOTE, f"{commit}:{REF}"],
                 problem, repo=repo, pushing=True)
    if not any(line.startswith((b" \t", b"*\t")) for line in result.splitlines()):
        raise Refused(problem)


class SiteRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        before, after = urllib.parse.urlsplit(req.full_url), urllib.parse.urlsplit(newurl)
        if after.scheme != "https" and not (before.scheme == after.scheme == "http" and before.netloc == after.netloc):
            return None
        return super().redirect_request(req, fp, code, msg, headers, newurl)


def watch_once(tmp):
    path, signature = tmp / INDEX, tmp / (INDEX + SUFFIX)
    opener = urllib.request.build_opener(SiteRedirect())
    try:
        for file, address, limit, problem in ((path, ADDRESS, MAX_DOCUMENT, "it is no document of the index"),
                                             (signature, ADDRESS + SUFFIX, MAX_BUNDLE, "the signature does not verify")):
            with opener.open(address, timeout=30) as stream:
                if stream.status != 200:
                    return False, f"the address does not answer (HTTP {stream.status})"
                file.write_bytes(bounded(stream, limit, problem))
    except urllib.error.HTTPError as exc:
        return False, f"the address does not answer (HTTP {exc.code})"
    except (OSError, ValueError, http.client.HTTPException):
        return False, "the address does not answer"
    except Refused as exc:
        return False, str(exc)
    try:
        verify(path, signature)
    except (OSError, Refused):
        return False, "the signature does not verify"
    try:
        doc, expires, _ = document(path.read_bytes())
    except Refused:
        return False, "it is no document of the index"
    try:
        branch = directory(tmp / "branch")
        before(branch, "next")
    except Refused as exc:
        return False, str(exc)
    if (branch / LAST).read_bytes() != path.read_bytes():
        return False, "the address does not serve the last document of the branch plugin-index"
    left = expires - datetime.now(UTC)
    end = expires.isoformat().replace("+00:00", "Z")
    if left < timedelta(days=14):
        return False, f"it expires at {end}, which is in {left.days} days"
    return True, f"ok: serial {doc['serial']}, expires {end}"


def watch(wait):
    if not math.isfinite(wait) or wait < 0:
        raise Refused("the watch wait must be a non-negative number of seconds")
    with tempfile.TemporaryDirectory() as tmp:
        for attempt in range(3):
            if attempt:
                time.sleep(wait)
            ok, said = watch_once(Path(tmp))
            if ok:
                break
    print(said)
    return 0 if ok else 1


def directory(path):
    work = Path(path).resolve()
    work.mkdir(parents=True, exist_ok=True)
    return work


def main(args):
    match args:
        case ["tools", work]:
            tools(directory(work))
        case ["before", work, "first" | "next" | "any" as mode]:
            before(directory(work), mode)
        case ["compose", repo, work] | ["compose", repo, work, "--check"]:
            return compose(Path(repo).resolve(), directory(work), len(args) == 4)
        case ["review", work, commit]:
            review(directory(work), commit)
        case ["sign", work, sha]:
            sign(directory(work), sha)
        case ["push", work]:
            push(directory(work))
        case ["watch"]:
            return watch(200)
        case ["watch", "--wait", seconds]:
            return watch(float(seconds))
        case _:
            raise Refused("expected tools, before, compose, review, sign, push or watch; see the command list in plugin_index.py")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except Refused as exc:
        sys.exit(str(exc))
    except (OSError, ValueError, KeyError, TypeError, AttributeError, OverflowError, RecursionError, tarfile.TarError) as exc:
        sys.exit(f"the plugin index command could not read, write or run what it needs: {exc!r}")
