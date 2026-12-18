#!/bin/sh -e
## Used to update the debian changelog (release notes) before a release
## is tagged.

if [ $# -ne 1 ] ; then
	echo "Usage: $0 <version>"
	echo "  example: $0 0.1.1"
	exit 0
fi
version=$1
version=${version#v} # make sure we don't do v0.1.1

last_tag=$(git tag --list 'v*' --sort=-version:refname | head -n 1)

DEB_IMAGE=ghcr.io/foundriesio/debuild-go-min:trixie

docker run --rm -i \
	-v `pwd`:`pwd` -w `pwd` \
	${DEB_IMAGE}  <<EOF
set -ex

useradd -m -u $(id -u) -s /bin/bash builder

runuser -u builder -- env \
  DEBFULLNAME="Foundries CI Bot" \
  EMAIL=bot@foundries.io \
  gbp dch -N ${version} --ignore-branch --release --spawn-editor=never --since=${last_tag}

EOF

