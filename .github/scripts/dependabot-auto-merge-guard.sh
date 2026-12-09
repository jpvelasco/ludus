#!/usr/bin/env bash
# Decides whether a Dependabot PR may be auto-merged. Exit 0 = eligible;
# exit 1 = refuse, with the reason on stderr.
#
# Inputs: DEPS_JSON (dependabot/fetch-metadata `updated-dependencies-json`) and
# the PR's changed file paths on stdin, one per line. Run from the repo root of
# the PR checkout so workflow files can be inspected.
#
# Only patch/minor bumps that touch go.mod, go.sum, or a workflow that does not
# publish may merge. This repo publishes to npm with OIDC trusted publishing and
# provenance; a bot must never merge a change to that path.
set -euo pipefail

refuse() {
  echo "refusing to auto-merge: $*" >&2
  exit 1
}

deps="${DEPS_JSON:?DEPS_JSON is required}"
jq -e 'length > 0 and all(.[]; .updateType == "version-update:semver-patch" or .updateType == "version-update:semver-minor")' <<<"$deps" >/dev/null ||
  refuse "not every updated dependency is a patch or minor bump"

count=0
while IFS= read -r file || [ -n "$file" ]; do
  [ -n "$file" ] || continue
  count=$((count + 1))
  case "$file" in
    go.mod | go.sum) ;;
    .github/workflows/release.yml) refuse "$file is the release workflow" ;;
    .github/workflows/*.yml | .github/workflows/*.yaml)
      if grep -q 'npm publish' "$file" 2>/dev/null; then
        refuse "$file publishes to npm"
      fi
      ;;
    *) refuse "$file is not a dependency manifest or a workflow" ;;
  esac
done
[ "$count" -gt 0 ] || refuse "the PR changes no files"
