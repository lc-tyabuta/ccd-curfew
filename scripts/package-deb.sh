#!/bin/sh

set -eu

if [ "$#" -ne 4 ]; then
	echo "Usage: package-deb.sh VERSION ARCH BINARY OUTPUT_DIRECTORY" >&2
	exit 2
fi

version=$1
architecture=$2
binary=$3
output_directory=$4

case "$version" in
v[0-9]*) package_version=${version#v} ;;
*)
	echo "package-deb.sh: VERSION must be a release tag beginning with v" >&2
	exit 2
	;;
esac

case "$package_version" in
*[!0-9A-Za-z.+~-]* | '')
	echo "package-deb.sh: VERSION contains unsupported Debian version characters" >&2
	exit 2
	;;
esac

case "$architecture" in
amd64 | arm64) ;;
*)
	echo "package-deb.sh: unsupported Debian architecture: $architecture" >&2
	exit 2
	;;
esac

if [ ! -f "$binary" ] || [ ! -x "$binary" ]; then
	echo "package-deb.sh: binary is missing or not executable: $binary" >&2
	exit 1
fi

if ! command -v dpkg-deb >/dev/null 2>&1; then
	echo "package-deb.sh: dpkg-deb is required" >&2
	exit 1
fi

mkdir -p "$output_directory"
temporary_directory=$(mktemp -d "${TMPDIR:-/tmp}/ccd-curfew-deb.XXXXXX")
trap 'rm -rf "$temporary_directory"' EXIT HUP INT TERM
package_root="$temporary_directory/root"

install -D -m 0755 "$binary" "$package_root/usr/bin/ccd-curfew"
install -D -m 0644 packaging/systemd/user/ccd-curfew.service \
	"$package_root/usr/lib/systemd/user/ccd-curfew.service"
install -D -m 0644 config.example.json \
	"$package_root/usr/share/doc/ccd-curfew/config.example.json"
install -D -m 0644 LICENSE \
	"$package_root/usr/share/doc/ccd-curfew/LICENSE"
install -D -m 0644 THIRD_PARTY_NOTICES \
	"$package_root/usr/share/doc/ccd-curfew/THIRD_PARTY_NOTICES"
install -D -m 0644 packaging/debian/copyright \
	"$package_root/usr/share/doc/ccd-curfew/copyright"
install -d -m 0755 "$package_root/DEBIAN"

installed_size=$(du -sk "$package_root/usr" | awk '{ print $1 }')
cat >"$package_root/DEBIAN/control" <<EOF
Package: ccd-curfew
Version: $package_version
Section: utils
Priority: optional
Architecture: $architecture
Maintainer: t-yabuta <226968846+lc-tyabuta@users.noreply.github.com>
Installed-Size: $installed_size
Homepage: https://github.com/lc-tyabuta/ccd-curfew
Description: Safe per-user monitor for Claude Desktop SSH workers
 CCD Curfew identifies accumulated Claude Desktop SSH workers and can perform
 strictly revalidated automatic SIGTERM cleanup through a systemd user service.
EOF

# Debian's package_version_architecture file name.
dpkg-deb --build --root-owner-group "$package_root" \
	"$output_directory/ccd-curfew_${package_version}_${architecture}.deb" >/dev/null
