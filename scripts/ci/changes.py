#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Which jobs of ci.yml a pull request needs, the verdict of the required check over them, and its title.

  changes.py detect     prints tier=full|chart|docs for the job changes (EVENT_NAME; in a checkout of the merge commit)
  changes.py classify   the same for a list of paths on stdin, to try a change:
                        git diff --name-only --no-renames origin/main...HEAD | scripts/ci/changes.py classify
  changes.py gate       reads NEEDS, toJSON(needs) of the job gate, and fails unless each job passed, or was
                        skipped and the tier did not ask for it
  changes.py title      fails when the title of a pull request (EVENT_NAME, TITLE) cannot be a commit of main
  changes.py commits    fails when a commit of a pull request has a marker that skips CI, or, where FORK is true, no
                        sign-off of its author (ADR-050)
  changes.py test       checks itself

A push, a merge group, any doubt about the diff and any path outside the two smaller tiers run everything.
A merge group has no single pull request title or fork to check; those checks belong to the pull request.
"""
import json
import os
import re
import subprocess
import sys

# Documents and the files of the community. Tests of the jobs of ALWAYS read them, some every .md and .yml of the
# tree. Anything else under docs/, such as a key, runs everything, and so does the page whose values
# TestTheInstallPageNamesWhatThereIs renders in the job charts.
DOCUMENT = re.compile(
    r"(README|CONTRIBUTING|CODE_OF_CONDUCT|SECURITY|SUPPORT|CHANGELOG)\.md"
    r"|(?!docs/install/self-host-full\.md)docs/.*\.md|docs/images/.*\.(png|svg|gif)"
    r"|\.github/(ISSUE_TEMPLATE/[^/]+|pull_request_template\.md|CODEOWNERS|dependabot\.yml)"
)
# What the jobs of CHART_JOBS alone read, beside those of ALWAYS. The other files of the chart are not named, since
# the Compose install, the deployment archive or a test of aiopsctl reads them too, and neither is a new one.
CHART = re.compile(
    r"deploy/helm/aiops/(Chart\.yaml|values(\.src)?\.yaml|templates/(?!NOTES\.txt)[^/]+"
    r"|files/((metrics|profiles)-store\.yaml|(dashboards|rules)/.+))"
    r"|test/deploy/[^/]+_test\.go"
)
# TestTheGate holds these sets to the job conditions in ci.yml.
ALWAYS = {"hygiene", "test", "race", "race-long", "s1-suites", "oracle"}
CHART_JOBS = {"charts", "charts-install"}
# A pull request is squashed and its title is the commit. GitHub runs nothing for a commit with one of SKIPS.
TITLE = re.compile(r"(feat|fix|chore|test|refactor|docs|style|perf|build|ci|revert)(\([^()]+\))?!?: \S.*")
SKIPS = ("[skip ci]", "[ci skip]", "[no ci]", "[skip actions]", "[actions skip]")


def classify(paths):
    paths = [p for p in paths if p]
    if paths and all(DOCUMENT.fullmatch(p) for p in paths):
        return "docs"
    if paths and all(DOCUMENT.fullmatch(p) or CHART.fullmatch(p) for p in paths):
        return "chart"
    return "full"


def titled(title):
    return bool(TITLE.fullmatch(title)) and not any(s in title.lower() for s in SKIPS)


def unfit(commits, fork):
    """What is wrong with the commits, each its hash, the address of its author and its message."""
    bad = []
    for commit, author, message in commits:
        if any(s in message.lower() for s in SKIPS):
            bad.append(f"{commit}: the message has a marker that skips CI")
        signed = re.findall(r"(?m)^Signed-off-by: \S.* <([^<>]+)>\s*$", message)
        if fork and author.lower() not in (a.lower() for a in signed):
            bad.append(f"{commit}: no line \"Signed-off-by: Name <{author}>\"")
    return bad


def commits():
    # The checkout of a pull request is its merge into the base: the second parent is the head of the pull request.
    log = subprocess.run(["git", "log", "--no-merges", "-z", "--format=%h%n%ae%n%B", "HEAD^1..HEAD^2"], capture_output=True, check=True)
    return [c.split("\n", 2) for c in log.stdout.decode("utf-8", "replace").split("\0") if c]


def detect(event):
    if event != "pull_request":
        return "full"
    # The checkout of a pull request is its merge into the base, so the first parent is the base.
    diff = subprocess.run(["git", "diff", "--name-only", "--no-renames", "-z", "HEAD^1", "HEAD"], capture_output=True)
    if diff.returncode:
        return "full"
    return classify(diff.stdout.decode("utf-8", "replace").split("\0"))


def gate(needs):
    """The jobs that hold the pull request back; empty when it may be merged."""
    changes = needs.get("changes", {})
    tier = changes.get("outputs", {}).get("tier")
    if changes.get("result") != "success" or tier not in ("full", "chart", "docs"):
        return ["changes"]
    bad = []
    for job, n in needs.items():
        asked = tier == "full" or job in ALWAYS or (tier == "chart" and job in CHART_JOBS)
        if job != "changes" and not (n.get("result") == "success" or (n.get("result") == "skipped" and not asked)):
            bad.append(job)
    return sorted(bad)


def test():
    assert detect("push") == detect("merge_group") == "full"
    assert classify(["CONTRIBUTING.md", ".github/ISSUE_TEMPLATE/bug.yml", "docs/changelog.d/x.md"]) == "docs"
    assert classify(["docs/adr/ADR-001-x.md", "SECURITY.md"]) == "docs"
    chart = "deploy/helm/aiops/"
    for path in ("Chart.yaml", "templates/kernel.yaml", "values.yaml", "files/rules/host-basics.yaml", "files/dashboards/host.json"):
        assert classify([chart + path, "test/deploy/setup_test.go", "README.md"]) == "chart", path
    for path in ("go.mod", "docs/release.pub", ".github/workflows/ci.yml", "scripts/ci/changes.py", "x/README.md", "new-thing",
                 "docs/install/self-host-full.md", "deploy/helm/install-check.sh", "agent/chart/aiops-agent/values.yaml",
                 "test/internal/charts/charts.go", "test/deploy/new/x.go", chart + "charts/loki.tgz", chart + "new.sh",
                 chart + "connect.sh", chart + "secrets.sh", chart + "values-aiops-only.yaml", chart + "templates/NOTES.txt",
                 chart + "files/alert-rules.sh", chart + "files/platform-page-path.yaml"):
        assert classify(["README.md", "test/deploy/setup_test.go", path]) == "full", path
    assert classify([]) == "full"

    def needs(tier, **results):
        return {"changes": {"result": "success", "outputs": {"tier": tier}}, **{j: {"result": r} for j, r in results.items()}}

    assert gate(needs("docs", hygiene="success", race="success", builder="skipped")) == []
    assert gate(needs("docs", race="skipped")) == ["race"]
    assert gate(needs("docs", charts="skipped", **{"charts-install": "skipped"})) == []
    assert gate(needs("chart", charts="success", **{"charts-install": "success", "builder": "skipped"})) == []
    assert gate(needs("chart", charts="skipped", **{"charts-install": "skipped", "race": "skipped"})) == [
        "charts", "charts-install", "race"]
    assert gate(needs("full", builder="skipped")) == ["builder"]
    assert gate(needs("docs", builder="failure")) == ["builder"]
    assert gate(needs("none", hygiene="success")) == ["changes"]
    assert gate(needs("full", builder="cancelled")) == ["builder"]
    assert gate({"changes": {"result": "failure", "outputs": {}}}) == ["changes"]
    for title in ("fix(router): keep the last route", "feat!: x", "chore(deps): Bump a from 1 to 2"):
        assert titled(title), title
    signed = "fix: x\n\nSigned-off-by: Ann Lee <Ann@example.com>\n"
    assert unfit([["a1", "ann@example.com", signed]], True) == []
    assert unfit([["a1", "ann@example.com", "fix: x\n"]], False) == []
    assert len(unfit([["a1", "ann@example.com", "fix: x\n"], ["a2", "bob@example.com", signed]], True)) == 2
    assert len(unfit([["a1", "ann@example.com", "fix: x [Skip CI]\n"]], False)) == 1
    for title in ("Fix the router", "fix:x", "wip: x", "docs: repair a link [skip ci]", "docs: x [CI Skip]", "fix: a\nb"):
        assert not titled(title), title


def main(command):
    if command == "detect":
        print("tier=" + detect(os.environ.get("EVENT_NAME")))
    elif command == "classify":
        print("tier=" + classify(sys.stdin.read().splitlines()))
    elif command == "gate":
        needs = json.loads(os.environ["NEEDS"])
        for job, n in sorted(needs.items()):
            print(f"{job}: {n.get('result')}")
        bad = gate(needs)
        if bad:
            sys.exit("blocked by: " + ", ".join(bad))
    elif command == "title":
        title = os.environ.get("TITLE", "")
        if os.environ.get("EVENT_NAME") == "pull_request" and not titled(title):
            sys.exit(f"{title!r} becomes the commit on main: make it a Conventional Commit, such as \"fix(router): keep "
                     "the last route\", with no marker that skips CI; then push, or close and reopen the pull request")
    elif command == "commits":
        bad = os.environ.get("EVENT_NAME") == "pull_request" and unfit(commits(), os.environ.get("FORK") == "true")
        if bad:
            sys.exit("\n".join(bad) + "\nsign off with: git rebase --signoff origin/main (CONTRIBUTING.md says what that means)")
    elif command == "test":
        test()
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) == 2 else "")
