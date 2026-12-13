#!/bin/sh

set -eu

output_directory=${1:-dist}
manifest=packaging/release-assets.txt

if [ ! -f "$manifest" ]; then
	echo "release asset check: missing $manifest" >&2
	exit 1
fi

temporary_directory=$(mktemp -d "${TMPDIR:-/tmp}/ccd-curfew-assets.XXXXXX")
trap 'rm -rf "$temporary_directory"' EXIT HUP INT TERM

LC_ALL=C sort "$manifest" >"$temporary_directory/expected"
find "$output_directory" -maxdepth 1 -type f -printf '%f\n' | LC_ALL=C sort >"$temporary_directory/actual"
if ! cmp -s "$temporary_directory/expected" "$temporary_directory/actual"; then
	echo "release asset check: release files differ from $manifest" >&2
	diff -u "$temporary_directory/expected" "$temporary_directory/actual" >&2 || true
	exit 1
fi

while IFS= read -r asset; do
	if [ -z "$asset" ] || [ ! -f "$output_directory/$asset" ]; then
		echo "release asset check: missing required artifact: $asset" >&2
		exit 1
	fi
done <"$manifest"

grep -v '^checksums\.txt$' "$manifest" | LC_ALL=C sort >"$temporary_directory/checksum-expected"
awk '{ name=$2; sub(/^\*/, "", name); print name }' "$output_directory/checksums.txt" | LC_ALL=C sort >"$temporary_directory/checksum-actual"
if ! cmp -s "$temporary_directory/checksum-expected" "$temporary_directory/checksum-actual"; then
	echo "release asset check: checksum coverage differs from $manifest" >&2
	diff -u "$temporary_directory/checksum-expected" "$temporary_directory/checksum-actual" >&2 || true
	exit 1
fi

(
	cd "$output_directory"
	sha256sum --check --strict checksums.txt
)

echo "release asset coverage passed"
