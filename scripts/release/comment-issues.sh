#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Says on each issue that a stable release closes, once, which release has it. .github/workflows/release-issues.yml
# runs it. The commits are those since the stable release before; each squash commit names its pull request. An issue
# of another repository, which a pull request can close too, hears nothing.
#
#   comment-issues.sh [vX.Y.Z]     the newest stable release where none is named
#
# The environment has GH_TOKEN and GITHUB_REPOSITORY, and the checkout has the whole history and the tags.
set -euo pipefail

tag=${1:-$(gh release list --repo "$GITHUB_REPOSITORY" --exclude-drafts --exclude-pre-releases --limit 1 --json tagName --jq '.[0].tagName')}
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "$tag is no stable release: nothing to say"; exit 0; }
before=$(git tag --list 'v*' --sort=-v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | grep -A1 -Fx "$tag" | sed -n 2p)
[ -n "$before" ] || { echo "no release before $tag"; exit 0; }
marker="<!-- released in $tag -->"
body="$marker
This is in [$tag](https://github.com/$GITHUB_REPOSITORY/releases/tag/$tag)."

# Each list is a variable first: set -e does not see a command that fails in the words of a for.
prs=$(git log --format=%s "$before..$tag" | sed -nE 's/.*\(#([0-9]+)\)$/\1/p')
for pr in $prs; do
  issues=$(gh pr view "$pr" --repo "$GITHUB_REPOSITORY" --json closingIssuesReferences \
    --jq ".closingIssuesReferences[] | select(.url | startswith(\"https://github.com/$GITHUB_REPOSITORY/issues/\")) | .number")
  for issue in $issues; do
    said=$(gh issue view "$issue" --repo "$GITHUB_REPOSITORY" --json comments --jq '.comments[].body')
    grep -qF "$marker" <<<"$said" || gh issue comment "$issue" --repo "$GITHUB_REPOSITORY" --body "$body"
  done
done
