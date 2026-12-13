#!/bin/sh

set -eu

if [ "$#" -ne 1 ]; then
	echo "Usage: release-version-check.sh VERSION" >&2
	exit 2
fi
version=$1

repository_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)

is_stable_version() {
	printf '%s\n' "$1" | awk '
		/^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/ { valid = 1 }
		END { exit(valid ? 0 : 1) }
	'
}

is_greater_version() {
	awk -v candidate="${1#v}" -v previous="${2#v}" 'BEGIN {
		split(candidate, left, ".")
		split(previous, right, ".")
		for (component = 1; component <= 3; component++) {
			if (left[component] + 0 > right[component] + 0) exit 0
			if (left[component] + 0 < right[component] + 0) exit 1
		}
		exit 1
	}'
}

if ! is_stable_version "$version"; then
	echo "release version check: $version is not a stable vMAJOR.MINOR.PATCH release version" >&2
	exit 1
fi

source_version=$(tr -d '\n' <"$repository_root/internal/app/VERSION")
if [ "$version" != "$source_version" ]; then
	echo "release version check: release version $version does not match source version $source_version" >&2
	exit 1
fi

if ! tags=$(git -C "$repository_root" tag --list 'v*'); then
	echo "release version check: could not list release tags" >&2
	exit 1
fi
for tag in $tags; do
	if [ "$tag" = "$version" ] || ! is_stable_version "$tag"; then
		continue
	fi
	if ! is_greater_version "$version" "$tag"; then
		echo "release version check: release version $version is not greater than existing release tag $tag" >&2
		exit 1
	fi
done

echo "release version check passed: $version"
