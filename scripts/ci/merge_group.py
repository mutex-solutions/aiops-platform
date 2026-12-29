#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Whether the merge queue has tested what a push brought to main, for the job changes of ci.yml.

  merge_group.py         prints tier=verified when a run of ci.yml for the event merge_group passed on the same commit
                         (GITHUB_SHA) or on the same files (TREE, the tree of that commit), and tier=full otherwise
  merge_group.py test    checks itself

GitHub does not document that the queue pushes the very commit that it tested. A tree id names the content of every
file, so the same tree is as good. Only the queue makes a run for the event merge_group: no fork, branch or person can.
"""
import contextlib
import io
import json
import os
import sys
import time
from urllib.request import Request, urlopen

WORKFLOW = ".github/workflows/ci.yml"


def tested(answer, sha, tree):
    """Whether a run in an answer of the API passed on this commit or on this tree."""
    for run in json.loads(answer)["workflow_runs"]:
        same = sha and run["head_sha"] == sha or tree and (run["head_commit"] or {}).get("tree_id") == tree
        if (same and run["path"].split("@")[0] == WORKFLOW and run["event"] == "merge_group" and
                run["status"] == "completed" and run["conclusion"] == "success"):
            return True
    return False


def ask():
    # The newest 50. They are not asked for by commit, since the commit may be another one.
    request = Request("{GITHUB_API_URL}/repos/{GITHUB_REPOSITORY}/actions/workflows/ci.yml/runs".format(**os.environ) +
                      "?event=merge_group&status=success&per_page=50", headers={"Accept": "application/vnd.github+json"})
    request.add_unredirected_header("Authorization", "Bearer " + os.environ["GH_TOKEN"])
    with urlopen(request, timeout=10) as response:
        return response.read()


def tier(ask, sha, tree, wait=time.sleep):
    # The queue merges as soon as "CI passed" is green, which can be before the run that it belongs to has ended.
    for attempt in range(6):
        if attempt:
            wait(10)
        try:
            if tested(ask(), sha, tree):
                return "verified"
            print("no run of the merge queue passed on this commit or its tree", file=sys.stderr)
        except Exception as e:  # whatever is wrong with the answer, the jobs run
            print(f"no answer: {type(e).__name__}: {e}", file=sys.stderr)
    return "full"


def test():
    sha, tree, other = "1" * 40, "2" * 40, "3" * 40
    run = {"path": WORKFLOW, "event": "merge_group", "head_sha": sha, "head_commit": {"id": sha, "tree_id": tree},
           "status": "completed", "conclusion": "success"}

    def answer(**change):
        return json.dumps({"total_count": 2, "workflow_runs": [{**run, "conclusion": "failure"}, {**run, **change}]})

    def decide(*answers):
        left = list(answers)

        def ask():
            a = left.pop(0) if len(left) > 1 else left[0]
            if isinstance(a, Exception):
                raise a
            return a
        with contextlib.redirect_stderr(io.StringIO()):
            return tier(ask, sha, tree, wait=lambda seconds: None)

    for name, a in (("found", answer()), ("a path with its ref", answer(path=WORKFLOW + "@refs/heads/main")),
                    ("another commit of the same tree", answer(head_sha=other)),
                    ("the same commit, no tree", answer(head_commit=None))):
        assert decide(a) == "verified", name
    for name, a in (("not found", '{"total_count":0,"workflow_runs":[]}'),
                    ("wrong workflow", answer(path=".github/workflows/release.yml")),
                    ("wrong event", answer(event="pull_request")), ("by hand", answer(event="workflow_dispatch")),
                    ("wrong commit and tree", answer(head_sha=other, head_commit={"tree_id": other})),
                    ("wrong commit, no tree", answer(head_sha=other, head_commit=None)),
                    ("failed", answer(conclusion="failure")), ("cancelled", answer(conclusion="cancelled")),
                    ("skipped", answer(conclusion="skipped")), ("not ended", answer(status="in_progress", conclusion=None)),
                    ("an error as the answer", '{"message":"API rate limit exceeded"}'), ("half an answer", answer()[:-1]),
                    ("an empty answer", ""), ("a list", "[]"), ("no API", OSError("HTTP Error 503"))):
        assert decide(a) == "full", name
    assert decide(answer(status="in_progress", conclusion=None), OSError("reset"), answer()) == "verified"
    # An event without a tree or a commit matches no run that has none either.
    assert not tested(answer(head_sha="", head_commit={"tree_id": None}), "", None)


if __name__ == "__main__":
    if sys.argv[1:] == ["test"]:
        test()
    elif len(sys.argv) == 1:
        print("tier=" + tier(ask, os.environ.get("GITHUB_SHA"), os.environ.get("TREE")))
    else:
        sys.exit(__doc__)
