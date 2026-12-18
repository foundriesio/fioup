#!/bin/sh -eu
## Fails unless the commit of the given tag can be released.

tag=$1
sha=$(git rev-parse "${tag}^{commit}")

fail() {
	echo "::error::$1"
	exit 1
}

git fetch --quiet origin main
git merge-base --is-ancestor "$sha" origin/main ||
	fail "$tag is not on main"

version=$(sed -n '1s/^fioup (\(.*\)) .*/\1/p' debian/changelog)
[ "v$version" = "$tag" ] ||
	fail "debian/changelog is at $version, expected ${tag#v}"

[ -s "release-notes/$tag.md" ] ||
	fail "release-notes/$tag.md is missing"

passed=$(gh run list --workflow ci.yml --commit "$sha" --status success \
	--limit 1 --json databaseId --jq '.[0].databaseId')
[ -n "$passed" ] ||
	fail "CI has not passed on $sha; run: gh workflow run ci.yml --ref main"
