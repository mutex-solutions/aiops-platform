#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The change log. A pull request writes its entry as a file of its own, docs/changelog.d/<slug>.md, so that two
pull requests never meet in CHANGELOG.md; the release joins them.

  changelog.py check            every fragment parses; on a pull request (EVENT_NAME, PR_AUTHOR; in a checkout of
                                the merge commit) a change to the product adds one
  changelog.py join X.Y.Z DATE  in the pull request of a release: the fragments become the section of CHANGELOG.md
                                and, where there is none, a first docs/release-notes-X.Y.Z.md; they are deleted
  changelog.py test             checks itself
"""
import os
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
FRAGMENTS = "docs/changelog.d"
SECTIONS = ("Upgrade notes", "Added", "Changed", "Fixed", "Security")
# A change of these alone needs no entry: nothing of it is in what a site runs. Markdown is named at the root and as
# README, since the server embeds the personas and the runbooks of dist/.
NO_ENTRY = re.compile(r"(\.github|docs|test|lab|tools|scripts)/.*|(.*/)?(testdata/.*|README\.md)|.*_test\.go|[^/]*\.md|Makefile|\.git.*|LICENSE|NOTICE")


def parse(text, where):
    """{section: entries} of a fragment; ValueError says what is wrong."""
    out, name, code = {}, None, False
    for line in text.split("\n"):
        if line.lstrip().startswith("```"):
            code = not code
        if line.startswith("#") and not code:
            name = line[4:].strip() if line.startswith("### ") else None
            if name not in SECTIONS or name in out:
                raise ValueError(f"{where}: {line!r}; use each of these once at most: " + ", ".join("### " + s for s in SECTIONS))
            out[name] = []
        elif name:
            out[name].append(line)
        elif line.strip():
            raise ValueError(f"{where}: text before the first heading, one of: " + ", ".join("### " + s for s in SECTIONS))
    out = {k: "\n".join(v).strip("\n") for k, v in out.items()}
    if code:
        raise ValueError(f"{where}: a block of code has no end")
    if not out or not all(v.strip() for v in out.values()):
        raise ValueError(f"{where}: needs a heading, and an entry under each heading")
    return out


def is_fragment(path):
    """True for what join reads: a .md of the directory itself, but its README."""
    where, _, name = path.rpartition("/")
    return where == FRAGMENTS and name.endswith(".md") and name != "README.md"


def fragments():
    return sorted(p for p in (ROOT / FRAGMENTS).iterdir() if is_fragment(f"{FRAGMENTS}/{p.name}"))


def missing(changed, author):
    """True when the paths, {path: git status}, need a fragment and add none."""
    if author.endswith("[bot]") or "CHANGELOG.md" in changed:
        return False
    if any(is_fragment(p) and s != "D" for p, s in changed.items()):
        return False
    return any(not NO_ENTRY.fullmatch(p) for p in changed)


def check():
    for p in fragments():
        parse(p.read_text(encoding="utf-8"), p.name)
    # A merge group checks the combined fragments, not whether each PR supplied one.
    if os.environ.get("EVENT_NAME") != "pull_request":
        return
    out = subprocess.run(["git", "diff", "--name-status", "--no-renames", "-z", "HEAD^1", "HEAD"],
                         check=True, capture_output=True, text=True, cwd=ROOT).stdout.split("\0")
    if missing(dict(zip(out[1::2], out[0::2])), os.environ.get("PR_AUTHOR", "")):
        sys.exit(f"this changes the product: add {FRAGMENTS}/<slug>.md (CONTRIBUTING.md, \"The change log\")")


def section(parts):
    """The joined body of the fragments, sections in their order."""
    return "\n\n".join(f"### {s}\n\n" + "\n".join(p[s] for p in parts if s in p) for s in SECTIONS if any(s in p for p in parts))


def join(version, date):
    if not re.fullmatch(r"\d+\.\d+\.\d+", version) or not re.fullmatch(r"\d{4}-\d{2}-\d{2}", date):
        sys.exit("usage: changelog.py join X.Y.Z YYYY-MM-DD")
    files = fragments()
    if not files:
        sys.exit(f"there is no fragment in {FRAGMENTS}")
    body = section([parse(p.read_text(encoding="utf-8"), p.name) for p in files])
    log = ROOT / "CHANGELOG.md"
    head, mark, rest = log.read_text(encoding="utf-8").partition("\n## ")
    if f"## [{version}]" in mark + rest:
        sys.exit(f"CHANGELOG.md has {version} already")
    log.write_text(f"{head}\n## [{version}] - {date}\n\n{body}\n" + (mark + rest if mark else ""), encoding="utf-8")
    notes = ROOT / f"docs/release-notes-{version}.md"
    if not notes.exists():
        notes.write_text(f"# aiops-platform {version}\n\n{body}\n", encoding="utf-8")
    for p in files:
        p.unlink()


def test():
    a = parse("### Fixed\n\n- one\n", "a")
    b = parse("### Added\n\n- two\n\n### Fixed\n\n- three\n", "b")
    assert section([a, b]) == "### Added\n\n- two\n\n### Fixed\n\n- one\n- three"
    for bad in ("", "- x\n", "### Other\n- x\n", "### Fixed\n", "### Fixed\n- x\n### Fixed\n- y\n", "### Fixed\n- x\n```sh\ny\n"):
        try:
            parse(bad, "bad")
        except ValueError:
            continue
        raise AssertionError(bad)
    code = "- stop it\n```sh\n# stop the server first\n```"
    assert parse(f"### Upgrade notes\n{code}\n", "code") == {"Upgrade notes": code}
    assert missing({"plugins/x/a.go": "M"}, "someone")
    for name in ("README.md", "x.txt", "router/x.md"):
        assert missing({"plugins/x/a.go": "M", f"{FRAGMENTS}/{name}": "A"}, "someone"), name
    assert missing({"plugins/x/a.go": "M", FRAGMENTS + "/x.md": "D"}, "someone")
    assert missing({"dist/bundles/x/personas/incident.md": "M"}, "someone")
    assert not missing({"plugins/x/a.go": "M", FRAGMENTS + "/x.md": "A"}, "someone")
    assert missing({"go.mod": "M"}, "someone")
    assert not missing({"go.mod": "M"}, "dependabot[bot]")
    assert not missing({"test/a/b.go": "M", "sdk/x_test.go": "A", "README.md": "M", "contrib/x/README.md": "M"}, "someone")


if __name__ == "__main__":
    args = sys.argv[1:]
    if args == ["check"]:
        check()
    elif args == ["test"]:
        test()
    elif len(args) == 3 and args[0] == "join":
        join(args[1], args[2])
    else:
        sys.exit(__doc__)
