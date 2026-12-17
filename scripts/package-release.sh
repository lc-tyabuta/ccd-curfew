#!/bin/sh

set -eu

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
	echo "Usage: package-release.sh VERSION [OUTPUT_DIRECTORY]" >&2
	exit 2
fi

version=$1
output_directory=${2:-dist}
GOCACHE=${GOCACHE:-"$PWD/.cache/go-build"}
export GOCACHE

case "$version" in
v[0-9]*) ;;
*)
	echo "package-release.sh: VERSION must be a release tag beginning with v" >&2
	exit 2
	;;
esac

case "$version" in
*[!0-9A-Za-z._+-]*)
	echo "package-release.sh: VERSION contains unsupported characters" >&2
	exit 2
	;;
esac

sh scripts/release-version-check.sh "$version"
# Asset names carry the version without its v.
package_version=${version#v}

mkdir -p "$output_directory"
temporary_directory=$(mktemp -d "${TMPDIR:-/tmp}/ccd-curfew-release.XXXXXX")
trap 'rm -rf "$temporary_directory"' EXIT HUP INT TERM

for arch in amd64 arm64; do
	package_name="ccd-curfew-$package_version-linux-$arch"
	package_directory="$temporary_directory/$package_name"
	mkdir -p "$package_directory"

	CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build \
		-trimpath \
		-ldflags "-s -w" \
		-o "$package_directory/ccd-curfew" \
		./cmd/ccd-curfew
	install -m 0644 packaging/systemd/user/ccd-curfew.service "$package_directory/ccd-curfew.service"
	install -m 0644 packaging/systemd/user/ccd-curfew-local.conf "$package_directory/ccd-curfew-local.conf"
	install -m 0644 config.example.json "$package_directory/config.example.json"
	install -m 0644 LICENSE "$package_directory/LICENSE"
	install -m 0644 THIRD_PARTY_NOTICES "$package_directory/THIRD_PARTY_NOTICES"

	tar -C "$temporary_directory" -czf "$output_directory/$package_name.tar.gz" "$package_name"
	sh scripts/package-deb.sh "$version" "$arch" \
		"$package_directory/ccd-curfew" "$output_directory"
done

(
	cd "$output_directory"
	sha256sum \
		"ccd-curfew-$package_version-linux-amd64.tar.gz" "ccd-curfew-$package_version-linux-arm64.tar.gz" \
		"ccd-curfew_${package_version}_amd64.deb" "ccd-curfew_${package_version}_arm64.deb" \
		>"ccd-curfew-$package_version-checksums.txt"
)
