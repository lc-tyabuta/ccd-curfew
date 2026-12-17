#!/bin/sh

set -eu

if [ "$#" -ne 2 ]; then
	echo "Usage: release-assets-check.sh OUTPUT_DIRECTORY VERSION" >&2
	exit 2
fi

output_directory=$1
version=$2
manifest=packaging/release-assets.txt

case "$version" in
v[0-9]*) package_version=${version#v} ;;
*)
	echo "release asset check: VERSION must be a release tag beginning with v" >&2
	exit 2
	;;
esac
case "$package_version" in
*[!0-9A-Za-z.+~-]*)
	echo "release asset check: VERSION contains unsupported characters" >&2
	exit 2
	;;
esac

if [ ! -f "$manifest" ]; then
	echo "release asset check: missing $manifest" >&2
	exit 1
fi

temporary_directory=$(mktemp -d "${TMPDIR:-/tmp}/ccd-curfew-assets.XXXXXX")
trap 'rm -rf "$temporary_directory"' EXIT HUP INT TERM

# The manifest names each asset with {version} for the version without its v.
sed "s/{version}/$package_version/g" "$manifest" >"$temporary_directory/assets"
checksums=$(grep -e '-checksums\.txt$' "$temporary_directory/assets" || true)
if [ "$(printf '%s\n' "$checksums" | grep -c .)" -ne 1 ]; then
	echo "release asset check: $manifest must name exactly one checksum file" >&2
	exit 1
fi

LC_ALL=C sort "$temporary_directory/assets" >"$temporary_directory/expected"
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
done <"$temporary_directory/assets"

grep -vxF "$checksums" "$temporary_directory/assets" | LC_ALL=C sort >"$temporary_directory/checksum-expected"
awk '{ name=$2; sub(/^\*/, "", name); print name }' "$output_directory/$checksums" | LC_ALL=C sort >"$temporary_directory/checksum-actual"
if ! cmp -s "$temporary_directory/checksum-expected" "$temporary_directory/checksum-actual"; then
	echo "release asset check: checksum coverage differs from $manifest" >&2
	diff -u "$temporary_directory/checksum-expected" "$temporary_directory/checksum-actual" >&2 || true
	exit 1
fi

(
	cd "$output_directory"
	sha256sum --check --strict "$checksums"
)

echo "release asset coverage passed"
