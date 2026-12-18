# Release Process

A GitHub release holds the source code and the release notes only.
No binaries are attached to it.
The Debian packages (amd64 and arm64) are published to the package archive.

The examples below release v42.0.0.

## Prepare the Release

1. Create a branch off `main`, and update `debian/changelog`:

   ```
   ./debian/release-prep-changelog.sh 42.0.0
   ```

   Go through the new entry and clean it up where needed.

2. Write `release-notes/v42.0.0.md`, which becomes the text of the GitHub release.
   Start with what the release means for a user, followed by a numbered list of the key changes.
   Then add the sections that apply: `New features`, `Bug fixes`, `Changes`, `Upgrade notes`.

3. Commit both files, open a PR, and merge it.

## Create the Release in GitHub

CI does not run on `main` after a merge, so start it, and wait for it to pass:

```
 gh workflow run ci.yml --ref main
```

Then tag the same commit and push the tag:

```
 git checkout main
 git pull
 git tag v42.0.0
 git push origin v42.0.0
```

This launches a workflow that builds the packages and creates the GitHub release.
The workflow refuses a tag in any of these cases:

* The tag is not on `main`.
* The tag does not match the version in `debian/changelog`.
* The release notes are missing.
* CI has not passed on the tagged commit.

## Publish Debian Packages to Archive

The packages are artifacts of the workflow run, kept for 90 days.
Publish them to the archive within that time.
The first script needs `gh` and `gsutil`, both logged in.
The second needs the password of the signing key in the `gpgpass` environment variable.

```
 mkdir /tmp/archive
 ./debian/release-prep-archive.sh /tmp/archive 42.0.0
 ./debian/release-publish-archive.sh <full path to signing keys>/ /tmp/archive
```

The second script signs the archive and checks it against the published one.
It fails if a published package would be dropped or changed.
It also prints the packages added and the files the upload will send.
Read that output, then upload the packages first and the indexes second:

```
 gsutil -m rsync -r -x 'pkg/deb/dists/.*' /tmp/archive/ gs://fioup.foundries.io/
 gsutil -m -h 'Cache-Control:no-cache, max-age=0' rsync -r /tmp/archive/pkg/deb/dists/ gs://fioup.foundries.io/pkg/deb/dists/
```

The indexes must not be cached.
Served from a cache, they change one by one over an hour.
Meanwhile `apt-get update` fails, because `InRelease` and `Packages` do not match.
