#!/bin/sh

set -eu

if [ "$#" -gt 2 ]; then
	echo "Usage: package-local.sh [OUTPUT_DIRECTORY] [ARCH]" >&2
	exit 2
fi

repository_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
output_directory=${1:-dist}
architecture=${2:-$(go env GOARCH)}

case "$output_directory" in
/*) ;;
*) output_directory="$repository_root/$output_directory" ;;
esac

if ! command -v dpkg-deb >/dev/null 2>&1; then
	echo "local deb package skipped: dpkg-deb not found"
	exit 0
fi

case "$architecture" in
amd64 | arm64) ;;
*)
	echo "package-local.sh: unsupported Debian architecture: $architecture" >&2
	exit 2
	;;
esac

version=$(tr -d '\n' <"$repository_root/internal/app/VERSION")
package_version=${version#v}
temporary_directory=$(mktemp -d "${TMPDIR:-/tmp}/ccd-curfew-local-package.XXXXXX")
trap 'rm -rf "$temporary_directory"' EXIT HUP INT TERM
binary="$temporary_directory/ccd-curfew"

cd "$repository_root"
CGO_ENABLED=0 GOOS=linux GOARCH="$architecture" go build \
	-buildvcs=false \
	-trimpath \
	-ldflags "-s -w" \
	-o "$binary" \
	./cmd/ccd-curfew

sh scripts/package-deb.sh "$version" "$architecture" "$binary" "$output_directory"
package="$output_directory/ccd-curfew_${package_version}_${architecture}.deb"

actual_version=$(dpkg-deb -f "$package" Version)
if [ "$actual_version" != "$package_version" ]; then
	echo "package-local.sh: package version $actual_version does not match source version $package_version" >&2
	exit 1
fi

extracted="$temporary_directory/extracted"
dpkg-deb -x "$package" "$extracted"
if ! cmp "$binary" "$extracted/usr/bin/ccd-curfew"; then
	echo "package-local.sh: packaged binary does not match the current source build" >&2
	exit 1
fi

echo "local deb package built: $package ($version)"
