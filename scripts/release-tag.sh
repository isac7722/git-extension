#!/usr/bin/env bash
# Print the stable version for HEAD. Reuse its tag when retrying a release.
set -euo pipefail
tags=$(git tag --merged HEAD --sort=-version:refname)
latest=$(awk '/^v[0-9]+\.[0-9]+\.[0-9]+$/ {print; exit}' <<< "$tags")
if [[ -z "$latest" ]]; then
  echo v0.0.1
  exit 0
fi
if [[ "$(git rev-list -1 "$latest")" == "$(git rev-parse HEAD)" ]]; then
  echo "$latest"
  exit 0
fi
IFS=. read -r major minor patch <<< "${latest#v}"
subjects=$(git log --format=%s "$latest..HEAD")
bodies=$(git log --format=%b "$latest..HEAD")
if grep -Eq '^[[:alpha:]]+(\([^)]*\))?!:' <<< "$subjects" || grep -Eq '^BREAKING[ -]CHANGE:' <<< "$bodies"; then
  echo "v$((major+1)).0.0"
elif grep -Eq '^feat(\([^)]*\))?:' <<< "$subjects"; then
  echo "v$major.$((minor+1)).0"
else
  echo "v$major.$minor.$((patch+1))"
fi
