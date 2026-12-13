#!/bin/sh

set -eu

if [ "$#" -ne 1 ] || [ -z "$1" ]; then
	echo "Usage: release-tag-check.sh TAG" >&2
	exit 2
fi
tag=$1

# Refresh main explicitly so the check never relies on a stale or missing
# remote-tracking ref from the checkout step.
git fetch --quiet --no-tags origin +refs/heads/main:refs/remotes/origin/main

if ! tag_commit=$(git rev-parse --verify --quiet "refs/tags/$tag^{commit}"); then
	echo "release tag check: tag $tag does not name a commit" >&2
	exit 1
fi
head_commit=$(git rev-parse --verify HEAD^{commit})
if [ "$tag_commit" != "$head_commit" ]; then
	echo "release tag check: checked-out commit is not the commit of tag $tag" >&2
	exit 1
fi

status=0
git merge-base --is-ancestor "$tag_commit" refs/remotes/origin/main || status=$?
case $status in
0) ;;
1)
	echo "release tag check: tag $tag commit $tag_commit is not on main" >&2
	exit 1
	;;
*)
	echo "release tag check: could not compare tag $tag with main" >&2
	exit 1
	;;
esac

echo "release tag check: tag $tag commit $tag_commit is on main"
